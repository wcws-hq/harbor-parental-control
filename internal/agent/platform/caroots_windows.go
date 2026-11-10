//go:build windows

package platform

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// openMachineRootStore opens the computer's Trusted Root Certification
// Authorities store, the one certutil -addstore Root writes to.
func openMachineRootStore() (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString("ROOT")
	if err != nil {
		return 0, err
	}
	return windows.CertOpenStore(windows.CERT_STORE_PROV_SYSTEM, 0, 0, windows.CERT_SYSTEM_STORE_LOCAL_MACHINE, uintptr(unsafe.Pointer(name)))
}

// forEachRootCert calls fn for every certificate in the store with its DER
// bytes (a copy) and the context, which is only valid during the call. It stops
// at the first error fn returns.
func forEachRootCert(store windows.Handle, fn func(der []byte, ctx *windows.CertContext) error) error {
	var prev *windows.CertContext
	for {
		ctx, err := windows.CertEnumCertificatesInStore(store, prev)
		if err != nil {
			if errors.Is(err, windows.Errno(windows.CRYPT_E_NOT_FOUND)) {
				return nil
			}
			return err
		}
		prev = ctx
		der := append([]byte(nil), unsafe.Slice(ctx.EncodedCert, ctx.Length)...)
		if err := fn(der, ctx); err != nil {
			_ = windows.CertFreeCertificateContext(ctx)
			return err
		}
	}
}

// removeHarborRoots deletes every certificate named like Harbor's root from the
// computer's Trusted Root store except the one whose thumbprint is keep. An
// empty keep removes all of them (uninstall).
func removeHarborRoots(keep string) error {
	store, err := openMachineRootStore()
	if err != nil {
		return fmt.Errorf("opening the Trusted Root store: %w", err)
	}
	defer windows.CertCloseStore(store, 0)

	var found []harborRoot
	if err := forEachRootCert(store, func(der []byte, _ *windows.CertContext) error {
		if r, ok := harborRootFromDER(der); ok {
			found = append(found, r)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("listing the Trusted Root store: %w", err)
	}
	drop := map[string]bool{}
	for _, r := range supersededRoots(found, keep) {
		drop[r.thumb] = true
	}
	if len(drop) == 0 {
		return nil
	}
	var errs []error
	err = forEachRootCert(store, func(der []byte, ctx *windows.CertContext) error {
		if drop[derThumbprint(der)] {
			// Deleting frees the context it is given; the enumeration keeps its own.
			if err := windows.CertDeleteCertificateFromStore(windows.CertDuplicateCertificateContext(ctx)); err != nil {
				errs = append(errs, fmt.Errorf("removing an old Harbor root: %w", err))
			}
		}
		return nil
	})
	return errors.Join(append(errs, err)...)
}
