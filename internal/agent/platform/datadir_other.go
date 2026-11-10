//go:build !windows

package platform

// QuarantineDataDir does nothing here. On macOS only root can create the data
// folder under /Library, so no user can plant files in it before the install.
func QuarantineDataDir(string) (moved string, warn, err error) { return "", nil, nil }
