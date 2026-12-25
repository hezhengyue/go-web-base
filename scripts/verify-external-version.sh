#!/usr/bin/env bash
# Verify that an external module can consume a *published* go-web-base version
# without any local replace directive. Run this only after the version tag exists
# and is resolvable through GOPROXY (for example: bash scripts/verify-external-version.sh v0.1.0).
# A GitHub Release page is optional for Go Module resolution.
set -euo pipefail

version="${1:-}"
if [ -z "$version" ]; then
  echo "usage: $0 <published-version-tag>  (e.g. v0.1.0)" >&2
  exit 2
fi

root="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

cp -R "$root/examples/externalapp/." "$tmp/"
rm -f "$tmp/go.mod" "$tmp/go.sum"

cat > "$tmp/go.mod" <<EOF
module example.com/baseconsumerverify

go 1.26.0

require github.com/hezhengyue/go-web-base $version
EOF

cd "$tmp"

echo "== resolving github.com/hezhengyue/go-web-base@$version (no replace) =="
go mod tidy

if grep -Eq '^[[:space:]]*replace[[:space:]]' go.mod; then
  echo "ERROR: external verification go.mod must not contain replace" >&2
  exit 1
fi
if grep -R 'github.com/hezhengyue/go-web-base/internal/' --include='*.go' .; then
  echo "ERROR: external consumer must not import Base internal packages" >&2
  exit 1
fi

go vet ./...
go test ./... -count=1
go build ./...
echo "== external consumer verification passed for $version =="