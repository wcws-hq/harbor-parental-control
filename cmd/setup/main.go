// Command harbor-setup installs, checks and removes the Harbor agent on this computer.
//
//	harbor-setup install --server URL --code CODE [--agent PATH]
//	harbor-setup uninstall
//	harbor-setup status
//	harbor-setup version
//
// install and uninstall need administrator rights.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"harbor/internal/agent/install"
)

// version is set at build time with -ldflags "-X main.version=1.2.3".
var version = "dev"

const usage = `Harbor setup

Usage:
  harbor-setup install --server URL --code CODE [--agent PATH]
  harbor-setup uninstall
  harbor-setup status
  harbor-setup version

install    Pairs this computer with your Harbor account and installs the agent.
           Get the server address and pairing code from the Harbor app.
           --agent  path of harbor-agent (default: the one next to this program)
uninstall  Removes Harbor and restores the proxy, certificate and browser settings.
status     Shows whether Harbor is installed and its settings are in place.

install and uninstall must be run as an administrator.`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var err error
	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("install", flag.ContinueOnError)
		fs.SetOutput(stderr)
		opts := install.Options{Version: version}
		fs.StringVar(&opts.Server, "server", "", "address of your Harbor server, for example https://harbor.example.com")
		fs.StringVar(&opts.Code, "code", "", "pairing code shown in the Harbor app")
		fs.StringVar(&opts.AgentPath, "agent", "", "path of the harbor-agent program")
		if fs.Parse(args[1:]) != nil {
			return 2
		}
		if opts.Server == "" || opts.Code == "" {
			fmt.Fprintln(stderr, "Both --server and --code are needed.")
			fs.Usage()
			return 2
		}
		err = install.Install(ctx, opts, stdout)
	case "uninstall":
		err = install.Uninstall(ctx, stdout)
	case "status":
		err = install.Status(stdout)
	case "version":
		fmt.Fprintln(stdout, version)
	case "help", "-h", "--help":
		fmt.Fprintln(stdout, usage)
	default:
		fmt.Fprintf(stderr, "Unknown command %q.\n\n%s\n", args[0], usage)
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "Error:", err)
		return 1
	}
	return 0
}
