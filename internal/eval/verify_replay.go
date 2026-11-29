// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"context"
	"fmt"
	"strings"

	"github.com/alibaba/open-code-review/internal/verify"
)

// VerifyReplayStats is the `verify` section of a replayed report: what the
// second-stage judge did to the archived predictions, and what it cost.
type VerifyReplayStats struct {
	MinSeverity      int `json:"min_severity"`
	BudgetTokens     int `json:"budget_tokens"`
	Instances        int `json:"instances"`
	FindingsBefore   int `json:"findings_before"`
	FindingsEligible int `json:"findings_eligible"`
	Withdrawn        int `json:"withdrawn"`
	// WithdrawnMatched counts withdrawn findings that had matched a reference
	// (true positives lost); WithdrawnUnmatched counts false positives removed.
	WithdrawnMatched   int   `json:"withdrawn_matched"`
	WithdrawnUnmatched int   `json:"withdrawn_unmatched"`
	Upheld             int   `json:"upheld"`
	Errors             int   `json:"errors"`
	BudgetExhausted    int   `json:"budget_exhausted"`
	JudgeTokens        int64 `json:"judge_tokens"`
}

// VerifyReplayConfig controls an offline verification replay.
type VerifyReplayConfig struct {
	MinSeverity  int
	BudgetTokens int
	// Checkout materializes the instance and returns the checkout directory
	// plus a cleanup function. Required.
	Checkout func(ctx context.Context, inst Instance) (dir string, cleanup func(), err error)
	// NewVerifier builds a verifier bound to one checkout. Required.
	NewVerifier func(repoDir string) *verify.Verifier
}

// ReplayVerify re-applies the second-stage judge to the predictions embedded
// in a report, without re-running any review. It isolates the verify
// post-processor as a single variable: the review generations stay frozen, so
// precision/recall changes come from withdrawal decisions alone rather than
// from generation variance.
//
// Runs without embedded predictions are left untouched. The returned report is
// re-scored over the filtered predictions and carries the replay stats in its
// verify section; a stale negative_echo section is dropped because it would
// describe predictions that no longer exist.
func ReplayVerify(ctx context.Context, dataset *Dataset, report Report, cfg VerifyReplayConfig) (Report, VerifyReplayStats, error) {
	stats := VerifyReplayStats{
		MinSeverity:  cfg.MinSeverity,
		BudgetTokens: cfg.BudgetTokens,
	}
	if report.Schema != "ocr.eval/v1" {
		return Report{}, stats, fmt.Errorf("report schema %q, want %q", report.Schema, "ocr.eval/v1")
	}
	if cfg.Checkout == nil || cfg.NewVerifier == nil {
		return Report{}, stats, fmt.Errorf("verify replay requires a checkout and a verifier builder")
	}
	instances := make(map[string]Instance, len(dataset.Instances))
	for _, inst := range dataset.Instances {
		instances[inst.ID] = inst
	}
	for _, run := range report.Runs {
		if len(run.Predictions) == 0 {
			continue
		}
		if _, ok := instances[run.InstanceID]; !ok {
			return Report{}, stats, fmt.Errorf("run %s embeds predictions for an instance absent from the dataset; wrong dataset?", run.InstanceID)
		}
	}

	runs := report.Runs
	for i := range runs {
		run := &runs[i]
		if len(run.Predictions) == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return Report{}, stats, err
		}
		inst := instances[run.InstanceID]
		dir, cleanup, err := cfg.Checkout(ctx, inst)
		if err != nil {
			return Report{}, stats, fmt.Errorf("checkout %s: %w", inst.ID, err)
		}
		eligible := 0
		for _, prediction := range run.Predictions {
			if verify.SeverityRank(prediction.Severity) >= cfg.MinSeverity {
				eligible++
			}
		}
		stats.FindingsBefore += len(run.Predictions)
		stats.FindingsEligible += eligible

		before := Match(run.Predictions, inst.Comments)
		verifier := cfg.NewVerifier(dir)
		out, procStats := verifier.Apply(dir, run.Predictions)
		if cleanup != nil {
			cleanup()
		}
		stats.Instances++
		withdrawn := procStats.Reasons[verify.ReasonWithdrawn]
		stats.Withdrawn += withdrawn
		stats.Upheld += procStats.Reasons[verify.ReasonUpheld]
		stats.Errors += procStats.Reasons[verify.ReasonError]
		stats.BudgetExhausted += procStats.Reasons[verify.ReasonBudget]
		stats.JudgeTokens += verifier.TokensUsed
		if withdrawn > 0 {
			after := Match(out, inst.Comments)
			lost := len(before.Matches) - len(after.Matches)
			if lost < 0 {
				lost = 0
			}
			if lost > withdrawn {
				lost = withdrawn
			}
			stats.WithdrawnMatched += lost
			stats.WithdrawnUnmatched += withdrawn - lost
		}
		run.Predictions = out
	}

	replayed := BuildReport(dataset, report.Config, runs)
	replayed.Verify = &stats
	return replayed, stats, nil
}

// Describe renders a one-line summary for CLI stderr.
func (s VerifyReplayStats) Describe() string {
	return strings.TrimSpace(fmt.Sprintf(
		"verify: %d/%d finding(s) >= severity-%d across %d instance(s) — withdrew %d (%d TP lost, %d FP removed), upheld %d, error %d, budget %d, judge tokens %d",
		s.FindingsEligible, s.FindingsBefore, s.MinSeverity, s.Instances,
		s.Withdrawn, s.WithdrawnMatched, s.WithdrawnUnmatched,
		s.Upheld, s.Errors, s.BudgetExhausted, s.JudgeTokens))
}
