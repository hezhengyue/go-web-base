# Reproducible toolchain: every version is pinned, no @latest anywhere.
SQLC_VERSION  := v1.31.1
TEMPL_VERSION := v0.3.1118
HTMX_VERSION  := 2.0.11
HTMX_SRI      := sha384-2OatzQy1H+Zd/IIrjr1TcuDGqLXeHhbooAyJY1KdQMKnr4LZ22k31GBLdYKHmVjg

TOOLS_DIR ?= $(CURDIR)/bin
export PATH := $(TOOLS_DIR):$(PATH)

.PHONY: all setup-tools assets gen build test test-race tidy run fmt clean

all: gen build test

## Install the exact code-generation tool versions into ./bin.
setup-tools:
	GOBIN=$(TOOLS_DIR) go install github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION)
	GOBIN=$(TOOLS_DIR) go install github.com/a-h/templ/cmd/templ@$(TEMPL_VERSION)

## Fetch htmx only when missing, always verify its SRI hash. No runtime download.
assets:
	@if [ ! -f internal/web/static/htmx.min.js ]; then \
		curl -fsSL -o internal/web/static/htmx.min.js \
			https://unpkg.com/htmx.org@$(HTMX_VERSION)/dist/htmx.min.js; \
	fi
	@actual=$$(openssl dgst -sha384 -binary internal/web/static/htmx.min.js | openssl base64 -A); \
	 expected="$(HTMX_SRI)"; expected=$${expected#sha384-}; \
	 if [ "$$actual" != "$$expected" ]; then \
		echo "htmx.min.js SRI mismatch: expected $$expected got $$actual"; exit 1; \
	 fi
	@echo "htmx $(HTMX_VERSION) SRI verified"

## Generate SQLC store code and templ views. Generated Go code is committed.
gen: assets
	sqlc generate
	templ generate

## Static CGO-free binary. The directory is created before building.
build:
	mkdir -p bin
	CGO_ENABLED=0 go build -o bin/server ./cmd/server

## Race-enabled unit, integration and HTTP tests plus go vet.
## On hosts without a C compiler (CGO/race unavailable) it falls back to a
## normal run and says so; CI images with gcc always take the -race path.
test:
	@if [ "$$(go env CGO_ENABLED)" = "1" ] && command -v gcc >/dev/null 2>&1; then \
		go test -race ./...; \
	else \
		echo "race detector unavailable (no C compiler / CGO disabled); running go test ./..."; \
		go test ./...; \
	fi
	go vet ./...

## Unconditional race run for CI hosts that provide a C compiler.
test-race:
	go test -race ./...

## Dependency hygiene is intentionally a standalone target (never part of run).
tidy:
	go mod tidy

## Local development: regenerate, build, then run via scripts/dev.sh (loads .env).
## tidy is deliberately absent.
run: gen build
	bash scripts/dev.sh

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './bin/*')

clean:
	rm -f bin/server
