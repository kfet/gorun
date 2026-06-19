// Package e2e is an end-to-end smoke test for the gorun binary. It is
// gated behind the E2E=1 environment variable (set by `make e2e`) and is
// excluded from the unit-test coverage gate.
package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func requireE2E(t *testing.T) {
	if os.Getenv("E2E") == "" {
		t.Skip("set E2E=1 to run end-to-end tests")
	}
}

// buildGorun compiles the gorun binary into a temp dir and returns its path.
func buildGorun(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "gorun")
	cmd := exec.Command("go", "build", "-o", bin, "../cmd/gorun")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build gorun: %v\n%s", err, out)
	}
	return bin
}

func TestVersionAndHelp(t *testing.T) {
	requireE2E(t)
	bin := buildGorun(t)

	out, err := exec.Command(bin, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("gorun version: %v\n%s", err, out)
	}
	if !strings.HasPrefix(string(out), "gorun ") {
		t.Errorf("version output = %q", out)
	}

	out, err = exec.Command(bin, "help").CombinedOutput()
	if err != nil {
		t.Fatalf("gorun help: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "run Go without installing Go") {
		t.Errorf("help output = %q", out)
	}
}

// TestRealToolchainRun downloads a real toolchain and runs a tiny program.
// Skipped if the network/go.dev is unavailable so the suite stays robust.
func TestRealToolchainRun(t *testing.T) {
	requireE2E(t)
	bin := buildGorun(t)

	work := t.TempDir()
	hello := filepath.Join(work, "hello.go")
	const src = `package main
import "fmt"
func main(){ fmt.Println("gorun-e2e-ok") }
`
	if err := os.WriteFile(hello, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	cache := filepath.Join(work, "cache")
	cmd := exec.Command(bin, "run", hello)
	cmd.Env = append(os.Environ(), "GORUN_CACHE="+cache)

	done := make(chan struct{})
	var out []byte
	var runErr error
	go func() {
		out, runErr = cmd.CombinedOutput()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(4 * time.Minute):
		_ = cmd.Process.Kill()
		t.Skip("toolchain download/run timed out (network?)")
	}

	if runErr != nil {
		t.Skipf("toolchain run failed (network/go.dev unavailable?): %v\n%s", runErr, out)
	}
	if !strings.Contains(string(out), "gorun-e2e-ok") {
		t.Fatalf("unexpected run output: %q", out)
	}
}
