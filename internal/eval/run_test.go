// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/model"
)

func fakeReviewScript(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	path := filepath.Join(t.TempDir(), "fake-review")
	script := `#!/bin/sh
if [ -n "$FAKE_STDERR" ]; then printf '%s' "$FAKE_STDERR" >&2; fi
if [ -n "$FAKE_STDOUT" ]; then printf '%s' "$FAKE_STDOUT"; fi
exit "${FAKE_EXIT:-0}"
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func runFixture() (Runner, string, Instance) {
	repoDir := "/tmp/repo"
	inst := Instance{
		ID:         "acme__app-pr7@abcdef0",
		Repo:       "acme/app",
		PRNumber:   7,
		Language:   "Go",
		BaseCommit: "base123",
		HeadCommit: "head456",
		Comments:   []ReferenceComment{{Path: "a.go", StartLine: 1, EndLine: 1}},
	}
	runner := Runner{Config: ReviewConfig{
		Bin:            "/fake/ocr",
		Provider:       "openai",
		Model:          "test-model",
		Effort:         "high",
		Concurrency:    4,
		TimeoutMinutes: 15,
		MaxTools:       50,
		NoFilter:       true,
	}}
	return runner, repoDir, inst
}

func TestReviewArgs(t *testing.T) {
	runner, repoDir, inst := runFixture()

	got := runner.reviewArgs(repoDir, inst)
	want := []string{
		"review",
		"--repo", repoDir,
		"--from", "base123",
		"--to", "head456",
		"--format", "json",
		"--audience", "agent",
		"--concurrency", "4",
		"--timeout", "15",
		"--max-tools", "50",
		"--provider", "openai",
		"--model", "test-model",
		"--effort", "high",
		"--no-filter",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args =\n%#v\nwant\n%#v", got, want)
	}
}

func TestRunnerParsesSuccessfulReview(t *testing.T) {
	script := fakeReviewScript(t)
	payload := `{"schema_version":"v1","status":"success","llm":{"provider":"openai","model":"fake-model"},` +
		`"summary":{"total_tokens":150,"input_tokens":100,"output_tokens":50,"elapsed":"2.5s"},` +
		`"comments":[{"path":"a.go","content":"one","start_line":10,"end_line":11,"category":"bug","severity":"high"},` +
		`{"path":"b.go","content":"two","start_line":20,"end_line":20,"category":"security","severity":"critical"}]}`
	t.Setenv("FAKE_STDOUT", payload)
	t.Setenv("FAKE_EXIT", "0")

	runner := Runner{Config: ReviewConfig{Bin: script, TimeoutMinutes: 15}}
	run, err := runner.Run(context.Background(), t.TempDir(), fixtureInstanceForRun())
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != StatusOK || run.ExitCode != 0 {
		t.Fatalf("run status = %s exit = %d error = %q", run.Status, run.ExitCode, run.Error)
	}
	if run.Comments != 2 || len(run.Predictions) != 2 {
		t.Fatalf("comments = %d predictions = %d", run.Comments, len(run.Predictions))
	}
	if run.TotalTokens != 150 || run.InputTokens != 100 || run.OutputTokens != 50 {
		t.Fatalf("tokens = %#v", run)
	}
	if run.ElapsedSeconds != 2.5 {
		t.Fatalf("elapsed = %v, want 2.5", run.ElapsedSeconds)
	}
	if run.Model != "fake-model" || run.SchemaVersion != "v1" {
		t.Fatalf("metadata = %#v", run)
	}
}

func TestRunnerAcceptsManifestTerminalStates(t *testing.T) {
	script := fakeReviewScript(t)
	tests := []struct {
		status string
		exit   string
		want   string
	}{
		{"success", "0", StatusOK},
		{"complete", "0", StatusOK},
		{"skipped", "0", StatusOK},
		{"partial", "0", StatusOK},
		{"failed", "0", StatusFailed},
		{"complete", "3", StatusFailed},
	}
	for _, tt := range tests {
		t.Run(tt.status+"/exit-"+tt.exit, func(t *testing.T) {
			t.Setenv("FAKE_STDOUT", `{"status":"`+tt.status+`","comments":[]}`)
			t.Setenv("FAKE_EXIT", tt.exit)
			runner := Runner{Config: ReviewConfig{Bin: script}}
			run, err := runner.Run(context.Background(), t.TempDir(), fixtureInstanceForRun())
			if err != nil {
				t.Fatal(err)
			}
			if run.Status != tt.want {
				t.Fatalf("status = %s, want %s (review_status=%q error=%q)", run.Status, tt.want, run.ReviewStatus, run.Error)
			}
			if run.ReviewStatus != tt.status {
				t.Fatalf("review_status = %q, want %q", run.ReviewStatus, tt.status)
			}
		})
	}
}

func TestRunnerRecordsNonZeroExit(t *testing.T) {
	script := fakeReviewScript(t)
	t.Setenv("FAKE_STDOUT", `{"status":"success","comments":[]}`)
	t.Setenv("FAKE_STDERR", "provider error")
	t.Setenv("FAKE_EXIT", "3")

	runner := Runner{Config: ReviewConfig{Bin: script}}
	run, err := runner.Run(context.Background(), t.TempDir(), fixtureInstanceForRun())
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != StatusFailed || run.ExitCode != 3 {
		t.Fatalf("run = %#v", run)
	}
	if !strings.Contains(run.Error, "code 3") || !strings.Contains(run.Stderr, "provider error") {
		t.Fatalf("error/stderr = %q / %q", run.Error, run.Stderr)
	}
}

func TestRunnerRecordsInvalidJSON(t *testing.T) {
	script := fakeReviewScript(t)
	t.Setenv("FAKE_STDOUT", "not json")
	t.Setenv("FAKE_EXIT", "0")

	runner := Runner{Config: ReviewConfig{Bin: script}}
	run, err := runner.Run(context.Background(), t.TempDir(), fixtureInstanceForRun())
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != StatusParseError || !strings.Contains(run.Error, "decode review JSON") {
		t.Fatalf("run = %#v", run)
	}
}

func TestReviewArgsForwardMemory(t *testing.T) {
	_, repoDir, inst := runFixture()
	runner := Runner{Config: ReviewConfig{Bin: "/fake/ocr", Memory: "on"}}

	got := runner.reviewArgs(repoDir, inst)
	found := false
	for i, arg := range got {
		if arg == "--memory" && i+1 < len(got) && got[i+1] == "on" {
			found = true
		}
	}
	if !found {
		t.Fatalf("--memory on missing from args: %#v", got)
	}

	offRunner := Runner{Config: ReviewConfig{Bin: "/fake/ocr", Memory: "off"}}
	for _, arg := range offRunner.reviewArgs(repoDir, inst) {
		if arg == "--memory" {
			t.Fatal("--memory must not be passed when off")
		}
	}
}

func TestRunnerTimesOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	path := filepath.Join(t.TempDir(), "slow-review")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := Runner{Config: ReviewConfig{Bin: path, InstanceTimeout: 100 * time.Millisecond}}
	run, err := runner.Run(context.Background(), t.TempDir(), fixtureInstanceForRun())
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != StatusTimeout {
		t.Fatalf("status = %s, want timeout", run.Status)
	}
}

func fixtureInstanceForRun() Instance {
	return Instance{
		ID:         "acme__app-pr7@abcdef0",
		Repo:       "acme/app",
		PRNumber:   7,
		Language:   "Go",
		BaseCommit: "base",
		HeadCommit: "head",
		Comments:   []ReferenceComment{{Path: "a.go", StartLine: 1, EndLine: 1}},
	}
}

func TestBuildReportShape(t *testing.T) {
	dataset := &Dataset{
		Name:     DatasetName,
		Version:  "v2",
		SHA256:   "abc",
		FrozenAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Instances: []Instance{
			{
				ID:       "a",
				Language: "Go",
				Comments: []ReferenceComment{{Path: "a.go", StartLine: 10, EndLine: 10, Category: "Code Defect"}},
			},
			{
				ID:       "b",
				Language: "Python",
				Comments: []ReferenceComment{{Path: "b.go", StartLine: 20, EndLine: 20, Category: "Security Vulnerability"}},
			},
		},
	}
	runs := []ReviewRun{
		{
			InstanceID:             "a",
			Status:                 StatusOK,
			TotalTokens:            100,
			ElapsedSeconds:         1,
			Model:                  "m1",
			Predictions:            []model.LlmComment{prediction("a.go", 11, "bug")},
			CoverageSelected:       2,
			CoverageCompleted:      1,
			CoverageExcluded:       1,
			UnreviewableReferences: 1,
		},
		{
			InstanceID:     "b",
			Status:         StatusOK,
			TotalTokens:    200,
			ElapsedSeconds: 3,
			Predictions:    []model.LlmComment{prediction("b.go", 30, "security")},
		},
	}
	report := BuildReport(dataset, ReportConfig{Effort: "high", Filter: true, Concurrency: 2, TimeoutMinutes: 15}, runs)

	if report.Schema != "ocr.eval/v1" {
		t.Fatalf("schema = %q", report.Schema)
	}
	if report.Dataset.Name != DatasetName || report.Dataset.Subset != 2 || report.Dataset.Version != "v2" {
		t.Fatalf("dataset = %#v", report.Dataset)
	}
	if report.Config.Model != "m1" || report.Config.Memory != "off" {
		t.Fatalf("config = %#v", report.Config)
	}
	if report.Metrics.TokensPerPR != 150 {
		t.Fatalf("tokens per PR = %v", report.Metrics.TokensPerPR)
	}
	if report.Metrics.P50Seconds != 2 || report.Metrics.P95Seconds != 2.9 {
		t.Fatalf("percentiles = %v / %v", report.Metrics.P50Seconds, report.Metrics.P95Seconds)
	}
	if !report.Metrics.Scored {
		t.Fatal("W2 report must be marked scored")
	}
	if report.Metrics.ByLanguage == nil || report.Metrics.ByCategory == nil {
		t.Fatalf("breakdowns must be objects: %#v", report.Metrics)
	}
	if report.Metrics.Predictions != 2 || report.Metrics.References != 2 || report.Metrics.Matched != 1 {
		t.Fatalf("counts = %#v", report.Metrics)
	}
	if report.Metrics.Precision != 0.5 || report.Metrics.Recall != 0.5 || report.Metrics.F1 != 0.5 {
		t.Fatalf("scores = %v/%v/%v", report.Metrics.Precision, report.Metrics.Recall, report.Metrics.F1)
	}
	if report.Metrics.ByLanguage["Go"].F1 != 1 || report.Metrics.ByLanguage["Python"].F1 != 0 {
		t.Fatalf("language scores = %#v", report.Metrics.ByLanguage)
	}
	if report.Metrics.ByCategory["bug"].F1 != 1 || report.Metrics.ByCategory["security"].F1 != 0 {
		t.Fatalf("category scores = %#v", report.Metrics.ByCategory)
	}
	if report.Failures.Missed != 1 || report.Failures.Mislocated != 1 || report.Failures.FalsePositive != 0 {
		t.Fatalf("failures = %#v", report.Failures)
	}
	if report.Metrics.Coverage != 0.5 {
		t.Fatalf("coverage = %v, want 0.5 (1 completed / 2 selected)", report.Metrics.Coverage)
	}
	if report.Metrics.UnreviewableReferences != 1 || report.Failures.Unreviewable != 1 {
		t.Fatalf("unreviewable = %d / %d, want 1 / 1", report.Metrics.UnreviewableReferences, report.Failures.Unreviewable)
	}
	// prediction at line 11 vs reference [10,10] -> distance 1, within tolerance
	if report.Metrics.LineDistance.Exact != 0 || report.Metrics.LineDistance.Within3 != 1 {
		t.Fatalf("line distance = %#v", report.Metrics.LineDistance)
	}

	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema", "dataset", "config", "metrics", "failures", "runs"} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("report missing %q: %s", key, data)
		}
	}
	var metrics map[string]json.RawMessage
	if err := json.Unmarshal(raw["metrics"], &metrics); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"precision", "recall", "f1", "by_language", "by_category", "tokens_per_pr", "p50_seconds", "p95_seconds", "cost_per_pr_usd"} {
		if _, ok := metrics[key]; !ok {
			t.Fatalf("metrics missing %q: %s", key, raw["metrics"])
		}
	}
	var byLanguage map[string]Score
	if err := json.Unmarshal(metrics["by_language"], &byLanguage); err != nil {
		t.Fatal(err)
	}
	if byLanguage["Go"].F1 != 1 || byLanguage["Python"].F1 != 0 {
		t.Fatalf("JSON language scores = %#v", byLanguage)
	}
	var byCategory map[string]Score
	if err := json.Unmarshal(metrics["by_category"], &byCategory); err != nil {
		t.Fatal(err)
	}
	if byCategory["bug"].Precision != 1 || byCategory["security"].Recall != 0 {
		t.Fatalf("JSON category scores = %#v", byCategory)
	}
}

func TestPercentile(t *testing.T) {
	values := []float64{4, 1, 3, 2}
	if got := percentile(values, 0.5); got != 2.5 {
		t.Fatalf("p50 = %v, want 2.5", got)
	}
	if got := percentile(values, 0.95); got != 3.85 {
		t.Fatalf("p95 = %v, want 3.85", got)
	}
	if got := percentile(nil, 0.5); got != 0 {
		t.Fatalf("empty percentiles = %v", got)
	}
}

func TestParseElapsed(t *testing.T) {
	if got := parseElapsed("1m30s", 9); got != 90 {
		t.Fatalf("parseElapsed = %v", got)
	}
	if got := parseElapsed("bad", 7); got != 7 {
		t.Fatalf("fallback = %v", got)
	}
}

func TestParsePostProcessStats(t *testing.T) {
	stderr := "[eval] noise\n" +
		"[ocr] postprocess: suppressed 5 comment(s)\n" +
		"[ocr] postprocess:   suppressed: 2\n" +
		"[ocr] postprocess:   suppressed_location: 3\n"
	stats := parsePostProcessStats(stderr)
	if stats == nil || stats.Suppressed != 5 {
		t.Fatalf("stats = %#v", stats)
	}
	if stats.ByReason["suppressed"] != 2 || stats.ByReason["suppressed_location"] != 3 {
		t.Fatalf("by_reason = %#v", stats.ByReason)
	}
	if parsePostProcessStats("no stats here") != nil {
		t.Fatal("missing block must yield nil")
	}
}
