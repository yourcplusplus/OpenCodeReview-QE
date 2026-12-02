// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/eval"
)

func cmdGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	base := []string{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}
	cmd := exec.Command("git", append(base, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestExecuteEvalContextEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script review fixture is POSIX-only")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	cmdGit(t, repo, "init", "--quiet", "--initial-branch=main")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdGit(t, repo, "add", "main.go")
	cmdGit(t, repo, "commit", "--quiet", "-m", "base")
	base := cmdGit(t, repo, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdGit(t, repo, "add", "main.go")
	cmdGit(t, repo, "commit", "--quiet", "-m", "head")
	head := cmdGit(t, repo, "rev-parse", "HEAD")

	repoCache := filepath.Join(root, "cache")
	if err := os.MkdirAll(repoCache, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(repo, filepath.Join(repoCache, "acme__app")); err != nil {
		t.Fatal(err)
	}

	dataset := []eval.Record{{
		ProjectMainLanguage: "Go",
		PRURL:               "https://github.com/acme/app/pull/7",
		PRSourceCommit:      base,
		PRTargetCommit:      head,
		PRChangeLineCount:   1,
		PRCategory:          "Code Defect",
		IsAIComment:         true,
		Note:                "missing body",
		Path:                "main.go",
		Side:                "right",
		FromLine:            3,
		ToLine:              3,
		Category:            "Code Defect",
		Context:             "Diff Level",
		Label:               1,
	}}
	data, err := json.Marshal(dataset)
	if err != nil {
		t.Fatal(err)
	}
	datasetPath := filepath.Join(root, "v2.json")
	if err := os.WriteFile(datasetPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	review := filepath.Join(root, "fake-review")
	script := `#!/bin/sh
printf '%s\n' '{"schema_version":"v1","status":"success","llm":{"provider":"fake","model":"fake-model"},"summary":{"total_tokens":15,"input_tokens":10,"output_tokens":5,"elapsed":"0.01s"},"comments":[{"path":"main.go","content":"missing body","start_line":3,"end_line":3,"category":"bug","severity":"high"}]}'
`
	if err := os.WriteFile(review, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	outputPath := filepath.Join(root, "metrics.json")
	err = executeEvalContext(context.Background(), evalOptions{
		dataset:        datasetPath,
		limit:          1,
		repoCacheDir:   repoCache,
		workDir:        filepath.Join(root, "work"),
		outputPath:     outputPath,
		reviewBin:      review,
		concurrency:    1,
		timeoutMinutes: 15,
	})
	if err != nil {
		t.Fatalf("executeEvalContext: %v", err)
	}

	data, err = os.ReadFile(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	var report eval.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Schema != "ocr.eval/v1" {
		t.Fatalf("schema = %q", report.Schema)
	}
	if report.Dataset.Name != "aacr-bench" || report.Dataset.Subset != 1 {
		t.Fatalf("dataset = %#v", report.Dataset)
	}
	if len(report.Runs) != 1 || report.Runs[0].Status != eval.StatusOK {
		t.Fatalf("runs = %#v", report.Runs)
	}
	if report.Runs[0].Comments != 1 || report.Runs[0].TotalTokens != 15 {
		t.Fatalf("run = %#v", report.Runs[0])
	}
	if report.Config.Model != "fake-model" || report.Config.Memory != "off" || !report.Config.Filter {
		t.Fatalf("config = %#v", report.Config)
	}
	if !report.Metrics.Scored {
		t.Fatal("W2 report must be scored")
	}
	if report.Metrics.Precision != 1 || report.Metrics.Recall != 1 || report.Metrics.F1 != 1 {
		t.Fatalf("scores = %v/%v/%v", report.Metrics.Precision, report.Metrics.Recall, report.Metrics.F1)
	}
	if report.Metrics.TokensPerPR != 15 {
		t.Fatalf("tokens_per_pr = %v", report.Metrics.TokensPerPR)
	}
}

func TestValidateEvalOptions(t *testing.T) {
	tests := []struct {
		name string
		opts evalOptions
		ok   bool
	}{
		{"missing dataset", evalOptions{concurrency: 1}, false},
		{"negative limit", evalOptions{dataset: "x", limit: -1, concurrency: 1}, false},
		{"zero concurrency", evalOptions{dataset: "x", concurrency: 0}, false},
		{"valid", evalOptions{dataset: "x", limit: 20, concurrency: 1}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateEvalOptions(&tt.opts)
			if tt.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.ok && err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestEffortLabel(t *testing.T) {
	if got := effortLabel(""); got != "default" {
		t.Fatalf("effortLabel empty = %q", got)
	}
	if got := effortLabel("high"); got != "high" {
		t.Fatalf("effortLabel high = %q", got)
	}
}

func TestParseVerifySeverity(t *testing.T) {
	tests := map[string]int{"": 2, "high": 2, "HIGH": 2, "critical": 3, "medium": 1}
	for raw, want := range tests {
		got, err := parseVerifySeverity(raw)
		if err != nil {
			t.Fatalf("parseVerifySeverity(%q): %v", raw, err)
		}
		if got != want {
			t.Fatalf("parseVerifySeverity(%q) = %d, want %d", raw, got, want)
		}
	}
	if _, err := parseVerifySeverity("low"); err == nil {
		t.Fatal("low must be rejected: the judge does not review the low band")
	}
}
