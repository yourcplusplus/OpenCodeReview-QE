// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestReviewVerifyEndToEnd proves the --verify wiring against the real
// review pipeline: the fixture judge withdraws the high-severity finding, it
// is dropped before output, and the gate (judging the post-verify set) passes.
func TestReviewVerifyEndToEnd(t *testing.T) {
	repo := retryTestRepo(t)

	t.Run("verify on withdraws judge-rejected finding", func(t *testing.T) {
		srv := newFakeLLM()
		srv.commentOnFirst = true
		srv.judgeSees = "withdraw"
		startFakeLLM(t, srv)
		out, errOut, err := runReviewCapturingBoth(t, repo, "json", "--no-filter", "--concurrency", "1", "--verify", "on")
		if err != nil {
			t.Fatalf("withdrawn finding must not fail the review: %v\nstderr: %s", err, errOut)
		}
		var got jsonOutput
		if jsonErr := json.Unmarshal([]byte(out), &got); jsonErr != nil {
			t.Fatalf("unmarshal stdout: %v\n%s", jsonErr, out)
		}
		if len(got.Comments) != 0 {
			t.Fatalf("judge-withdrawn finding must be dropped before output:\n%s", out)
		}
		if !strings.Contains(errOut, "verify") {
			t.Fatalf("postprocess stats must report the verify outcome:\n%s", errOut)
		}
	})

	t.Run("verify on keeps judge-upheld finding", func(t *testing.T) {
		srv := newFakeLLM()
		srv.commentOnFirst = true
		srv.judgeSees = "uphold"
		startFakeLLM(t, srv)
		out, _, err := runReviewCapturingBoth(t, repo, "json", "--no-filter", "--concurrency", "1", "--verify", "on")
		if err != nil {
			t.Fatalf("upheld finding must survive: %v", err)
		}
		var got jsonOutput
		if jsonErr := json.Unmarshal([]byte(out), &got); jsonErr != nil {
			t.Fatalf("unmarshal stdout: %v\n%s", jsonErr, out)
		}
		if len(got.Comments) != 4 { // fixture: one finding per file (a-d.go)
			t.Fatalf("judge-upheld findings must survive: %d comments", len(got.Comments))
		}
	})

	t.Run("verify off keeps the finding untouched", func(t *testing.T) {
		srv := newFakeLLM()
		srv.commentOnFirst = true
		startFakeLLM(t, srv)
		out, _, err := runReviewCapturingBoth(t, repo, "json", "--no-filter", "--concurrency", "1")
		if err != nil {
			t.Fatalf("verify off must not alter the review: %v", err)
		}
		var got jsonOutput
		if jsonErr := json.Unmarshal([]byte(out), &got); jsonErr != nil {
			t.Fatalf("unmarshal stdout: %v\n%s", jsonErr, out)
		}
		if len(got.Comments) != 4 {
			t.Fatalf("verify off must keep the findings: %d comments", len(got.Comments))
		}
	})
}
