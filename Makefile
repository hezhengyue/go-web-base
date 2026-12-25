# Reproducible toolchain: every version is pinned, no @latest anywhere.
SQLC_VERSION  := v1.31.1
TEMPL_VERSION := v0.3.1118
HTMX_VERSION  := 2.0.11
HTMX_SRI      := sha384-2OatzQy1H+Zd/IIrjr1TcuDGqLXeHhbooAyJY1KdQMKnr4LZ22k31GBLdYKHmVjg

TOOLS_DIR ?= $(CURDIR)/bin
GOEXE     := $(shell go env GOEXE)
BINARY    := bin/server$(GOEXE)
export PATH := $(TOOLS_DIR):$(PATH)

# Windows 上系统临时目录可能禁止执行 go test 刚编译出的 .test.exe
# （fork/exec ...: Access is denied）。把 Go 的临时目录放进项目内即可绕过：
#   make test GOTMPDIR=./.gotmp
# .gotmp/ 已被 .gitignore 忽略；Linux / macOS 不需要设置。
ifneq ($(strip $(GOTMPDIR)),)
# 相对路径按项目根解析，避免 Go 在各包的临时工作目录下找不到它。
GOTMPDIR := $(abspath $(GOTMPDIR))
export GOTMPDIR
endif

.PHONY: all setup-tools assets gen build build-linux build-windows test test-external verify-external-release test-race test-ui check-generated check-release tidy run fmt vet clean

all: gen build test

## Install the exact code-generation tool versions into ./bin.
setup-tools:
	GOBIN=$(TOOLS_DIR) go install github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION)
	GOBIN=$(TOOLS_DIR) go install github.com/a-h/templ/cmd/templ@$(TEMPL_VERSION)

## Fetch htmx only when missing, always verify its SRI hash. No runtime download.
assets:
	@if [ ! -f webui/static/vendor/htmx.min.js ]; then \
		mkdir -p webui/static/vendor; \
		curl -fsSL -o webui/static/vendor/htmx.min.js \
			https://unpkg.com/htmx.org@$(HTMX_VERSION)/dist/htmx.min.js; \
	fi
	@actual=$$(openssl dgst -sha384 -binary webui/static/vendor/htmx.min.js | openssl base64 -A); \
	 expected="$(HTMX_SRI)"; expected=$${expected#sha384-}; \
	 if [ "$$actual" != "$$expected" ]; then \
		echo "htmx.min.js SRI mismatch: expected $$expected got $$actual"; exit 1; \
	 fi
	@echo "htmx $(HTMX_VERSION) SRI verified"

## Generate SQLC store code and templ views. setup-tools makes a fresh checkout
## work with one command; generated Go code is committed.
gen: setup-tools assets
	sqlc generate
	templ generate

## Static CGO-free binary for the current platform.
build:
	mkdir -p bin
	CGO_ENABLED=0 go build -o $(BINARY) ./cmd/server

## Cross-compiled release binaries. They contain no .env, data or certificates.
build-linux:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/goweb-linux-amd64 ./cmd/server
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o dist/goweb-linux-arm64 ./cmd/server

build-windows:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o dist/server.exe ./cmd/server

## Race-enabled unit, integration and HTTP tests plus go vet.
## On hosts without a C compiler (CGO/race unavailable) it falls back to a
## normal run and says so; CI images with gcc always take the -race path.
test:
	@if [ -n "$(GOTMPDIR)" ]; then mkdir -p "$(GOTMPDIR)"; fi
	@if [ "$$(go env CGO_ENABLED)" = "1" ] && command -v gcc >/dev/null 2>&1; then \
		go test -race ./...; \
	else \
		echo "race detector unavailable (no C compiler / CGO disabled); running go test ./..."; \
		go test ./...; \
	fi
	go vet ./...
	@if command -v sqlc >/dev/null 2>&1 && command -v templ >/dev/null 2>&1; then \
		$(MAKE) check-generated; \
	else \
		echo "generated-code drift check skipped (run make setup-tools first)"; \
	fi

## UI regression for the preview gallery. Requires Node and @playwright/test;
## kept out of `make test` because it needs a browser and a running server.
test-ui:
	cd webui/preview && npx playwright test

## Regenerate into a temporary comparison and fail when committed generated
## code is stale. Uses git hash-object because it needs no git worktree.
check-generated:
	@files="$$(find . \( -name '*_templ.go' -o -name '*.sql.go' \) -not -path './bin/*' | sort)"; \
	 before="$$(git hash-object $$files)"; \
	 sqlc generate; \
	 templ generate; \
	 after="$$(git hash-object $$files)"; \
	 if [ "$$before" != "$$after" ]; then \
		echo "generated code is stale: run 'make gen' and commit the result"; exit 1; \
	 fi; \
	 echo "generated code is up to date"

## Release check: module path must be the real private repository path and no
## placeholder may remain anywhere in tracked source.
check-release:
	@if ! grep -q '^module github.com/hezhengyue/go-web-base$$' go.mod; then \
		echo "go.mod module path must be github.com/hezhengyue/go-web-base"; exit 1; \
	fi
	@if grep -R 'github.com/your-org/go-web-base' --exclude=Makefile --exclude-dir=.git --exclude-dir=bin --exclude-dir=dist --exclude-dir=data --exclude-dir=.tmp-go .; then \
		echo "placeholder module path still present"; exit 1; \
	fi
	@if grep -R 'github.com/hezhengyue/go-web-base/internal/' examples/externalapp --include='*.go' ; then \
		echo "external example must not import Base internal packages"; exit 1; \
	fi
	@echo "release checks passed"

## External consumer smoke test (independent nested Go module, local replace).
test-external:
	cd examples/externalapp && go test ./... -count=1

## Post-release verification: consume a published version from Go proxy without replace.
## Usage: make verify-external-release VERSION=v0.1.0
verify-external-release:
	@if [ -z "$(VERSION)" ]; then \
		echo "usage: make verify-external-release VERSION=v0.1.0"; exit 2; \
	fi
	bash scripts/verify-external-version.sh "$(VERSION)"

## Unconditional race run for CI hosts that provide a C compiler.
test-race:
	go test -race ./...

## Dependency hygiene is intentionally a standalone target (never part of run).
tidy:
	go mod tidy

## Local development: regenerate, build, then run. The binary loads .env itself.
## tidy is deliberately absent.
run: gen build
	./$(BINARY)

fmt:
	gofmt -w $$(find . -name '*.go' -not -path './bin/*')

vet:
	go vet ./...

clean:
	rm -f bin/server bin/server.exe
