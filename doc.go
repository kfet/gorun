// Package gorun is the root package for gorun, a tiny self-contained
// launcher that downloads the Go toolchain on demand (SHA256-verified)
// and execs `go run` — or any go subcommand — on hosts that need not
// have Go installed.
//
// See AGENTS.md for the project brief. The user-facing logic lives in
// internal/toolchain; cmd/gorun is the thin entry point.
package gorun

// Version is the current build version, sourced from the VERSION file at
// release time. Kept as a `var` (not const) so release builds can
// override it via `-ldflags -X github.com/kfet/gorun.Version=...`.
var (
	Version   = "0.1.0"
	Commit    = "unknown" // git short SHA, set via -ldflags at release time
	BuildDate = "unknown" // ISO-8601 UTC, set via -ldflags at release time
)
