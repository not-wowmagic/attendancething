#!/usr/bin/env bash
# Local Go gate, mirroring .github/workflows/go.yml (Linux side).
# Stops at the first failing step; exit code is the verdict.
set -u

fail() { echo "FAIL: $1"; exit 1; }

command -v go >/dev/null 2>&1 || fail "go on PATH"
command -v gofmt >/dev/null 2>&1 || fail "gofmt on PATH"

step() {
  local name="$1"; shift
  echo "==> $name"
  if ! "$@"; then fail "$name"; fi
  echo "PASS: $name"
}

bad=$(gofmt -l . 2>&1) || { echo "$bad"; fail "gofmt -l clean"; }
if [ -n "$bad" ]; then
  echo "unformatted:"; echo "$bad"
  fail "gofmt -l clean"
fi
echo "PASS: gofmt -l clean"

step "go vet ./..." go vet ./...
step "go test ./... (with coverage)" go test -cover ./...

echo "==> govulncheck ./..."
if command -v govulncheck >/dev/null 2>&1; then
  govulncheck ./... || fail "govulncheck ./..."
else
  go run golang.org/x/vuln/cmd/govulncheck@latest ./... || fail "govulncheck ./..."
fi
echo "PASS: govulncheck ./..."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
step "build windows/amd64" env CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o "$tmp/attendancething.exe" .
step "build linux/amd64" env CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$tmp/attendancething" .
echo "binary-size: attendancething.exe $(wc -c < "$tmp/attendancething.exe" | tr -d ' ') bytes"
echo "binary-size: attendancething $(wc -c < "$tmp/attendancething" | tr -d ' ') bytes"

echo "ALL PASS"
