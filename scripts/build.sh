#!/usr/bin/env bash
# Compila o serviço Go para whatsmeow/bin/wwebjs-whatsmeow (binário estático, sem CGO).
# Exige Go >= 1.26 no PATH (go.mod do whatsmeow). Uso: scripts/build.sh [--test]
set -euo pipefail
cd "$(dirname "$0")/../whatsmeow"
export CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS="${GOFLAGS:--p=2}"
go version
if [[ "${1:-}" == "--test" ]]; then
  go vet ./...
  go test -count=1 ./...
fi
tmp="bin/wwebjs-whatsmeow.new"
mkdir -p bin
go build -trimpath -ldflags "-s -w" -o "$tmp" ./cmd/server
# Troca atômica: o processo no ar continua com o binário antigo até o pm2 restart.
mv -f "$tmp" bin/wwebjs-whatsmeow
echo "ok: whatsmeow/bin/wwebjs-whatsmeow ($(git rev-parse --short HEAD 2>/dev/null || echo sem-git))"
