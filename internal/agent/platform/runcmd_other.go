//go:build !windows

package platform

import "os/exec"

// hideConsole is only needed on Windows.
func hideConsole(*exec.Cmd) {}
