#!/usr/bin/env bash
set -euo pipefail

echo "==> 1/3 Running go vet..."
go vet ./...

echo "==> 2/3 Running unit tests..."
go test -race -v ./...

echo "==> 3/3 Running govulncheck..."
if command -v govulncheck >/dev/null 2>&1; then
  govulncheck ./...
else
  go run golang.org/x/vuln/cmd/govulncheck@latest ./...
fi

echo "✅ All checks passed!"