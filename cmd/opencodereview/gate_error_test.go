// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/alibaba/open-code-review/internal/gate"
	"github.com/alibaba/open-code-review/internal/model"
)

func TestExitCodeForError(t *testing.T) {
	gateErr := gate.Check("high", []model.LlmComment{{Path: "a.go", StartLine: 1, Severity: "high"}})
	if gateErr == nil {
		t.Fatal("expected gate error")
	}
	tests := []struct {
		name string
		err  error
		want int
	}{
		{"nil", nil, 0},
		{"regular", errors.New("boom"), 1},
		{"gate", gateErr, 3},
		{"wrapped gate", fmt.Errorf("review: %w", gateErr), 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := exitCodeForError(tt.err); got != tt.want {
				t.Fatalf("exitCodeForError = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestReviewExitErrorPrefersOutputFailure(t *testing.T) {
	emitErr := errors.New("emit failed")
	comments := []model.LlmComment{{Path: "a.go", StartLine: 1, Severity: "critical"}}
	if got := reviewExitError(emitErr, "low", comments); !errors.Is(got, emitErr) {
		t.Fatalf("reviewExitError = %v, want emit error", got)
	}
	if code := exitCodeForError(reviewExitError(emitErr, "low", comments)); code != 1 {
		t.Fatalf("output failure exit code = %d, want 1", code)
	}
}

func TestReviewGateExitCodesEndToEnd(t *testing.T) {
	repo := retryTestRepo(t)

	t.Run("high triggers exit 3", func(t *testing.T) {
		srv := newFakeLLM()
		srv.commentOnFirst = true
		startFakeLLM(t, srv)
		out, errOut, err := runReviewCapturingBoth(t, repo, "json", "--no-filter", "--concurrency", "1", "--fail-on", "high")
		if err == nil {
			t.Fatalf("expected gate error\nstderr: %s\n%s", errOut, out)
		}
		var gateErr *gate.Error
		if !errors.As(err, &gateErr) {
			t.Fatalf("error = %v, want gate.Error", err)
		}
		if gateErr.Count == 0 || exitCodeForError(err) != 3 {
			t.Fatalf("gate count=%d exit=%d", gateErr.Count, exitCodeForError(err))
		}
		var got jsonOutput
		if jsonErr := json.Unmarshal([]byte(out), &got); jsonErr != nil {
			t.Fatalf("review output must still be published: %v\n%s", jsonErr, out)
		}
		if len(got.Comments) == 0 {
			t.Fatal("gate fixture did not produce review comments")
		}
	})

	t.Run("critical does not trigger on high", func(t *testing.T) {
		srv := newFakeLLM()
		srv.commentOnFirst = true
		startFakeLLM(t, srv)
		_, errOut, err := runReviewCapturingBoth(t, repo, "json", "--no-filter", "--concurrency", "1", "--fail-on", "critical")
		if err != nil {
			t.Fatalf("high finding must not trigger critical gate: %v\n%s", err, errOut)
		}
	})

	t.Run("preview does not trigger", func(t *testing.T) {
		_, errOut, err := runReviewCapturingBoth(t, repo, "json", "--preview", "--fail-on", "low")
		if err != nil {
			t.Fatalf("preview must not run the gate: %v\n%s", err, errOut)
		}
	})

	t.Run("run failure stays exit 1", func(t *testing.T) {
		srv := newFakeLLM()
		srv.failAll()
		startFakeLLM(t, srv)
		_, _, err := runReviewCapturingBoth(t, repo, "json", "--no-filter", "--concurrency", "1", "--fail-on", "low")
		if err == nil {
			t.Fatal("expected review failure")
		}
		if code := exitCodeForError(err); code != 1 {
			t.Fatalf("run failure exit = %d, want 1", code)
		}
	})
}

func TestReviewExitErrorAppliesGate(t *testing.T) {
	comments := []model.LlmComment{
		{Path: "a.go", StartLine: 1, Severity: "medium"},
		{Path: "b.go", StartLine: 2, Severity: "critical"},
	}
	if err := reviewExitError(nil, "high", comments); err == nil {
		t.Fatal("expected gate error for critical finding")
	} else if code := exitCodeForError(err); code != 3 {
		t.Fatalf("gate exit code = %d, want 3", code)
	}
	if err := reviewExitError(nil, "critical", []model.LlmComment{{Path: "a.go", Severity: "medium"}}); err != nil {
		t.Fatalf("medium must not trigger critical gate: %v", err)
	}
	if err := reviewExitError(nil, "critical", []model.LlmComment{{Path: "a.go", Severity: "critical"}}); err == nil {
		t.Fatal("critical must trigger critical gate")
	}
	if err := reviewExitError(nil, "", comments); err != nil {
		t.Fatalf("empty threshold must disable gate: %v", err)
	}
}
