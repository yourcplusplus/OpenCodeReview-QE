// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agentreplay

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/eval"
)

type phase0Case struct {
	Name       string `json:"name"`
	InstanceID string `json:"instance_id"`
	Group      string `json:"group"`
}

type phase0CaseResult struct {
	Case                string   `json:"case"`
	InstanceID          string   `json:"instance_id"`
	Group               string   `json:"group"`
	Requests            int      `json:"requests"`
	RequestsMatch       bool     `json:"requests_match"`
	Unconsumed          []string `json:"unconsumed,omitempty"`
	CommentsEqual       bool     `json:"comments_equal"`
	ToolResultsEqual    bool     `json:"tool_results_equal"`
	ReplayStable        bool     `json:"replay_stable"`
	ToolCallsKnown      bool     `json:"tool_calls_known"`
	ToolDefsHash        string   `json:"tool_defs_hash"`
	FirstRunStop        string   `json:"first_run_stop"`
	SecondRunStop       string   `json:"second_run_stop"`
	FirstRunCompleted   bool     `json:"first_run_completed"`
	SecondRunCompleted  bool     `json:"second_run_completed"`
	TokensUsed          int64    `json:"tokens_used"`
	TokenBudget         int64    `json:"token_budget"`
	Rounds              int      `json:"rounds"`
	Differences         []string `json:"differences,omitempty"`
	FirstComments       int      `json:"first_comments"`
	RecordedComments    int      `json:"recorded_comments"`
	FirstToolResults    int      `json:"first_tool_results"`
	RecordedToolResults int      `json:"recorded_tool_results"`
	Error               string   `json:"error,omitempty"`
	Passed              bool     `json:"passed"`
}

type phase0Report struct {
	Schema                         string             `json:"schema"`
	GeneratedAt                    time.Time          `json:"generated_at"`
	Fidelity                       string             `json:"fidelity"`
	HistoricalToolDefsAvailable    bool               `json:"historical_tool_defs_available"`
	HistoricalModelParamsAvailable bool               `json:"historical_model_params_available"`
	Cases                          []phase0CaseResult `json:"cases"`
	Passed                         int                `json:"passed"`
	Total                          int                `json:"total"`
}

func TestW6Phase0Replay(t *testing.T) {
	if os.Getenv("OCR_W6_REPLAY") != "1" {
		t.Skip("set OCR_W6_REPLAY=1 to run the real-session Phase 0 replay")
	}
	tracePath := os.Getenv("OCR_W6_TRACE")
	if tracePath == "" {
		tracePath = filepath.Join("..", "..", "eval-results", "w4-runtime-trace.json")
	}
	data, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	var trace eval.TraceReport
	if err := json.Unmarshal(data, &trace); err != nil {
		t.Fatal(err)
	}
	var baselineReport eval.Report
	if reportData, reportErr := os.ReadFile(filepath.Join("..", "..", "eval-results", "abl-temp0-off.json")); reportErr == nil {
		if err := json.Unmarshal(reportData, &baselineReport); err != nil {
			t.Fatal(err)
		}
	}
	runs := map[string]eval.TraceRun{}
	for _, run := range trace.Runs {
		runs[run.InstanceID] = run
	}

	cases := []phase0Case{
		{
			Name:       "uv-readonly-multifile",
			InstanceID: "astral-sh__uv-pr11088@ed57db2",
			Group:      "crates/uv-cache-key/Cargo.toml,crates/uv-cache-key/src/canonical_url.rs,crates/uv-distribution-types/src/any.rs",
		},
		{
			Name:       "checkmate-failed-tool",
			InstanceID: "bluewave-labs__Checkmate-pr2883@32b54dd",
			Group:      "client/src/Hooks/logHooks.js",
		},
		{
			Name:       "cline-code-comment",
			InstanceID: "cline__cline-pr5524@ca7f02b",
			Group:      "src/core/controller/models/updateApiConfigurationProto.ts,src/core/controller/state/updateSettings.ts,src/shared/proto-conversions/models/api-configuration-conversion.ts,src/shared/proto-conversions/state/settings-conversion.ts",
		},
	}

	repoCache := os.Getenv("OCR_EVAL_REPO_CACHE")
	if repoCache == "" {
		if cacheDir, cacheErr := os.UserCacheDir(); cacheErr == nil {
			repoCache = filepath.Join(cacheDir, "opencodereview", "eval", "repos")
		}
	}
	// Keep replay session JSONL out of the user's real home, but only after
	// resolving the repository cache above (UserCacheDir follows HOME).
	t.Setenv("HOME", t.TempDir())
	preparer, err := eval.NewPreparer(eval.PreparerConfig{RepoCacheDir: repoCache, WorkDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer preparer.Close()

	report := phase0Report{
		Schema:                         "ocr.w6-agent-replay-phase0/v1",
		GeneratedAt:                    time.Now().UTC(),
		Fidelity:                       "messages_strict",
		HistoricalToolDefsAvailable:    false,
		HistoricalModelParamsAvailable: false,
		Total:                          len(cases),
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			run, ok := runs[tc.InstanceID]
			if !ok {
				t.Fatalf("instance %s not in trace", tc.InstanceID)
			}
			recorded, err := LoadRecordedSession(run.SessionPath)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			prepared, err := preparer.Prepare(ctx, eval.Instance{
				ID:         run.InstanceID,
				Repo:       run.Repo,
				BaseCommit: run.BaseCommit,
				HeadCommit: run.HeadCommit,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer prepared.Close()

			tokenBudget := int64(baselineReport.Config.MaxTokensBudget)
			if graceBudget, ok := recorded.GraceTokenBudget(tc.Group); ok && graceBudget > 1 {
				// Replay fixture: reproduce the aggregate budget boundary of the
				// original run so the recorded grace round is entered at the same
				// request. This is not a production budget recommendation.
				tokenBudget = graceBudget - 1
				t.Logf("grace budget fixture: %d", tokenBudget)
			} else {
				t.Logf("no grace round; baseline budget %d", tokenBudget)
			}
			opts := Options{
				Session:         recorded,
				Group:           tc.Group,
				RepoDir:         prepared.Dir,
				BaseCommit:      run.BaseCommit,
				HeadCommit:      run.HeadCommit,
				Model:           run.Model,
				Provider:        "deepseek",
				MaxGitProcs:     16,
				MaxTokensBudget: tokenBudget,
			}
			first, err := ReplayGroup(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}
			second, err := ReplayGroup(ctx, opts)
			if err != nil {
				t.Fatal(err)
			}

			recordedComments := commentSnapshots(recorded.GroupComments(tc.Group))
			recordedTools := recordedToolSnapshots(recorded.ToolResults[tc.Group])
			differences := CompareResults(first, second)
			if firstJSON, secondJSON := mustJSON(first.Comments), mustJSON(recordedComments); firstJSON != secondJSON {
				differences = append(differences, "comments differ from recorded trace")
			}
			if firstJSON, secondJSON := mustJSON(first.ToolResults), mustJSON(recordedTools); firstJSON != secondJSON {
				differences = append(differences, "tool results differ from recorded trace")
			}
			if len(first.Divergences) > 0 {
				differences = append(differences, first.Divergences...)
			}
			if len(first.Unconsumed) > 0 {
				differences = append(differences, "unconsumed recorded responses: "+fmt.Sprint(keyStrings(first.Unconsumed)))
			}
			caseResult := phase0CaseResult{
				Case:                tc.Name,
				InstanceID:          tc.InstanceID,
				Group:               tc.Group,
				Requests:            first.Requests,
				RequestsMatch:       len(first.Divergences) == 0,
				Unconsumed:          keyStrings(first.Unconsumed),
				CommentsEqual:       mustJSON(first.Comments) == mustJSON(recordedComments),
				ToolResultsEqual:    mustJSON(first.ToolResults) == mustJSON(recordedTools),
				ReplayStable:        len(CompareResults(first, second)) == 0,
				ToolCallsKnown:      first.ToolCallsKnown,
				ToolDefsHash:        first.ToolDefsHash,
				FirstRunStop:        first.StopReason,
				SecondRunStop:       second.StopReason,
				FirstRunCompleted:   first.Completed,
				SecondRunCompleted:  second.Completed,
				TokensUsed:          first.TokensUsed,
				TokenBudget:         first.TokenBudget,
				Rounds:              first.Rounds,
				Differences:         differences,
				FirstComments:       len(first.Comments),
				RecordedComments:    len(recordedComments),
				FirstToolResults:    len(first.ToolResults),
				RecordedToolResults: len(recordedTools),
				Error:               first.Error,
			}
			caseResult.Passed = caseResult.RequestsMatch && caseResult.CommentsEqual &&
				caseResult.ToolResultsEqual && caseResult.ReplayStable &&
				caseResult.ToolCallsKnown && caseResult.Error == ""
			if !caseResult.Passed {
				t.Errorf("phase 0 case failed: %+v", caseResult)
			}
			report.Cases = append(report.Cases, caseResult)
		})
	}
	for _, result := range report.Cases {
		if result.Passed {
			report.Passed++
		}
	}
	payload, _ := json.MarshalIndent(report, "", "  ")
	output := os.Getenv("OCR_W6_OUT")
	if output == "" {
		output = filepath.Join("..", "..", "eval-results", "w6-agent-replay.json")
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if report.Passed != report.Total {
		t.Fatalf("phase 0 passed %d/%d; report at %s", report.Passed, report.Total, output)
	}
}

func recordedToolSnapshots(results []RecordedToolResult) []ToolResultSnapshot {
	out := make([]ToolResultSnapshot, 0, len(results))
	for _, result := range results {
		out = append(out, ToolResultSnapshot{
			ToolName:  result.ToolName,
			Arguments: result.Arguments,
			Result:    result.Result,
			OK:        result.OK,
		})
	}
	return out
}
