.PHONY: all build build-matrix build-linux-amd64 build-linux-arm64 build-linux-armv6 build-darwin-amd64 build-darwin-arm64 fmt vet run-tests open_coverage clean e2e release-local _all

# Coverage gate. Pinned as a `tool` directive in go.mod (`go get -tool`), so the
# version is tracked there rather than inline here.
COVGATE := go tool covgate

# Version metadata baked into the binary at link time. Override on the
# command line for reproducible release builds: `make build VERSION=v0.1.1`.
VERSION    ?= $(shell cat VERSION 2>/dev/null || echo dev)
COMMIT     ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS    := -s -w \
	-X github.com/kfet/gorun.Version=$(VERSION) \
	-X github.com/kfet/gorun.Commit=$(COMMIT) \
	-X github.com/kfet/gorun.BuildDate=$(BUILD_DATE)

# Quiet runner: $(call RUN,label,cmd) — runs cmd silently, prints "✓ label"
# on success, dumps captured output and exits non-zero on failure. Set V=1
# for verbose output.
ifdef V
  define RUN
	@echo "→ $(1)"
	@$(2)
  endef
else
  define RUN
	@_log=$$(mktemp); \
	if ( $(2) ) > $$_log 2>&1; then \
		echo "✓ $(1)"; rm -f $$_log; \
	else \
		rc=$$?; cat $$_log; rm -f $$_log; exit $$rc; \
	fi
  endef
endif

# Default target: gofmt, go vet, race+shuffle tests + 100% coverage gate,
# cross-compile matrix, and the e2e smoke — fanned out via `make -j`.
# This is exactly what CI runs.
all:
	@$(MAKE) -j --no-print-directory _all
	@echo "✓ all green"

_all: build build-matrix fmt vet run-tests e2e

build:
	$(call RUN,build ./gorun,go build -trimpath -ldflags='$(LDFLAGS)' -o gorun ./cmd/gorun)

# Cross-compile check (compile-only, no artefacts). CGO disabled; pure-Go
# so each target is just an env-var flip.
build-matrix: build-linux-amd64 build-linux-arm64 build-linux-armv6 build-darwin-amd64 build-darwin-arm64

build-linux-amd64:
	$(call RUN,build linux/amd64,CGO_ENABLED=0 GOOS=linux  GOARCH=amd64 go build -trimpath -ldflags='$(LDFLAGS)' -o /dev/null ./cmd/gorun)
build-linux-arm64:
	$(call RUN,build linux/arm64,CGO_ENABLED=0 GOOS=linux  GOARCH=arm64 go build -trimpath -ldflags='$(LDFLAGS)' -o /dev/null ./cmd/gorun)
build-linux-armv6:
	$(call RUN,build linux/armv6,CGO_ENABLED=0 GOOS=linux  GOARCH=arm GOARM=6 go build -trimpath -ldflags='$(LDFLAGS)' -o /dev/null ./cmd/gorun)
build-darwin-amd64:
	$(call RUN,build darwin/amd64,CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags='$(LDFLAGS)' -o /dev/null ./cmd/gorun)
build-darwin-arm64:
	$(call RUN,build darwin/arm64,CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags='$(LDFLAGS)' -o /dev/null ./cmd/gorun)

# Build real release artefacts locally: one tarball per OS/arch under
# dist/, plus dist/checksums.txt. Same shape as the CI release workflow.
release-local:
	@rm -rf dist && mkdir -p dist
	@for t in linux/amd64 linux/arm64 linux/armv6 darwin/amd64 darwin/arm64; do \
		os=$${t%/*}; arch=$${t#*/}; name="gorun-$(VERSION)-$$os-$$arch"; \
		echo "→ $$name"; \
		goarch=$$arch; goarm=; \
		if [ "$$arch" = "armv6" ]; then goarch=arm; goarm=6; fi; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$goarch GOARM=$$goarm go build -trimpath \
			-ldflags='$(LDFLAGS)' -o dist/$$name/gorun ./cmd/gorun || exit $$?; \
		cp LICENSE README.md dist/$$name/ 2>/dev/null || true; \
		tar -C dist -czf dist/$$name.tar.gz $$name; \
		rm -rf dist/$$name; \
	done
	@cd dist && shasum -a 256 *.tar.gz > checksums.txt
	@echo "✓ release artefacts in dist/"
	@ls -l dist/

fmt:
	$(call RUN,gofmt,gofmt -w .)

vet:
	$(call RUN,go vet clean,go vet ./...)

# Unit tests with race + shuffle + fresh cache + 100% coverage gate.
run-tests:
	@go clean -testcache
	$(call RUN,tests pass,go test -race -shuffle=on -cover ./... -coverprofile=coverage.tmp.out)
	$(call RUN,coverage clean,$(COVGATE) -profile=coverage.tmp.out -out=coverage.out -ignore=.covignore -min=100)
	@rm -f coverage.tmp.out

open_coverage:
	go tool cover -html=coverage.out

clean:
	rm -f coverage.out coverage.tmp.out gorun
	rm -rf dist

# End-to-end smoke: builds the binary, checks version/help, and (network
# permitting) downloads a real toolchain and runs a tiny program.
e2e:
	$(call RUN,e2e smoke,E2E=1 go test -count=1 -timeout=300s ./e2e/...)
