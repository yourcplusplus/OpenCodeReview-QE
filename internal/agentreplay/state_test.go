// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agentreplay

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/alibaba/open-code-review/internal/session"
)

type p1aCaseResult struct {
	Name              string `json:"name"`
	PersistedResult   bool   `json:"persisted_result"`
	Checkpoint        string `json:"checkpoint"`
	ExpectedResults   int    `json:"expected_results"`
	PersistedResults  int    `json:"persisted_results"`
	MissingResultIdx  []int  `json:"missing_result_indices,omitempty"`
	ResumeItemFound   bool   `json:"resume_item_found"`
	ReusableItemFound bool   `json:"reusable_item_found"`
	EvidenceClass     string `json:"evidence_class"`
	Note              string `json:"note,omitempty"`
}

type p1aReport struct {
	Schema      string          `json:"schema"`
	GeneratedAt string          `json:"generated_at"`
	Evidence    string          `json:"evidence"`
	Cases       []p1aCaseResult `json:"cases"`
}

func writeA1Session(t *testing.T, records []map[string]any) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	repoDir := t.TempDir()
	sessionID := "p1a-session"
	path, err := session.SessionFilePath(repoDir, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	for _, record := range records {
		if err := encoder.Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	return repoDir, sessionID
}

func a1Records(withResult, withCheckpoint bool) []map[string]any {
	records := []map[string]any{
		{
			"type": "session_start", "sessionId": "p1a-session", "cwd": "/tmp/p1a",
			"reviewMode": "range", "diffFrom": "base", "diffTo": "head",
		},
		{
			"type": "llm_response", "filePath": "a.go", "taskType": "main_task",
			"tool_calls": []map[string]any{{
				"id": "c1", "name": "file_read", "arguments": `{"file_path":"a.go"}`,
			}},
		},
	}
	if withResult {
		records = append(records, map[string]any{
			"type": "tool_call", "filePath": "a.go", "taskType": "main_task",
			"tool_name": "file_read", "arguments": `{"file_path":"a.go"}`,
			"ok": true, "result": "package main",
		})
	}
	if withCheckpoint {
		records = append(records, map[string]any{
			"type": "review_item_done", "filePath": "a.go", "newPath": "a.go",
			"fingerprint": "fp", "comments": []any{},
		})
	}
	records = append(records, map[string]any{
		"type": "session_end", "duration_seconds": 1,
		"run_manifest": map[string]any{
			"schema_version": "ocr.run-manifest/v1", "run_id": "p1a-session",
			"operation": "review", "terminal_state": "complete",
			"coverage": map[string]any{
				"selected":  []any{map[string]any{"path": "a.go", "fingerprint": "fp"}},
				"completed": []any{map[string]any{"path": "a.go", "fingerprint": "fp"}},
			},
		},
	})
	return records
}

func runA1Case(t *testing.T, name string, withResult, withCheckpoint bool, note string) p1aCaseResult {
	t.Helper()
	repoDir, sessionID := writeA1Session(t, a1Records(withResult, withCheckpoint))
	state, err := ObserveGroupState(mustSessionPath(t, repoDir, sessionID), "a.go")
	if err != nil {
		t.Fatal(err)
	}
	resume, err := session.LoadReviewResumeState(repoDir, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	_, itemFound := resume.Item("fp")
	_, reusableFound := resume.ReusableItem("fp")
	return p1aCaseResult{
		Name:              name,
		PersistedResult:   state.PersistedResults > 0,
		Checkpoint:        string(state.CheckpointSummary()),
		ExpectedResults:   state.ExpectedResults,
		PersistedResults:  state.PersistedResults,
		MissingResultIdx:  state.MissingResultIdx,
		ResumeItemFound:   itemFound,
		ReusableItemFound: reusableFound,
		EvidenceClass:     "A1_manual_constructed_session",
		Note:              note,
	}
}

func mustSessionPath(t *testing.T, repoDir, sessionID string) string {
	t.Helper()
	path, err := session.SessionFilePath(repoDir, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestW6Phase1P1A(t *testing.T) {
	if os.Getenv("OCR_W6_PHASE1_P1A") != "1" {
		t.Skip("set OCR_W6_PHASE1_P1A=1 to run the A1 manual state matrix")
	}
	report := p1aReport{
		Schema:      "ocr.w6-phase1-p1a/v1",
		GeneratedAt: "2026-12-02",
		Evidence:    "manual constructed session; not evidence that production execution produces these states",
	}
	cases := []p1aCaseResult{
		runA1Case(t, "R1_C1", true, true, "normal completed group"),
		runA1Case(t, "R1_C0", true, false, "result persisted, checkpoint missing; resume has no item"),
		runA1Case(t, "R0_C1", false, true, "artificial: checkpoint claims done with no persisted result; not production-reachable"),
		runA1Case(t, "R0_C0", false, false, "neither result nor checkpoint"),
	}
	report.Cases = cases
	payload, _ := json.MarshalIndent(report, "", "  ")
	output := os.Getenv("OCR_W6_PHASE1_P1A_OUT")
	if output == "" {
		output = filepath.Join("..", "..", "eval-results", "w6-phase1-p1a.json")
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, result := range cases {
		t.Logf("%s: persisted=%d/%d checkpoint=%s item=%t reusable=%t",
			result.Name, result.PersistedResults, result.ExpectedResults,
			result.Checkpoint, result.ResumeItemFound, result.ReusableItemFound)
	}
	if !cases[0].ReusableItemFound || cases[1].ResumeItemFound || !cases[2].ResumeItemFound || cases[3].ResumeItemFound {
		t.Fatalf("A1 recovery matrix did not match expected checkpoint semantics: %+v", cases)
	}
}

func TestObserveGroupStateRequiresResultRecord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repoDir := t.TempDir()
	sessionID := "p1a-result-shape"
	path, err := session.SessionFilePath(repoDir, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	records := []map[string]any{
		{
			"type": "llm_response", "filePath": "a.go", "taskType": "main_task",
			"tool_calls": []map[string]any{
				{"id": "c1", "name": "file_read", "arguments": `{"file_path":"a.go"}`},
				{"id": "c2", "name": "file_read", "arguments": `{"file_path":"b.go"}`},
			},
		},
		{
			// Result-shaped record: counts as R.
			"type": "tool_call", "filePath": "a.go", "taskType": "main_task",
			"tool_name": "file_read", "arguments": `{"file_path":"a.go"}`,
			"ok": true, "result": "package main",
		},
		{
			// Request-shaped record: no ok/result, must not count as R.
			"type": "tool_call", "filePath": "a.go", "taskType": "main_task",
			"tool_name": "file_read", "arguments": `{"file_path":"b.go"}`,
		},
	}
	encoder := json.NewEncoder(file)
	for _, record := range records {
		if err := encoder.Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	state, err := ObserveGroupState(path, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	if state.ExpectedResults != 2 || state.PersistedResults != 1 {
		t.Fatalf("state = %+v, want 2 expected and 1 persisted", state)
	}
	if len(state.MissingResultIdx) != 1 || state.MissingResultIdx[0] != 1 {
		t.Fatalf("missing indices = %v, want [1]", state.MissingResultIdx)
	}
	if state.MemoryObservable {
		t.Fatal("persisted-only probe must not claim memory observability")
	}
	fmt.Sprint(state)
}
