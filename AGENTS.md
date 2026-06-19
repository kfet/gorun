# gorun — project brief (for agents)

`gorun` is a self-contained launcher that downloads the Go toolchain on
demand (SHA256-verified, cached) and execs `go`, so a host without Go can run
`gorun run pkg@version`. Module `github.com/kfet/gorun`; binary `gorun`.

## Layout
- `doc.go` — root package; holds `Version`/`Commit`/`BuildDate` (ldflags at release).
- `internal/toolchain/` — the core: manifest fetch, version resolve, download +
  verify + extract, cache management. Fully unit-tested (white-box) with
  httptest servers and synthetic tar.gz archives; **no network in unit tests**.
- `cmd/gorun/` — thin entry point: env/flag wiring + `syscall.Exec` handoff.
  Covignored (exercised by e2e).
- `e2e/` — builds the binary, checks version/help, and (network permitting)
  downloads a real toolchain and runs a tiny program. Gated by `E2E=1`.

## Conventions (match siblings: harb, burnbox)
- `make all` is the gate: gofmt, vet, race+shuffle tests, **100% coverage**
  (covgate, `.covignore` for justified exclusions), cross-compile matrix, e2e.
  Run it before every commit; it is exactly what CI runs.
- Keep `.covignore` minimal and justified. New logic goes in `internal/` with
  tests, not in `cmd/`.
- Release flow: squash feature → `release X.Y.Z` commit on main (bump `VERSION`
  + `CHANGELOG.md`) → signed tag `vX.Y.Z` → push. `release.yml` builds artefacts
  (one tarball per OS/arch + `checksums.txt`), creates the GitHub release, and
  renders + pushes the Homebrew formula to `kfet/homebrew-tap`
  (`brew install kfet/tap/gorun`). `release-guard` enforces monotonic versions.
- Install paths: `brew install kfet/tap/gorun`; `curl … install.sh | sh`;
  `go install …/cmd/gorun@latest`.

## Design notes
- Downloads stream through a TeeReader into a SHA256 hash while extracting; on
  a checksum mismatch the partial SDK dir is removed. This avoids a temp file
  and an untestable `Seek` branch — keep it that way.
- All external deps (HTTP endpoint, cache dir, log sink, GOOS/GOARCH) are
  injected via `toolchain.Manager` fields so tests stay hermetic.
- No third-party Go dependencies (no `go.sum`) — keep it that way if possible.
