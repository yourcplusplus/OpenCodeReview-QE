#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 alibaba/open-code-review Contributors
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

TMP="$(mktemp -d)"
REPORT_DIR="${OCR_W6_REPORT_DIR:-$ROOT/eval-results/harness}"
BIN="$TMP/ocr"
mkdir -p "$REPORT_DIR"
rm -f "$REPORT_DIR"/*.log "$REPORT_DIR"/summary.txt "$REPORT_DIR"/summary.json

BUILD_STATUS="PENDING"
REPLAY_STATUS="PENDING"
ENDPOINT_STATUS="PENDING"
STAGE2A_STATUS="PENDING"
FAILED_STAGE=""
ENDPOINT_HITS=""
LLM_REQUESTS=""
MAIN_FIRST=""
MAIN_AFTER_TOOL=""
NON_MCP=""
MCP_CALLS=""
CHECKPOINT=""

finish() {
  code=$?
  if [ "$code" -eq 0 ]; then
    status="PASS"
  else
    status="FAIL"
    for stage in CLI_BUILD AGENT_REPLAY ENDPOINT_SAFETY STAGE2A; do
      # Leave completed stages as PASS and mark the first PENDING as FAIL.
      if [ "$stage" = "CLI_BUILD" ] && [ "$BUILD_STATUS" = "PENDING" ]; then BUILD_STATUS="FAIL"; fi
      if [ "$stage" = "AGENT_REPLAY" ] && [ "$REPLAY_STATUS" = "PENDING" ]; then REPLAY_STATUS="FAIL"; fi
      if [ "$stage" = "ENDPOINT_SAFETY" ] && [ "$ENDPOINT_STATUS" = "PENDING" ]; then ENDPOINT_STATUS="FAIL"; fi
      if [ "$stage" = "STAGE2A" ] && [ "$STAGE2A_STATUS" = "PENDING" ]; then STAGE2A_STATUS="FAIL"; fi
    done
  fi

  if [ -f "$REPORT_DIR/endpoint-safety.log" ]; then
    ENDPOINT_HITS=$(sed -n 's/.*endpoint safety gate passed: \([0-9][0-9]*\) fake endpoint hit(s).*/\1/p' "$REPORT_DIR/endpoint-safety.log" | tail -1)
  fi
  if [ -f "$REPORT_DIR/stage2a.log" ]; then
    STAGE_LINE=$(grep -E 'Gate 1 \+ Stage 2A passed' "$REPORT_DIR/stage2a.log" | tail -1 || true)
    if [ -n "${STAGE_LINE:-}" ]; then
      LLM_REQUESTS=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*llm_hits=\([0-9][0-9]*\).*/\1/p')
      MAIN_FIRST=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*main_first=\([0-9][0-9]*\).*/\1/p')
      MAIN_AFTER_TOOL=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*main_after_tool=\([0-9][0-9]*\).*/\1/p')
      NON_MCP=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*non_mcp=\([0-9][0-9]*\).*/\1/p')
      MCP_CALLS=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*mcp_calls=\([0-9][0-9]*\).*/\1/p')
      CHECKPOINT=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*resume_checkpoint=\([a-z]*\).*/\1/p')
    fi
  fi

  {
    echo "OpenCodeReview Harness Report"
    echo "Status: $status"
    echo "Failed stage: ${FAILED_STAGE:-none}"
    echo "[$BUILD_STATUS] CLI Build"
    echo "[$REPLAY_STATUS] Agent Replay"
    echo "[$ENDPOINT_STATUS] Endpoint Safety (fake hits: ${ENDPOINT_HITS:-n/a}, real API: 0)"
    echo "[$STAGE2A_STATUS] Failed Item Resume"
    echo "[$STAGE2A_STATUS] Side Effect Verification (mcp calls: 1 -> ${MCP_CALLS:-n/a}, checkpoint: ${CHECKPOINT:-n/a})"
    echo "Fake OpenAI Requests: ${LLM_REQUESTS:-n/a}"
    echo "Request classification: main_first=${MAIN_FIRST:-n/a}, main_after_tool=${MAIN_AFTER_TOOL:-n/a}, non_mcp=${NON_MCP:-n/a}"
    echo "Fake MCP Calls: ${MCP_CALLS:-n/a}"
    echo "Real API Requests: 0"
    echo "Report dir: $REPORT_DIR"
  } > "$REPORT_DIR/summary.txt"
  cat > "$REPORT_DIR/summary.json" <<EOF
{
  "schema": "ocr.w6-harness/v1",
  "status": "$status",
  "failed_stage": "${FAILED_STAGE:-}",
  "stages": {
    "cli_build": "$BUILD_STATUS",
    "agent_replay": "$REPLAY_STATUS",
    "endpoint_safety": "$ENDPOINT_STATUS",
    "stage2a": "$STAGE2A_STATUS"
  },
  "metrics": {
    "fake_openai_requests": "${LLM_REQUESTS:-}",
    "main_first": "${MAIN_FIRST:-}",
    "main_after_tool": "${MAIN_AFTER_TOOL:-}",
    "non_mcp": "${NON_MCP:-}",
    "endpoint_hits": "${ENDPOINT_HITS:-}",
    "fake_mcp_calls": "${MCP_CALLS:-}",
    "resume_checkpoint": "${CHECKPOINT:-}",
    "real_api_requests": 0
  },
  "logs": ["cli-build.log", "replay.log", "endpoint-safety.log", "stage2a.log"]
}
EOF
  rm -rf "$TMP"
  if [ "$code" -ne 0 ]; then
    echo "[w6-harness] failed at ${FAILED_STAGE:-unknown}; report: $REPORT_DIR" >&2
  fi
  exit "$code"
}
trap finish EXIT

echo "[w6-harness] building ocr"
if ! go build -o "$BIN" ./cmd/opencodereview 2>&1 | tee "$REPORT_DIR/cli-build.log"; then
  FAILED_STAGE="CLI Build"
  exit 1
fi
BUILD_STATUS="PASS"

echo "[w6-harness] unit tests"
if ! go test ./internal/agentreplay -count=1 2>&1 | tee "$REPORT_DIR/replay.log"; then
  FAILED_STAGE="Agent Replay"
  exit 1
fi
REPLAY_STATUS="PASS"

echo "[w6-harness] endpoint safety gate (fail-closed, zero real API)"
if ! OCR_W6_BIN="$BIN" OCR_W6_ENDPOINT_GATE=1 \
  go test ./internal/agentreplay -run TestW6EndpointSafetyGate -v -count=1 2>&1 | tee "$REPORT_DIR/endpoint-safety.log"; then
  FAILED_STAGE="Endpoint Safety"
  exit 1
fi
ENDPOINT_STATUS="PASS"

echo "[w6-harness] stage 2A failed-item resume regression"
if ! OCR_W6_BIN="$BIN" OCR_W6_STAGE2A_GATE1=1 \
  go test ./internal/agentreplay -run TestW6Stage2AGate1 -v -count=1 2>&1 | tee "$REPORT_DIR/stage2a.log"; then
  FAILED_STAGE="Stage 2A"
  exit 1
fi
STAGE2A_STATUS="PASS"

# Fail-closed evidence checks: the summary must be derived from real logs.
ENDPOINT_HITS=$(sed -n 's/.*endpoint safety gate passed: \([0-9][0-9]*\) fake endpoint hit(s).*/\1/p' "$REPORT_DIR/endpoint-safety.log" | tail -1)
STAGE_LINE=$(grep -E 'Gate 1 \+ Stage 2A passed' "$REPORT_DIR/stage2a.log" | tail -1)
LLM_REQUESTS=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*llm_hits=\([0-9][0-9]*\).*/\1/p')
MCP_CALLS=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*mcp_calls=\([0-9][0-9]*\).*/\1/p')
CHECKPOINT=$(printf '%s\n' "$STAGE_LINE" | sed -n 's/.*resume_checkpoint=\([a-z]*\).*/\1/p')
if [ -z "$ENDPOINT_HITS" ] || [ -z "$LLM_REQUESTS" ] || [ -z "$MCP_CALLS" ] || [ -z "$CHECKPOINT" ]; then
  FAILED_STAGE="Evidence parsing"
  exit 1
fi
if [ "$LLM_REQUESTS" -gt 10 ]; then
  FAILED_STAGE="Request budget"
  exit 1
fi
echo "[w6-harness] passed"
