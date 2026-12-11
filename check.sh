#!/usr/bin/env bash
set -euo pipefail

echo "==> 1/3 Running go vet..."
go vet ./...

echo "==> 2/3 Running unit tests..."
go test -race -v ./...

echo "==> 3/3 Running govulncheck..."
go tool govulncheck ./...

echo "✅ All checks passed!"