// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package verify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/postprocess"
)

// fakeClient is a scriptable LLM client for verifier tests.
type fakeClient struct {
	responses []string // one JSON verdict per call, consumed in order
	err       error    // when set, calls fail
	calls     int
	prompts   []string
}

func (f *fakeClient) CompletionsWithCtx(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	f.calls++
	if last := req.Messages[len(req.Messages)-1]; last.Content != nil {
		f.prompts = append(f.prompts, fmt.Sprintf("%v", last.Content))
	}
	if f.err != nil {
		return nil, f.err
	}
	resp := f.responses[0]
	f.responses = f.responses[1:]
	content := resp
	return &llm.ChatResponse{
		Choices: []llm.Choice{{
			Message: llm.ResponseMessage{Content: &content},
		}},
		Usage: &llm.UsageInfo{TotalTokens: 100},
	}, nil
}

func finding(path, content, severity string, line int) model.LlmComment {
	return model.LlmComment{
		Path:      path,
		Content:   content,
		StartLine: line,
		EndLine:   line,
		Category:  "bug",
		Severity:  severity,
	}
}

func verifierWith(t *testing.T, client llm.LLMClient, budget int) *Verifier {
	t.Helper()
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte(strings.Repeat("line\n", 200)), 0o600); err != nil {
		t.Fatal(err)
	}
	v := NewVerifier(client, "fake-model", repo, severityRank["high"], budget)
	return v
}

func TestVerifyWithdrawsJudgeRejectedFinding(t *testing.T) {
	client := &fakeClient{responses: []string{`{"verdict":"withdraw","reason":"variable is initialized above"}`}}
	v := verifierWith(t, client, 10000)
	in := []model.LlmComment{finding("a.go", "possible nil deref", "high", 50)}

	out, stats := v.Apply("/repo", in)

	if len(out) != 0 {
		t.Fatalf("withdrawn finding must be dropped, got %#v", out)
	}
	if stats.Suppressed != 1 || stats.Reasons[ReasonWithdrawn] != 1 {
		t.Fatalf("stats = %#v", stats)
	}
	if client.calls != 1 {
		t.Fatalf("judge calls = %d, want 1", client.calls)
	}
	if v.TokensUsed != 100 {
		t.Fatalf("TokensUsed = %d, want the judge response total (100)", v.TokensUsed)
	}
}

func TestVerifyKeepsJudgeUpheldFinding(t *testing.T) {
	client := &fakeClient{responses: []string{"```json\n{\"verdict\":\"uphold\",\"reason\":\"real defect\"}\n```"}}
	v := verifierWith(t, client, 10000)
	in := []model.LlmComment{finding("a.go", "real defect", "high", 50)}

	out, stats := v.Apply("/repo", in)

	if len(out) != 1 || out[0].Content != "real defect" {
		t.Fatalf("upheld finding must survive: %#v", out)
	}
	if stats.Reasons[ReasonUpheld] != 1 || stats.Suppressed != 0 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestVerifySkipsLowSeverityWithoutCallingLLM(t *testing.T) {
	client := &fakeClient{}
	v := verifierWith(t, client, 10000)
	in := []model.LlmComment{finding("a.go", "nitpick", "low", 1), finding("a.go", "note", "medium", 2)}

	out, stats := v.Apply("/repo", in)

	if len(out) != 2 {
		t.Fatalf("low/medium findings must pass through: %#v", out)
	}
	if client.calls != 0 {
		t.Fatalf("judge must not be called for below-threshold findings, got %d calls", client.calls)
	}
	if len(stats.Reasons) != 0 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestVerifyBudgetStopsVerification(t *testing.T) {
	client := &fakeClient{responses: []string{
		`{"verdict":"withdraw"}`,
		`{"verdict":"withdraw"}`,
	}}
	v := verifierWith(t, client, 1) // budget: 1 token, each call costs 100
	in := []model.LlmComment{
		finding("a.go", "first high", "high", 10),
		finding("a.go", "second high", "high", 60),
	}

	out, stats := v.Apply("/repo", in)

	if len(out) != 1 || out[0].Content != "second high" {
		t.Fatalf("budget-exhausted findings must be kept: %#v", out)
	}
	if stats.Reasons[ReasonBudget] != 1 || stats.Reasons[ReasonWithdrawn] != 1 {
		t.Fatalf("stats = %#v", stats)
	}
	if client.calls != 1 {
		t.Fatalf("calls = %d, want 1 (budget stops the rest)", client.calls)
	}
}

func TestVerifyLLMErrorKeepsFinding(t *testing.T) {
	client := &fakeClient{err: errors.New("provider down")}
	v := verifierWith(t, client, 10000)
	in := []model.LlmComment{finding("a.go", "high finding", "high", 30)}

	out, stats := v.Apply("/repo", in)

	if len(out) != 1 {
		t.Fatalf("judge failure must keep the finding: %#v", out)
	}
	if stats.Reasons[ReasonError] != 1 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestVerifyUnreadableFileKeepsFinding(t *testing.T) {
	client := &fakeClient{responses: []string{`{"verdict":"withdraw"}`}}
	v := verifierWith(t, client, 10000)
	in := []model.LlmComment{finding("missing/escape.go", "finding", "high", 5)}

	out, stats := v.Apply("/repo", in)

	if len(out) != 1 {
		t.Fatalf("unreadable file must keep the finding: %#v", out)
	}
	if stats.Reasons[ReasonError] != 1 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestFileContextProviderBuildsWindow(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte(strings.Repeat("body\n", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	p := NewFileContextProvider(repo)
	text, err := p.Build(context.Background(), finding("a.go", "x", "high", 50), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, " 50| body") {
		t.Fatalf("context must contain the finding line: %q", text[:200])
	}
	if !strings.Contains(text, " 10| body") || !strings.Contains(text, " 90| body") {
		t.Fatal("context must include the ±40 line window")
	}
}

func TestFileContextProviderRejectsTraversal(t *testing.T) {
	p := NewFileContextProvider(t.TempDir())
	if _, err := p.Build(context.Background(), finding("../outside.go", "x", "high", 1), 1000); err == nil {
		t.Fatal("path traversal must be rejected")
	}
}

func TestParseVerdictToleratesFencesAndProse(t *testing.T) {
	for _, content := range []string{
		`{"verdict":"uphold","reason":"ok"}`,
		"```json\n{\"verdict\":\"withdraw\",\"reason\":\"fp\"}\n```",
		"The judge says: {\"verdict\":\"uphold\",\"reason\":\"real\"} done",
	} {
		verdict, err := parseVerdict(content)
		if err != nil {
			t.Fatalf("parseVerdict(%q): %v", content, err)
		}
		if verdict.Verdict == "" || verdict.Reason == "" {
			t.Fatalf("verdict = %#v", verdict)
		}
	}
	if _, err := parseVerdict(`{"verdict":"maybe"}`); err == nil {
		t.Fatal("unknown verdict must error")
	}
}

func TestVerifyEmptyInput(t *testing.T) {
	client := &fakeClient{}
	v := verifierWith(t, client, 10000)
	out, stats := v.Apply("/repo", nil)
	if out != nil || stats.Suppressed != 0 {
		t.Fatalf("empty input must stay empty: %#v / %#v", out, stats)
	}
	if client.calls != 0 {
		t.Fatalf("no calls expected: %d", client.calls)
	}
}

func TestVerifyImplementsPostProcessor(t *testing.T) {
	var _ postprocess.PostProcessor = (*Verifier)(nil)
	if got := (*Verifier)(nil).Name(); got != "verify" {
		t.Fatalf("Name = %q", got)
	}
}
