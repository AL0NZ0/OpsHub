#!/usr/bin/env bash
# 构建后端单二进制，产物：backend/bin/opshub
set -euo pipefail
cd "$(dirname "$0")"
VERSION="${VERSION:-1.0.3}"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X opshub/internal/version.Version=${VERSION} -X opshub/internal/version.Commit=${COMMIT} -X opshub/internal/version.BuildTime=${BUILD_TIME}" \
  -o bin/opshub ./cmd/server
echo "built bin/opshub (${VERSION}, ${COMMIT}, ${BUILD_TIME})"
