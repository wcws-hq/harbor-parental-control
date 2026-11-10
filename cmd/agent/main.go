// Command agent is the Harbor agent. One binary, two roles:
//
//	agent service      the filtering service (SYSTEM on Windows, root on macOS)
//	agent helper       the per-user helper started inside each signed-in session
//	agent lock-screen  lock the screen of the session it runs in (the service uses it on macOS)
//	agent version      print the version
//
// On Windows the binary is built with -H=windowsgui, so nothing may depend on
// stdout. Both roles log to a rotating file instead.
//
// For development, HARBOR_DEV=1 swaps the operating system layer for stand-ins
// that change nothing on the machine, HARBOR_DATA_DIR moves the data directory
// and HARBOR_DNS_ADDR moves the DNS filter from 127.0.0.1:5353 (where macOS may
// already have mDNS) to another loopback address.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	_ "time/tzdata" // Windows has no zoneinfo files; schedules need named zones

	"harbor/internal/agent/dev"
	"harbor/internal/agent/helper"
	"harbor/internal/agent/logx"
	"harbor/internal/agent/platform"
	"harbor/internal/agent/service"
	"harbor/internal/proto"
)

// version is set at build time with -ldflags "-X main.version=1.2.3".
var version = "dev"

const (
	serviceName = "HarborAgent"
	maxLogBytes = 5 << 20
	envDataDir  = "HARBOR_DATA_DIR"
	envLogLevel = "HARBOR_LOG"
	envDNSAddr  = "HARBOR_DNS_ADDR"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: agent service|helper|lock-screen|version")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "version":
		fmt.Println(version)
	case "service":
		err = runService()
	case "helper":
		err = runHelper(os.Args[2:])
	case "lock-screen":
		err = runLockScreen()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\nusage: agent service|helper|lock-screen|version\n", os.Args[1])
		os.Exit(2)
	}
	if err != nil {
		slog.Error("agent exited with an error", "err", err)
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// setupLog sends slog to a rotating file. When the file cannot be opened,
// logging is dropped rather than written to a console that may not exist.
func setupLog(path string) (closeLog func()) {
	lvl := slog.LevelInfo
	if os.Getenv(envLogLevel) == "debug" {
		lvl = slog.LevelDebug
	}
	var w io.Writer = io.Discard
	closeLog = func() {}
	if f, err := logx.Open(path, maxLogBytes); err == nil {
		w = f
		closeLog = func() { f.Close() }
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: lvl})))
	return closeLog
}

func runService() error {
	var (
		sys platform.SystemSide
		err error
	)
	devMode := dev.Enabled()
	dataDir := os.Getenv(envDataDir)
	if devMode {
		if dataDir == "" {
			dataDir = filepath.Join(os.TempDir(), "harbor-dev")
		}
		if sys, err = dev.NewSystemSide(dataDir); err != nil {
			return err
		}
	} else {
		sys = platform.NewSystemSide()
		if dataDir == "" {
			dataDir = sys.DataDir()
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	// restrict the directory before the first file, the log, is created in it
	sys.HardenDataDir()
	defer setupLog(filepath.Join(dataDir, "agent.log"))()

	dnsAddr := ""
	if devMode {
		dnsAddr = os.Getenv(envDNSAddr) // never honoured outside developer mode
	}
	return platform.RunService(serviceName, func(ctx context.Context) error {
		return service.Run(ctx, service.Options{Sys: sys, Version: version, DataDir: dataDir, Dev: devMode, DNSAddr: dnsAddr})
	})
}

var unsafeName = regexp.MustCompile(`[^a-z0-9._-]`)

// runLockScreen locks the screen of the session it runs in and exits. The
// service runs it through launchctl asuser when the helper cannot be reached.
func runLockScreen() error {
	return platform.NewUserSide().LockScreen()
}

// helperNonce reads "--nonce=<value>" from the arguments after "helper".
func helperNonce(args []string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, platform.HelperNonceFlag); ok {
			return v
		}
	}
	return ""
}

func runHelper(args []string) error {
	nonce := helperNonce(args)
	var (
		side platform.UserSide
		err  error
	)
	if dev.Enabled() {
		logDir := os.Getenv(envDataDir)
		if logDir == "" {
			logDir = filepath.Join(os.TempDir(), "harbor-dev")
		}
		if err := os.MkdirAll(logDir, 0o700); err != nil {
			return err
		}
		if side, err = dev.NewUserSide(filepath.Join(logDir, "dev-actions.log")); err != nil {
			return err
		}
	} else {
		side = platform.NewUserSide()
	}
	user := unsafeName.ReplaceAllString(side.CurrentUser(), "_")
	if user == "" {
		user = "unknown"
	}
	defer setupLog(filepath.Join(os.TempDir(), "harbor-helper-"+user+".log"))()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return helper.Run(ctx, helper.Options{Side: side, Addr: "127.0.0.1:" + strconv.Itoa(proto.IPCPort), Nonce: nonce})
}
