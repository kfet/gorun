# Changelog

All notable changes to gorun are documented here. The format loosely
follows Keep a Changelog; versions are semver.

## 0.1.1

- Release: the Homebrew tap is now pushed with an ssh deploy key scoped to
  this repository (`HOMEBREW_TAP_SSH_KEY`) instead of the shared
  account-wide `HOMEBREW_TAP_TOKEN` PAT. github.com's host key is pinned,
  and the tap push retries with a rebase when two releases race.

## 0.1.0

Initial release.

- On-demand Go toolchain launcher: `gorun run pkg@version` downloads the
  official Go SDK (SHA256-verified against the `go.dev/dl` manifest), caches
  it under `<user-cache>/gorun`, and execs the real `go` with full
  stdio / argument / exit-code passthrough.
- `GORUN_GOVERSION` pins a toolchain version; default is the latest stable.
- `GORUN_CACHE` overrides the SDK cache directory.
- `gorun version` / `gorun help` subcommands.
- Static, dependency-free binary; installs via Homebrew
  (`brew install kfet/tap/gorun`), `curl … install.sh | sh`, or
  `go install github.com/kfet/gorun/cmd/gorun@latest`.
