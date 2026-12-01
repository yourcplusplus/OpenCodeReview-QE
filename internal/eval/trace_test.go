// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"os"
	"path/filepath"
	"testing"
)

const partialTrace = `{"type":"session_start","timestamp":"2026-11-29T03:47:16Z","model":"deepseek-flash","diffFrom":"base1","diffTo":"head1"}
{"type":"llm_response","filePath":"a.go,b.go","usage":{"prompt_tokens":100,"completion_tokens":50}}
{"type":"llm_response","filePath":"__grouping__","usage":{"prompt_tokens":10,"completion_tokens":5}}
{"type":"tool_call","tool_name":"file_read","ok":false,"result":"file not found"}
{"type":"tool_call","tool_name":"code_comment","ok":true}
{"type":"review_item_failed","filePath":"b.go","error":"main_task did not complete before stopping (round 1/2)"}
{"type":"llm_error","error":"temporary"}
{"type":"session_end","duration_seconds":12.5,"llm_failures":1,"run_manifest":{"terminal_state":"partial","input":{"resolved_base":"base1","resolved_head":"head1"},"coverage":{"selected":[{"path":"a.go"},{"path":"b.go"}],"completed":[{"path":"a.go"}],"failed":[{"path":"b.go","classification":"budget","reason":"reached the aggregate token budget before finishing"}]}}}
{not json`

func writeTrace(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestParseSessionFileProfilesRun(t *testing.T) {
	path := writeTrace(t, t.TempDir(), "trace.jsonl", partialTrace)
	run, err := ParseSessionFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if run.HeadCommit != "head1" || run.Model != "deepseek-flash" {
		t.Fatalf("identity = %#v", run)
	}
	if run.Tokens != 165 {
		t.Fatalf("tokens = %d, want 165 (prompt+completion; grouping included)", run.Tokens)
	}
	if len(run.Groups) != 1 || len(run.Groups[0].Paths) != 2 || run.Groups[0].Tokens != 150 {
		t.Fatalf("groups = %#v", run.Groups)
	}
	if run.ToolCalls != 2 || run.ToolFailures != 1 || run.ToolFailuresBy["file_read"] != 1 {
		t.Fatalf("tool stats = %#v", run)
	}
	if run.TaskRetries != 1 || run.LLMErrors != 2 {
		t.Fatalf("retries/errors = %d/%d", run.TaskRetries, run.LLMErrors)
	}
	cov := run.Coverage
	if cov.Selected != 2 || cov.Completed != 1 || cov.Failed != 1 || cov.FailedByClass["budget"] != 1 {
		t.Fatalf("coverage = %#v", cov)
	}
	if run.TerminalState != "partial" || run.ElapsedSeconds != 12.5 {
		t.Fatalf("terminal/elapsed = %q/%v", run.TerminalState, run.ElapsedSeconds)
	}
}

func TestParseSessionFileRejectsMissingStart(t *testing.T) {
	path := writeTrace(t, t.TempDir(), "empty.jsonl", `{"type":"session_end","duration_seconds":1}`)
	if _, err := ParseSessionFile(path); err == nil {
		t.Fatal("a trace without session_start must be rejected")
	}
}

func TestSummarizeAggregatesCoverageAndFailures(t *testing.T) {
	complete := TraceRun{
		TerminalState: "complete",
		Tokens:        100,
		Coverage:      TraceRunCoverage{Selected: 2, Completed: 2},
		ToolCalls:     10,
	}
	partial, err := ParseSessionFile(writeTrace(t, t.TempDir(), "trace.jsonl", partialTrace))
	if err != nil {
		t.Fatal(err)
	}
	summary := Summarize([]TraceRun{complete, partial})
	if summary.Runs != 2 || summary.Complete != 1 || summary.Partial != 1 {
		t.Fatalf("states = %#v", summary)
	}
	if summary.Selected != 4 || summary.Completed != 3 || summary.Coverage != 0.75 {
		t.Fatalf("coverage = %#v", summary)
	}
	if summary.FailedItems != 1 || summary.FailedByClass["budget"] != 1 {
		t.Fatalf("failed items = %#v", summary)
	}
	if summary.ToolCalls != 12 || summary.ToolFailures != 1 || summary.TaskRetries != 1 {
		t.Fatalf("tool stats = %#v", summary)
	}
}

func TestJoinTraceReportPicksClosestElapsed(t *testing.T) {
	far := TraceRun{HeadCommit: "head1", ElapsedSeconds: 60}
	near := TraceRun{HeadCommit: "head1", ElapsedSeconds: 12.4}
	report := Report{Runs: []ReviewRun{{
		InstanceID:     "acme__app-pr1@h1",
		Repo:           "acme/app",
		HeadCommit:     "head1",
		ElapsedSeconds: 12.5,
	}}}
	joined := JoinTraceReport([]TraceRun{far, near}, report)
	if joined[1].InstanceID != "acme__app-pr1@h1" || joined[1].Repo != "acme/app" {
		t.Fatalf("closest trace must be joined: %#v", joined)
	}
	if joined[0].InstanceID != "" {
		t.Fatalf("farther trace must stay unjoined: %#v", joined[0])
	}
}

func TestBuildTraceReportFiltersUnjoinedRuns(t *testing.T) {
	dir := t.TempDir()
	writeTrace(t, dir, "one.jsonl", partialTrace)
	report := &Report{Runs: []ReviewRun{{
		InstanceID:     "acme__app-pr1@h1",
		Repo:           "acme/app",
		HeadCommit:     "head1",
		ElapsedSeconds: 12.5,
	}}}
	trace, err := BuildTraceReport(dir, report)
	if err != nil {
		t.Fatal(err)
	}
	if trace.Schema != "ocr.eval-trace/v1" || len(trace.Runs) != 1 || trace.Summary.Runs != 1 {
		t.Fatalf("trace = %#v", trace)
	}
	if trace.Runs[0].InstanceID != "acme__app-pr1@h1" {
		t.Fatalf("run identity = %#v", trace.Runs[0])
	}
}
