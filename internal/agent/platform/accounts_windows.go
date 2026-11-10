//go:build windows

package platform

import (
	"errors"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var modNetapi32 = windows.NewLazySystemDLL("netapi32.dll")

var procNetUserGetLocalGroups = modNetapi32.NewProc("NetUserGetLocalGroups")

// Network management constants (lmaccess.h, lmcons.h).
const (
	filterNormalAccount = 0x0002
	maxPreferredLength  = 0xFFFFFFFF
	ufAccountDisable    = 0x0002
	lgIncludeIndirect   = 0x0001
)

// userInfo1 is USER_INFO_1, what NetUserEnum returns at level 1.
type userInfo1 struct {
	Name        *uint16
	Password    *uint16
	PasswordAge uint32
	Priv        uint32
	HomeDir     *uint16
	Comment     *uint16
	Flags       uint32
	ScriptPath  *uint16
}

// localGroupUsersInfo0 is LOCALGROUP_USERS_INFO_0.
type localGroupUsersInfo0 struct {
	Name *uint16
}

// localScan is what the local account database says. adminErr is set when
// some account's group membership could not be read.
type localScan struct {
	accounts []localAccount
	adminErr error
}

var (
	winAccounts   = ttlCache[localScan]{ttl: directoryCache}
	winAdminIssue issueFlag

	sessionAdmins = struct {
		mu sync.Mutex
		m  map[adminKey]bool
	}{m: map[adminKey]bool{}}
)

// adminKey identifies one sign-in. A token's groups are fixed when it is
// created, so the answer for a sign-in never changes.
type adminKey struct {
	id    uint32
	user  string
	since int64
}

// sessionIsAdmin tells whether the person signed in to the session is an
// administrator. The session token of a user who is an administrator under UAC
// is the limited half of a split token: Administrators is in it but only for
// denying access. Counting that as membership is the same as asking the
// elevated linked token.
func sessionIsAdmin(s winSession) (bool, error) {
	key := adminKey{s.id, s.user, s.since}
	sessionAdmins.mu.Lock()
	admin, ok := sessionAdmins.m[key]
	sessionAdmins.mu.Unlock()
	if ok {
		return admin, nil
	}
	var token windows.Token
	if err := windows.WTSQueryUserToken(s.id, &token); err != nil {
		return false, err
	}
	defer token.Close()
	admin, err := tokenIsAdmin(token)
	if err != nil {
		return false, err
	}
	sessionAdmins.mu.Lock()
	sessionAdmins.m[key] = admin
	sessionAdmins.mu.Unlock()
	return admin, nil
}

// forgetSessionAdmins drops the answers of sessions that are gone.
func forgetSessionAdmins(current []winSession) {
	live := make(map[adminKey]bool, len(current))
	for _, s := range current {
		live[adminKey{s.id, s.user, s.since}] = true
	}
	sessionAdmins.mu.Lock()
	defer sessionAdmins.mu.Unlock()
	for k := range sessionAdmins.m {
		if !live[k] {
			delete(sessionAdmins.m, k)
		}
	}
}

func tokenIsAdmin(token windows.Token) (bool, error) {
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false, err
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return false, err
	}
	for _, g := range groups.AllGroups() {
		if g.Sid.Equals(adminSID) {
			return groupGrantsAdmin(g.Attributes), nil
		}
	}
	return false, nil
}

// scanLocalAccounts lists the enabled local accounts and whether each is a
// member, directly or through another group, of the local Administrators group.
func scanLocalAccounts() (localScan, error) {
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return localScan{}, err
	}
	// The group has a translated name on non-English Windows.
	adminGroup, _, _, err := adminSID.LookupAccount("")
	if err != nil {
		return localScan{}, err
	}
	names, err := enumNormalUsers()
	if err != nil {
		return localScan{}, err
	}
	var scan localScan
	for _, name := range names {
		lower := strings.ToLower(name)
		if isBuiltinAccount(lower) {
			continue
		}
		groups, err := localGroupsOf(name)
		if err != nil {
			scan.adminErr = errors.Join(scan.adminErr, err)
		}
		scan.accounts = append(scan.accounts, localAccount{Name: lower, Admin: groupNamed(groups, adminGroup)})
	}
	return scan, nil
}

// enumNormalUsers returns the names of the enabled local user accounts.
func enumNormalUsers() ([]string, error) {
	var names []string
	var resume uint32
	for {
		var buf *byte
		var read, total uint32
		err := windows.NetUserEnum(nil, 1, filterNormalAccount, &buf, maxPreferredLength, &read, &total, &resume)
		if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
			return nil, err
		}
		if buf != nil {
			for _, u := range unsafe.Slice((*userInfo1)(unsafe.Pointer(buf)), read) {
				if u.Flags&ufAccountDisable == 0 {
					names = append(names, windows.UTF16PtrToString(u.Name))
				}
			}
			windows.NetApiBufferFree(buf)
		}
		if err == nil {
			return names, nil
		}
	}
}

// localGroupsOf returns the names of the local groups the account belongs to,
// including groups it belongs to through other groups.
func localGroupsOf(user string) ([]string, error) {
	name, err := windows.UTF16PtrFromString(user)
	if err != nil {
		return nil, err
	}
	var buf *byte
	var read, total uint32
	r, _, _ := procNetUserGetLocalGroups.Call(0, uintptr(unsafe.Pointer(name)), 0, lgIncludeIndirect,
		uintptr(unsafe.Pointer(&buf)), maxPreferredLength, uintptr(unsafe.Pointer(&read)), uintptr(unsafe.Pointer(&total)))
	if r != 0 {
		return nil, syscall.Errno(r)
	}
	defer windows.NetApiBufferFree(buf)
	if buf == nil {
		return nil, nil
	}
	var groups []string
	for _, g := range unsafe.Slice((*localGroupUsersInfo0)(unsafe.Pointer(buf)), read) {
		groups = append(groups, windows.UTF16PtrToString(g.Name))
	}
	return groups, nil
}
