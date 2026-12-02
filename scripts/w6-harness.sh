#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 alibaba/open-code-review Contributors
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
BIN="$TMP/ocr"

echo "[w6-harness] building ocr"
go build -o "$BIN" ./cmd/opencodereview

echo "[w6-harness] unit tests"
go test ./internal/agentreplay -count=1

echo "[w6-harness] endpoint safety gate (fail-closed, zero real API)"
OCR_W6_BIN="$BIN" OCR_W6_ENDPOINT_GATE=1 \
  go test ./internal/agentreplay -run TestW6EndpointSafetyGate -v -count=1

echo "[w6-harness] stage 2A failed-item resume regression"
OCR_W6_BIN="$BIN" OCR_W6_STAGE2A_GATE1=1 \
  go test ./internal/agentreplay -run TestW6Stage2AGate1 -v -count=1

echo "[w6-harness] passed"
