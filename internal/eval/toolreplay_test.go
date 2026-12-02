// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/tool"
)

func writeReplaySession(t *testing.T, records []map[string]any) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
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
	return path
}

func replayCall(id, name, args string) map[string]any {
	return map[string]any{"id": id, "name": name, "arguments": args}
}

func replayToolCall(name, args string, ok bool, result string) map[string]any {
	return map[string]any{
		"type": "tool_call", "filePath": "a.go", "taskType": "main_task",
		"tool_name": name, "arguments": args, "ok": ok, "result": result,
	}
}

func TestExtractToolReplayTurns(t *testing.T) {
	path := writeReplaySession(t, []map[string]any{
		{"type": "llm_response", "filePath": "a.go", "taskType": "main_task", "timestamp": "2026-01-01T00:00:00Z",
			"tool_calls": []map[string]any{
				replayCall("1", "file_read", `{"file_path":"a.go"}`),
				replayCall("2", "code_search", `{"search_text":"needle"}`),
			}},
		replayToolCall("file_read", `{"file_path":"a.go"}`, true, "alpha"),
		replayToolCall("code_search", `{"search_text":"needle"}`, false, "bad regex"),
		{"type": "llm_response", "filePath": "a.go", "taskType": "main_task",
			"tool_calls": []map[string]any{
				replayCall("3", "file_read", `{"file_path":"a.go"}`),
				replayCall("4", "file_read", `{"file_path":"a.go"}`),
			}},
		replayToolCall("file_read", `{"file_path":"a.go"}`, true, "alpha"),
		replayToolCall("file_read", `{"file_path":"a.go"}`, true, "alpha"),
		{"type": "llm_response", "filePath": "a.go", "taskType": "main_task",
			"tool_calls": []map[string]any{
				replayCall("5", "file_read", `{"file_path":"a.go"}`),
			}},
		replayToolCall("file_read", `{"file_path":"a.go"}`, true, "alpha"),
		{"type": "llm_response", "filePath": "a.go", "taskType": "main_task",
			"tool_calls": []map[string]any{
				replayCall("6", "code_comment", `{"comments":[]}`),
				replayCall("7", "task_done", `{"state":"DONE"}`),
			}},
		replayToolCall("code_comment", `{"comments":[]}`, true, "(async)"),
	})

	extraction, err := ExtractToolReplayTurns([]TraceRun{{
		SessionPath: path, SessionID: "s1", InstanceID: "inst", Repo: "o/r",
		BaseCommit: "base", HeadCommit: "head", ElapsedSeconds: 12,
	}})
	if err != nil {
		t.Fatal(err)
	}
	cov := extraction.Coverage
	if cov.MultiToolTurns != 3 || cov.MultiToolCalls != 6 {
		t.Fatalf("multi tool coverage = %+v", cov)
	}
	if cov.MixedTurns != 1 || cov.MixedCalls != 2 {
		t.Fatalf("mixed coverage = %+v", cov)
	}
	if cov.PureReadonlyTurns != 3 || cov.PureReadonlyCalls != 5 {
		t.Fatalf("pure coverage = %+v", cov)
	}
	if cov.PureReadonlyBatches != 2 || cov.PureReadonlyBatchCalls != 4 {
		t.Fatalf("batch coverage = %+v", cov)
	}
	if cov.SingleReadonlyTurns != 1 || cov.SingleReadonlyCalls != 1 {
		t.Fatalf("single coverage = %+v", cov)
	}
	if cov.ExpectedFailures != 1 {
		t.Fatalf("expected failures = %d, want 1", cov.ExpectedFailures)
	}
	if len(extraction.Turns) != 4 {
		t.Fatalf("turns = %d, want 4", len(extraction.Turns))
	}
	duplicate := extraction.Turns[1]
	if len(duplicate.Calls) != 2 || !duplicate.AllRecorded() {
		t.Fatalf("duplicate batch lost calls/results: %+v", duplicate)
	}
	mixed := extraction.Turns[3]
	if mixed.AllReadOnly() || mixed.AllRecorded() {
		t.Fatalf("mixed turn should be non-read-only/incomplete: %+v", mixed)
	}
}

func TestCorrectnessTrackerKeepsDuplicateCalls(t *testing.T) {
	turn := ToolReplayTurn{
		ID: "t1",
		Calls: []ToolReplayCall{
			{ID: "c1", Name: "file_read", Arguments: `{"file_path":"a.go"}`},
			{ID: "c2", Name: "file_read", Arguments: `{"file_path":"a.go"}`},
		},
		Recorded:  []ToolReplayResult{{OK: true, Result: "alpha"}, {OK: true, Result: "alpha"}},
		HasResult: []bool{true, true},
	}
	tracker := newCorrectnessTracker([]ToolReplayTurn{turn})
	tracker.record(turn, []ToolReplayOutcome{
		{CallID: "c1", Name: "file_read", Content: "alpha", OK: true},
		{CallID: "c2", Name: "file_read", Content: "alpha", OK: true},
	})
	summary := tracker.summary()
	if summary.expected != 2 || summary.observed != 2 || summary.matched != 2 {
		t.Fatalf("duplicate calls were deduplicated: %+v", summary)
	}
}

func TestSummarizeModesAndVerdict(t *testing.T) {
	makeSample := func(serial, par2, par4 float64) batchSample {
		return batchSample{
			Turn:   ToolReplayTurn{ID: "b", InstanceID: "i", Calls: []ToolReplayCall{{Name: "file_read"}, {Name: "file_read"}}},
			Serial: []float64{serial, serial, serial, serial, serial},
			Modes: map[int][]float64{
				2: {par2, par2, par2, par2, par2},
				4: {par4, par4, par4, par4, par4},
			},
			Valid: true,
		}
	}
	samples := []batchSample{makeSample(10, 5, 4), makeSample(10, 6, 4)}
	summaries, latencies := summarizeModes(samples, []int{1, 2, 4}, 5)
	if len(latencies) != 2 {
		t.Fatalf("latencies = %d", len(latencies))
	}
	if len(summaries) != 2 || summaries[0].Mode != 2 || summaries[1].Mode != 4 {
		t.Fatalf("summaries = %+v", summaries)
	}
	if summaries[0].P50Improvement < 0.44 || summaries[0].P50Improvement > 0.46 {
		t.Fatalf("mode 2 p50 = %v", summaries[0].P50Improvement)
	}
	if summaries[0].P90Ratio > 0.61 {
		t.Fatalf("mode 2 p90 ratio = %v", summaries[0].P90Ratio)
	}
	if summaries[0].CumulativeImprovement < 0.44 || summaries[0].CumulativeImprovement > 0.46 {
		t.Fatalf("mode 2 cumulative = %v", summaries[0].CumulativeImprovement)
	}

	coverage := ToolReplayCoverage{
		PureReadonlyBatches:    toolReplayExpectedBatches,
		PureReadonlyBatchCalls: toolReplayExpectedBatchCalls,
	}
	correctness := ToolReplayCorrectness{
		BatchCallsExpected: toolReplayExpectedBatchCalls,
		BatchCallsObserved: toolReplayExpectedBatchCalls,
		BatchCallsMatched:  toolReplayExpectedBatchCalls,
	}
	envelope := ToolReplayEnvelopeSummary{
		SerialSeconds:   10,
		ParallelSeconds: map[string]float64{"2": 5, "4": 4},
		Matched:         true,
		GitSamplerOK:    true,
		MaxGitChildren:  4,
	}
	cfg := ToolReplayConfig{MaxGitProcs: 16, RaceTested: true}
	verdict := evaluateVerdict(cfg, coverage, correctness, summaries, envelope, 0)
	if verdict.Decision != "GO" || verdict.ChosenConcurrency != 2 {
		t.Fatalf("verdict = %+v, want GO mode 2", verdict)
	}
	cfg.RaceTested = false
	verdict = evaluateVerdict(cfg, coverage, correctness, summaries, envelope, 0)
	if verdict.Decision != "INCONCLUSIVE" {
		t.Fatalf("verdict without race = %+v, want INCONCLUSIVE", verdict)
	}
}

func TestVerdictRejectsRegressedEnvelope(t *testing.T) {
	coverage := ToolReplayCoverage{
		PureReadonlyBatches:    toolReplayExpectedBatches,
		PureReadonlyBatchCalls: toolReplayExpectedBatchCalls,
	}
	correctness := ToolReplayCorrectness{
		BatchCallsExpected: toolReplayExpectedBatchCalls,
		BatchCallsObserved: toolReplayExpectedBatchCalls,
		BatchCallsMatched:  toolReplayExpectedBatchCalls,
	}
	modes := []ToolReplayModeSummary{{
		Mode: 2, Batches: 245, P50Improvement: 0.30, P90Ratio: 0.95, CumulativeImprovement: 0.25,
	}}
	envelope := ToolReplayEnvelopeSummary{
		SerialSeconds:   10,
		ParallelSeconds: map[string]float64{"2": 11},
		Matched:         true,
		GitSamplerOK:    true,
		MaxGitChildren:  4,
	}
	verdict := evaluateVerdict(ToolReplayConfig{MaxGitProcs: 16, RaceTested: true}, coverage, correctness, modes, envelope, 0)
	if verdict.Decision != "NO_GO" {
		t.Fatalf("verdict = %+v, want NO_GO", verdict)
	}
}

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeGitFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReplayRealProvidersMatchSerialAndParallel(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	runGitTest(t, dir, "init", "--quiet")
	runGitTest(t, dir, "config", "user.email", "test@example.com")
	runGitTest(t, dir, "config", "user.name", "test")
	writeGitFile(t, dir, "a.txt", "alpha\n")
	runGitTest(t, dir, "add", ".")
	runGitTest(t, dir, "commit", "--quiet", "-m", "base")
	base := runGitTest(t, dir, "rev-parse", "HEAD")
	writeGitFile(t, dir, "a.txt", "alpha\nbeta\n")
	writeGitFile(t, dir, "b.txt", "beta\n")
	runGitTest(t, dir, "add", ".")
	runGitTest(t, dir, "commit", "--quiet", "-m", "head")
	head := runGitTest(t, dir, "rev-parse", "HEAD")

	providers, err := newToolReplayProviders(context.Background(), dir, base, head, 4)
	if err != nil {
		t.Fatal(err)
	}
	turn := ToolReplayTurn{
		ID: "real",
		Calls: []ToolReplayCall{
			{ID: "1", Name: "file_read", Arguments: `{"file_path":"a.txt"}`},
			{ID: "2", Name: "code_search", Arguments: `{"search_text":"beta"}`},
			{ID: "3", Name: "file_find", Arguments: `{"query_name":"b.txt"}`},
			{ID: "4", Name: "file_read_diff", Arguments: `{"path_array":["a.txt"]}`},
		},
	}
	serial, err := executeReplayTurn(context.Background(), turn, providers, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i, outcome := range serial.Outcomes {
		if !outcome.OK {
			t.Fatalf("serial call %d failed: %s", i, outcome.Err)
		}
		if outcome.Content == "" {
			t.Fatalf("serial call %d returned empty content", i)
		}
	}
	if !strings.Contains(serial.Outcomes[0].Content, "beta") {
		t.Fatalf("file_read content = %q", serial.Outcomes[0].Content)
	}
	if !strings.Contains(serial.Outcomes[1].Content, "a.txt") {
		t.Fatalf("code_search content = %q", serial.Outcomes[1].Content)
	}
	if !strings.Contains(serial.Outcomes[2].Content, "b.txt") {
		t.Fatalf("file_find content = %q", serial.Outcomes[2].Content)
	}
	if !strings.Contains(serial.Outcomes[3].Content, "beta") {
		t.Fatalf("file_read_diff content = %q", serial.Outcomes[3].Content)
	}

	turn.Recorded = make([]ToolReplayResult, len(serial.Outcomes))
	turn.HasResult = make([]bool, len(serial.Outcomes))
	for i, outcome := range serial.Outcomes {
		turn.Recorded[i] = ToolReplayResult{OK: outcome.OK, Result: outcome.Content}
		turn.HasResult[i] = true
	}
	for _, concurrency := range []int{2, 4} {
		parallel, err := executeReplayTurn(context.Background(), turn, providers, concurrency)
		if err != nil {
			t.Fatal(err)
		}
		if mismatches := validateTurn(turn, parallel.Outcomes); len(mismatches) > 0 {
			t.Fatalf("parallel %d mismatches: %v", concurrency, mismatches)
		}
		for i := range parallel.Outcomes {
			if parallel.Outcomes[i].CallID != turn.Calls[i].ID {
				t.Fatalf("parallel %d call order = %+v", concurrency, parallel.Outcomes)
			}
		}
	}
}

func TestExecuteReplayTurnCancellation(t *testing.T) {
	reg := tool.NewRegistry()
	reg.Register(tool.NewBuiltin(tool.Dynamic("wait_ctx"), func(ctx context.Context, _ map[string]any) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}))
	reg.Freeze()
	providers := &toolReplayProviders{registry: reg}
	turn := ToolReplayTurn{
		ID: "cancel",
		Calls: []ToolReplayCall{
			{ID: "1", Name: "wait_ctx", Arguments: `{}`},
			{ID: "2", Name: "wait_ctx", Arguments: `{}`},
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_, _ = executeReplayTurn(ctx, turn, providers, 2)
		close(done)
	}()
	time.Sleep(10 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("executeReplayTurn did not exit after context cancellation")
	}
}

func TestParseToolReplayArgs(t *testing.T) {
	args, err := parseToolReplayArgs(`null`)
	if err != nil || args == nil {
		t.Fatalf("null arguments = %+v, %v", args, err)
	}
	if _, err := parseToolReplayArgs(`{`); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}
