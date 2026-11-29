// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/memory"
	"github.com/alibaba/open-code-review/internal/model"
)

func rescoreDataset() *Dataset {
	return &Dataset{
		Name:    DatasetName,
		Version: "v2",
		Instances: []Instance{
			{
				ID:       "acme__app-pr1@h1",
				Language: "Go",
				Comments: []ReferenceComment{{Path: "a.go", StartLine: 10, EndLine: 10, Category: "Code Defect"}},
			},
			{
				ID:       "acme__app-pr2@h2",
				Language: "Go",
				Comments: []ReferenceComment{{Path: "b.go", StartLine: 20, EndLine: 20, Category: "Code Defect"}},
			},
		},
	}
}

func rescoreComment(path, content, category string, line int) model.LlmComment {
	return model.LlmComment{
		Path:      path,
		Content:   content,
		StartLine: line,
		EndLine:   line,
		Category:  category,
		Severity:  "medium",
	}
}

func rescoreRuns() []ReviewRun {
	return []ReviewRun{
		{
			InstanceID:     "acme__app-pr1@h1",
			Status:         StatusOK,
			TotalTokens:    100,
			ElapsedSeconds: 1,
			Predictions: []model.LlmComment{
				rescoreComment("a.go", "real defect", "bug", 10), // exact match
				rescoreComment("zz.go", "noise text", "bug", 1),  // false positive
			},
		},
		{
			InstanceID:     "acme__app-pr2@h2",
			Status:         StatusOK,
			TotalTokens:    50,
			ElapsedSeconds: 1,
			Predictions:    []model.LlmComment{rescoreComment("b.go", "real defect two", "bug", 20)},
		},
	}
}

func TestRescoreReproducesFreshMetrics(t *testing.T) {
	dataset := rescoreDataset()
	fresh := BuildReport(dataset, ReportConfig{Model: "m", Effort: "high"}, rescoreRuns())

	// Roundtrip through JSON to simulate reading a report file.
	data, err := json.Marshal(fresh)
	if err != nil {
		t.Fatal(err)
	}
	var fromFile Report
	if err := json.Unmarshal(data, &fromFile); err != nil {
		t.Fatal(err)
	}

	rescored, err := Rescore(dataset, fromFile, "")
	if err != nil {
		t.Fatal(err)
	}
	if rescored.Metrics.Precision != fresh.Metrics.Precision ||
		rescored.Metrics.Recall != fresh.Metrics.Recall ||
		rescored.Metrics.F1 != fresh.Metrics.F1 {
		t.Fatalf("rescored P/R/F1 = %v/%v/%v, want %v/%v/%v",
			rescored.Metrics.Precision, rescored.Metrics.Recall, rescored.Metrics.F1,
			fresh.Metrics.Precision, fresh.Metrics.Recall, fresh.Metrics.F1)
	}
	if rescored.Failures != fresh.Failures {
		t.Fatalf("rescored failures = %#v, want %#v", rescored.Failures, fresh.Failures)
	}
	if rescored.Metrics.Matched != fresh.Metrics.Matched || rescored.Metrics.TokensPerPR != fresh.Metrics.TokensPerPR {
		t.Fatalf("rescored metrics drifted: %#v vs %#v", rescored.Metrics, fresh.Metrics)
	}
}

func TestRescoreRejectsWrongDataset(t *testing.T) {
	data, err := json.Marshal(BuildReport(rescoreDataset(), ReportConfig{}, rescoreRuns()))
	if err != nil {
		t.Fatal(err)
	}
	var report Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}

	empty := &Dataset{Name: DatasetName, Instances: nil}
	if _, err := Rescore(empty, report, ""); err == nil {
		t.Fatal("predictions for unknown instances must be rejected")
	}

	report.Schema = "other/v1"
	if _, err := Rescore(rescoreDataset(), report, ""); err == nil {
		t.Fatal("foreign schema must be rejected")
	}
}

func TestMemorySeedLabelsOnlyUnmatched(t *testing.T) {
	dataset := rescoreDataset()
	report := BuildReport(dataset, ReportConfig{}, rescoreRuns())
	now := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

	store, count, err := MemorySeed(dataset, report, now)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("seeded %d false positives, want 1 (only the unmatched prediction)", count)
	}

	// Each FP seeds two channels: an exact-content key and a location key.
	entries := store.List()
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2 (content + location)", len(entries))
	}
	wantKey := memory.KeyIssueFingerprint("bug", "noise text")
	kinds := map[string]memory.Entry{}
	for _, entry := range entries {
		kinds[entry.Kind] = entry
		if entry.Scope != "" {
			t.Fatalf("seed entries must be global, got scope %q", entry.Scope)
		}
	}
	if kinds[memory.EntryKindContent].Key != wantKey {
		t.Fatalf("content key = %s, want %s", kinds[memory.EntryKindContent].Key, wantKey)
	}
	loc := kinds[memory.EntryKindLocation]
	if loc.Path != "zz.go" || loc.StartLine != 1 || loc.EndLine != 1 {
		t.Fatalf("location entry = %#v", loc)
	}

	// The matched prediction ("real defect") must never be seeded.
	matched := memory.KeyIssueFingerprint("bug", "real defect")
	if _, ok := store.Lookup(matched, "/any", now); ok {
		t.Fatal("a matched prediction must never be seeded")
	}
}
