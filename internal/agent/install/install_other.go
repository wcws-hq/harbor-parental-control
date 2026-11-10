//go:build !windows && !darwin

package install

import (
	"errors"
	"io"
)

// Harbor installs on Windows and macOS only; elsewhere every step reports it.
const agentFileName = "harbor-agent"

var errUnsupported = errors.New("Harbor can only be installed on Windows and macOS")

func requireElevated() error                { return errUnsupported }
func installDir() string                    { return "./harbor-install" }
func prepareInstallDir(string) error        { return errUnsupported }
func stopAgent(io.Writer) error             { return errUnsupported }
func registerAgent(io.Writer, string) error { return errUnsupported }
func unregisterAgent(io.Writer) error       { return errUnsupported }
func agentStatus(io.Writer)                 {}
func printNextSteps(io.Writer, string)      {}
