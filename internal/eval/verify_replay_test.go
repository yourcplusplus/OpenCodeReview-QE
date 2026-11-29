// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/verify"
)

// scriptedJudge returns one verdict per call, in order.
type scriptedJudge struct {
	responses []string
	calls     int
}

func (f *scriptedJudge) CompletionsWithCtx(_ context.Context, _ llm.ChatRequest) (*llm.ChatResponse, error) {
	f.calls++
	content := f.responses[0]
	f.responses = f.responses[1:]
	return &llm.ChatResponse{
		Choices: []llm.Choice{{Message: llm.ResponseMessage{Content: &content}}},
		Usage:   &llm.UsageInfo{TotalTokens: 100},
	}, nil
}

func TestReplayVerifyWithdrawsOnlyJudgedFindings(t *testing.T) {
	dataset := rescoreDataset()
	report := BuildReport(dataset, ReportConfig{Model: "m", Effort: "medium"}, rescoreRuns())
	// Both predictions are medium by default; promote them to high so the
	// judge threshold applies. The judge gets one call per prediction, in
	// order: run 1 field order (matched first), then run 2.
	report.Runs[0].Predictions[0].Severity = "high"
	report.Runs[0].Predictions[1].Severity = "high"
	report.Runs[1].Predictions[0].Severity = "low"

	judge := &scriptedJudge{responses: []string{
		`{"verdict":"uphold","reason":"real"}`,
		`{"verdict":"withdraw","reason":"false positive"}`,
	}}
	checkoutDir := t.TempDir()
	for _, name := range []string{"a.go", "zz.go"} {
		if err := os.WriteFile(filepath.Join(checkoutDir, name), []byte(strings.Repeat("body\n", 40)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	checkouts := 0
	replayed, stats, err := ReplayVerify(context.Background(), dataset, report, VerifyReplayConfig{
		MinSeverity:  2,
		BudgetTokens: 10000,
		Checkout: func(_ context.Context, _ Instance) (string, func(), error) {
			checkouts++
			return checkoutDir, func() {}, nil
		},
		NewVerifier: func(repoDir string) *verify.Verifier {
			return verify.NewVerifier(judge, "judge-model", repoDir, 2, 10000)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if checkouts != 2 {
		t.Fatalf("checkouts = %d, want 2 (one per run with predictions)", checkouts)
	}
	if judge.calls != 2 {
		t.Fatalf("judge calls = %d, want 2 (only high findings; low passes through)", judge.calls)
	}
	if stats.FindingsBefore != 3 || stats.FindingsEligible != 2 || stats.Withdrawn != 1 || stats.Upheld != 1 {
		t.Fatalf("stats = %#v", stats)
	}
	if stats.WithdrawnMatched != 0 || stats.WithdrawnUnmatched != 1 {
		t.Fatalf("withdrawn split = %#v (the withdrawn prediction was a false positive)", stats)
	}
	if stats.JudgeTokens != 200 {
		t.Fatalf("judge tokens = %d, want 200", stats.JudgeTokens)
	}
	if len(replayed.Runs[0].Predictions) != 1 || replayed.Runs[0].Predictions[0].Path != "a.go" {
		t.Fatalf("withdrawn prediction must be dropped: %#v", replayed.Runs[0].Predictions)
	}
	if len(replayed.Runs[1].Predictions) != 1 {
		t.Fatalf("below-threshold prediction must survive: %#v", replayed.Runs[1].Predictions)
	}
	if replayed.Metrics.Matched != 2 || replayed.Metrics.Predictions != 2 {
		t.Fatalf("replayed metrics = %#v", replayed.Metrics)
	}
	if replayed.Verify == nil || replayed.Verify.Withdrawn != 1 {
		t.Fatalf("report verify section = %#v", replayed.Verify)
	}
	if replayed.Config.Model != "m" || replayed.Config.Effort != "medium" {
		t.Fatalf("config must be preserved: %#v", replayed.Config)
	}
}

func TestReplayVerifySkipsRunsWithoutPredictions(t *testing.T) {
	dataset := rescoreDataset()
	report := BuildReport(dataset, ReportConfig{}, nil)

	checkouts := 0
	replayed, stats, err := ReplayVerify(context.Background(), dataset, report, VerifyReplayConfig{
		MinSeverity:  2,
		BudgetTokens: 10000,
		Checkout: func(_ context.Context, _ Instance) (string, func(), error) {
			checkouts++
			return "", func() {}, nil
		},
		NewVerifier: func(string) *verify.Verifier { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if checkouts != 0 || stats.Instances != 0 || stats.FindingsBefore != 0 {
		t.Fatalf("empty report must not checkout: %d / %#v", checkouts, stats)
	}
	if replayed.Verify == nil {
		t.Fatal("replay must still record an (empty) verify section")
	}
}

func TestReplayVerifyRejectsWrongDataset(t *testing.T) {
	report := BuildReport(rescoreDataset(), ReportConfig{}, rescoreRuns())
	empty := &Dataset{Name: DatasetName}

	_, _, err := ReplayVerify(context.Background(), empty, report, VerifyReplayConfig{
		Checkout:    func(context.Context, Instance) (string, func(), error) { return "", func() {}, nil },
		NewVerifier: func(string) *verify.Verifier { return nil },
	})
	if err == nil {
		t.Fatal("predictions for unknown instances must be rejected")
	}
}

func TestReplayVerifyRequiresBuilder(t *testing.T) {
	dataset := rescoreDataset()
	report := BuildReport(dataset, ReportConfig{}, rescoreRuns())
	if _, _, err := ReplayVerify(context.Background(), dataset, report, VerifyReplayConfig{}); err == nil {
		t.Fatal("missing checkout/verifier builder must error")
	}
}

func TestVerifyReplayStatsDescribe(t *testing.T) {
	stats := VerifyReplayStats{
		MinSeverity: 2, Instances: 18, FindingsBefore: 111, FindingsEligible: 31,
		Withdrawn: 8, WithdrawnMatched: 2, WithdrawnUnmatched: 6,
		Upheld: 20, Errors: 2, BudgetExhausted: 1, JudgeTokens: 45678,
	}
	got := stats.Describe()
	for _, want := range []string{"31/111 finding(s)", "withdrew 8 (2 TP lost, 6 FP removed)", "upheld 20", "error 2", "budget 1", "45678"} {
		if !strings.Contains(got, want) {
			t.Fatalf("Describe() = %q, missing %q", got, want)
		}
	}
}
