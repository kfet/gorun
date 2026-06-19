// Command gorun is a tiny, self-contained launcher that downloads the Go
// toolchain on demand (SHA256-verified) and execs `go` — so you can run
//
//	gorun run github.com/user/repo/cmd/tool@latest
//
// on a host that need not have Go installed.
//
// Environment:
//
//	GORUN_GOVERSION   toolchain version to use (e.g. go1.26.4); default: latest stable
//	GORUN_CACHE       cache dir for downloaded SDKs; default: <user cache>/gorun
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/kfet/gorun"
	"github.com/kfet/gorun/internal/toolchain"
)

const usage = `gorun — run Go without installing Go.

It downloads the Go toolchain on demand (verified by SHA256, cached) and
execs the real ` + "`go`" + ` with your arguments.

Usage:
  gorun <go-subcommand> [args...]      run any go subcommand
  gorun run <pkg>@<ver> [args...]      build+run a (remote) package
  gorun version                        print gorun version
  gorun help                           show this help

Environment:
  GORUN_GOVERSION   toolchain version (e.g. go1.26.4); default: latest stable
  GORUN_CACHE       SDK cache dir; default: <user-cache>/gorun

Examples:
  gorun run rsc.io/2fa@latest
  gorun run github.com/user/repo/cmd/tool@v1.2.3
  GORUN_GOVERSION=go1.25.0 gorun version
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "gorun: "+err.Error())
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		return nil
	}
	if args[0] == "version" || args[0] == "--version" || args[0] == "-v" {
		fmt.Printf("gorun %s (commit %s, built %s, %s/%s)\n",
			gorun.Version, gorun.Commit, gorun.BuildDate, runtime.GOOS, runtime.GOARCH)
		return nil
	}

	cacheDir, err := cacheDir()
	if err != nil {
		return err
	}
	m := &toolchain.Manager{
		CacheDir: cacheDir,
		Logf:     func(format string, a ...any) { fmt.Fprintf(os.Stderr, "gorun: "+format+"\n", a...) },
	}

	version := os.Getenv("GORUN_GOVERSION")
	if version == "" {
		v, err := m.LatestVersion()
		if err != nil {
			return fmt.Errorf("resolving latest toolchain: %w", err)
		}
		version = v
	}

	goBin, err := m.Ensure(version)
	if err != nil {
		return err
	}

	// Hand off to the real go: passthrough args/stdio/exit code.
	// GOTOOLCHAIN=local stops go from re-switching toolchain versions —
	// we already picked the exact one to run.
	argv := append([]string{goBin}, args...)
	env := append(os.Environ(), "GOTOOLCHAIN=local")
	return syscall.Exec(goBin, argv, env)
}

func cacheDir() (string, error) {
	if d := os.Getenv("GORUN_CACHE"); d != "" {
		return d, nil
	}
	uc, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate user cache dir: %w", err)
	}
	return filepath.Join(uc, "gorun"), nil
}
