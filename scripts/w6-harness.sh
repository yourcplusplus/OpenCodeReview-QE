#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 alibaba/open-code-review Contributors
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
BIN="$TMP/ocr"
ENDPOINT_LOG="$TMP/endpoint.log"
STAGE_LOG="$TMP/stage2a.log"

echo "[w6-harness] building ocr"
go build -o "$BIN" ./cmd/opencodereview

echo "[w6-harness] unit tests"
go test ./internal/agentreplay -count=1

echo "[w6-harness] endpoint safety gate (fail-closed, zero real API)"
OCR_W6_BIN="$BIN" OCR_W6_ENDPOINT_GATE=1 \
  go test ./internal/agentreplay -run TestW6EndpointSafetyGate -v -count=1 | tee "$ENDPOINT_LOG"

echo "[w6-harness] stage 2A failed-item resume regression"
OCR_W6_BIN="$BIN" OCR_W6_STAGE2A_GATE1=1 \
  go test ./internal/agentreplay -run TestW6Stage2AGate1 -v -count=1 | tee "$STAGE_LOG"

ENDPOINT_HITS=$(sed -n 's/.*endpoint safety gate passed: \([0-9][0-9]*\) fake endpoint hit(s).*/\1/p' "$ENDPOINT_LOG" | tail -1)
STAGE_LINE=$(grep -E 'Gate 1 \+ Stage 2A passed' "$STAGE_LOG" | tail -1)
LLM_REQUESTS=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*llm_hits=\([0-9][0-9]*\).*/\1/p')
MCP_CALLS=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*mcp_calls=\([0-9][0-9]*\).*/\1/p')
CHECKPOINT=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*resume_checkpoint=\([a-z]*\).*/\1/p')

if [ -z "$ENDPOINT_HITS" ] || [ -z "$LLM_REQUESTS" ] || [ -z "$MCP_CALLS" ] || [ -z "$CHECKPOINT" ]; then
  echo "[w6-harness] unable to parse harness evidence" >&2
  exit 1
fi
if [ "$LLM_REQUESTS" -gt 10 ]; then
  echo "[w6-harness] fake OpenAI request budget exceeded: $LLM_REQUESTS > 10" >&2
  exit 1
fi

echo
echo "OpenCodeReview Harness Report"
echo "[PASS] CLI Build"
echo "[PASS] Agent Replay"
echo "[PASS] Endpoint Safety (fake hits: $ENDPOINT_HITS, real API: 0)"
echo "[PASS] Failed Item Resume"
echo "[PASS] Side Effect Verification (mcp calls: 1 -> $MCP_CALLS, checkpoint: $CHECKPOINT)"
echo "Fake OpenAI Requests: $LLM_REQUESTS"
echo "Fake MCP Calls:       $MCP_CALLS"
echo "Real API Requests:    0"
echo "[w6-harness] passed"
