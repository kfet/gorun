# gorun

**Run Go without installing Go.**

`gorun` is a tiny (~5 MB) self-contained static binary that downloads the
official Go toolchain on demand — verified by SHA256, cached locally — and
then execs the real `go` with your arguments. It turns any machine into one
that can do:

```sh
gorun run github.com/user/repo/cmd/tool@latest
```

…even if Go is not installed at all.

## Why

`go run pkg@version` is great, but it needs the full Go toolchain present.
`gorun` removes that prerequisite: the first invocation fetches the toolchain
(into `~/.cache/gorun/`), every subsequent call is instant. One small binary,
no system Go, checksum-verified downloads.

## Install

**Homebrew (macOS / Linux):**

```sh
brew install kfet/tap/gorun
```

**Linux / Raspberry Pi (curl):**

```sh
curl -fsSL https://raw.githubusercontent.com/kfet/gorun/main/install.sh | sh
```

**From source (needs Go):**

```sh
go install github.com/kfet/gorun/cmd/gorun@latest
```

## Usage

```sh
gorun <go-subcommand> [args...]      # run any go subcommand
gorun run <pkg>@<ver> [args...]      # build + run a (remote) package
gorun version                        # print gorun version
gorun help                           # show help
```

Examples:

```sh
gorun run rsc.io/2fa@latest
gorun run github.com/user/repo/cmd/tool@v1.2.3
gorun build ./...
GORUN_GOVERSION=go1.25.0 gorun version
```

## Configuration

| Env | Meaning | Default |
| --- | --- | --- |
| `GORUN_GOVERSION` | Toolchain version to use (e.g. `go1.26.4`) | latest stable |
| `GORUN_CACHE` | Directory for downloaded SDKs | `<user-cache>/gorun` |

The first run for a given version downloads `go<ver>.<os>-<arch>.tar.gz` from
`go.dev/dl`, verifies its SHA256 against the official release manifest, and
extracts it into the cache. `gorun` then `exec`s `<cache>/go/bin/go` with
`GOTOOLCHAIN=local` so Go does not second-guess the version you selected.

## How it works

1. Resolve the version (`GORUN_GOVERSION`, else the latest stable from the
   `go.dev/dl` JSON manifest).
2. On a cache miss: download the archive, verify its SHA256, extract it.
3. `exec` the real `go` — full stdio / argument / exit-code passthrough.

`gorun` is itself written in Go, but the shipped binary is a static
executable with no dependencies, so running it needs no Go on the host.

## License

MIT © Kalin Fetvadjiev
