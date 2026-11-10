//go:build windows

package platform

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// QuarantineDataDir deals with a data folder that already exists when Harbor
// is installed. A standard user can create C:\ProgramData\Harbor before the
// install, and hardening only the top folder would leave the files and access
// entries they planted inside it (spool, policy, log) in place.
//
// A folder that only SYSTEM and administrators own and can reach, all the way
// down, is left alone (a reinstall keeps its state). Anything else is renamed
// to a new, unguessable, timestamped name beside it and then locked down
// completely, so the install starts from a fresh folder. moved is that new name,
// or "" when nothing was done. warn reports entries of the old folder that
// could not be locked down; err means the old folder is still in place.
func QuarantineDataDir(dir string) (moved string, warn, err error) {
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return "", nil, nil
	} else if err != nil {
		return "", nil, err
	}
	if problem := untrustedTree(dir); problem == "" {
		return "", nil, nil
	}
	// Taking ownership of what a user locked against administrators needs this.
	_ = enablePrivilege("SeTakeOwnershipPrivilege")
	_ = enablePrivilege("SeRestorePrivilege")

	dest, err := quarantineName(dir, time.Now())
	if err != nil {
		return "", nil, err
	}
	if err := os.Rename(dir, dest); err != nil {
		return "", nil, fmt.Errorf("moving %s aside: %w", dir, err)
	}
	return dest, lockDownTree(dest), nil
}

// untrustedTree returns why a folder cannot be trusted, or "" when SYSTEM and
// administrators alone own and can reach everything in it.
func untrustedTree(root string) string {
	problem := ""
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			problem = fmt.Sprintf("%s cannot be read: %v", path, err)
			return fs.SkipAll
		}
		if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 || (path == root && !d.IsDir()) {
			problem = path + " is a link or not a folder"
			return fs.SkipAll
		}
		if p := securityProblem(path); p != "" {
			problem = path + ": " + p
			return fs.SkipAll
		}
		return nil
	})
	if walkErr != nil && problem == "" {
		return walkErr.Error()
	}
	return problem
}

// securityProblem checks one file or folder's owner and access list.
func securityProblem(path string) string {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "permissions cannot be read: " + err.Error()
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return "no owner"
	}
	if !trustedSID(owner.String()) {
		return "owned by " + owner.String()
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return "no access list"
	}
	entries, err := accessEntries(dacl)
	if err != nil {
		return "access list cannot be read: " + err.Error()
	}
	if bad := untrustedGrants(entries); len(bad) > 0 {
		return fmt.Sprintf("access granted to %v", bad)
	}
	return ""
}

// accessEntries lists the entries of an access list. Entry types other than
// plain allow and deny have a different layout and are reported as granting
// access to an unknown party, so they never pass as trusted.
func accessEntries(acl *windows.ACL) ([]accessEntry, error) {
	out := make([]accessEntry, 0, acl.AceCount)
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return nil, err
		}
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			out = append(out, accessEntry{allow: true, sid: (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()})
		case windows.ACCESS_DENIED_ACE_TYPE:
			out = append(out, accessEntry{allow: false, sid: (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()})
		default:
			out = append(out, accessEntry{allow: true, sid: fmt.Sprintf("entry type %d", ace.Header.AceType)})
		}
	}
	return out, nil
}

// lockDownTree makes Administrators the owner of everything under root and
// replaces every access list with SYSTEM and Administrators only. Links are
// not followed. All entries are tried; the problems are joined.
func lockDownTree(root string) error {
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return err
	}
	var errs []error
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, err)
			return nil
		}
		if d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return nil
		}
		sddl := dataFileSDDL
		if d.IsDir() {
			sddl = dataDirSDDL
		}
		if err := resetOwnerAndACL(path, sddl, admins); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", path, err))
		}
		return nil
	})
	return errors.Join(errs...)
}

func resetOwnerAndACL(path, sddl string, owner *windows.SID) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	// Owner first: an owner the user chose may have locked administrators out of
	// the access list, and taking ownership is what lets this change it.
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, owner, nil, nil, nil); err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// enablePrivilege turns on a privilege the process token already holds.
func enablePrivilege(name string) error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, n, &luid); err != nil {
		return err
	}
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	return windows.AdjustTokenPrivileges(token, false, &tp, 0, nil, nil)
}
