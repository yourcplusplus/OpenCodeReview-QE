// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"fmt"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/memory"
)

// Rescore recomputes every matching-derived metric of a report whose runs
// embed predictions, against a frozen dataset. It is the zero-cost path for
// iterating on the matching policy: reports are self-contained, so a changed
// matcher re-scores old runs instead of re-spending LLM tokens.
//
// The report must be an ocr.eval/v1 document produced by this package, and
// every run that embeds predictions must name an instance that exists in the
// dataset — a report scored against a different dataset would silently
// produce wrong recall otherwise.
func Rescore(dataset *Dataset, report Report, negativesPath string) (Report, error) {
	if report.Schema != "ocr.eval/v1" {
		return Report{}, fmt.Errorf("report schema %q, want %q", report.Schema, "ocr.eval/v1")
	}
	known := make(map[string]struct{}, len(dataset.Instances))
	for _, inst := range dataset.Instances {
		known[inst.ID] = struct{}{}
	}
	unknown := 0
	for _, run := range report.Runs {
		if len(run.Predictions) == 0 {
			continue
		}
		if _, ok := known[run.InstanceID]; !ok {
			unknown++
		}
	}
	if unknown > 0 {
		return Report{}, fmt.Errorf("%d run(s) embed predictions for instance ids absent from the dataset; wrong dataset?", unknown)
	}
	rescored := BuildReport(dataset, report.Config, report.Runs)
	if strings.TrimSpace(negativesPath) != "" {
		set, count, err := LoadNegatives(negativesPath)
		if err != nil {
			return Report{}, fmt.Errorf("load negatives: %w", err)
		}
		echo := set.ScoreNegatives(report.Runs, LineTolerance)
		echo.Negatives = count
		rescored.NegativeEcho = echo
	}
	return rescored, nil
}

// MemorySeed builds a suppression store from a scored report: every
// prediction that did not match a reference is treated as confirmed feedback
// (the simulation of a developer rejecting the comment) and becomes a global
// key-issue entry. Matched predictions are never seeded, so the ablation
// measures exactly one variable: suppressing known false positives.
func MemorySeed(dataset *Dataset, report Report, now time.Time) (*memory.Store, int, error) {
	instances := make(map[string]Instance, len(dataset.Instances))
	for _, inst := range dataset.Instances {
		instances[inst.ID] = inst
	}
	store := memory.NewStore("")
	seeded := make(map[string]struct{})
	count := 0
	for _, run := range report.Runs {
		inst, ok := instances[run.InstanceID]
		if !ok {
			continue
		}
		result := Match(run.Predictions, inst.Comments)
		for _, pi := range result.UnmatchedPredictions {
			prediction := run.Predictions[pi]
			if prediction.Content == "" {
				continue
			}
			key := memory.KeyIssueFingerprintFromComment(prediction)
			if _, dup := seeded[key]; dup {
				continue
			}
			seeded[key] = struct{}{}
			reason := "rescore: unmatched prediction (simulated developer rejection)"
			expires := now.Add(memory.DefaultTTL).UTC()
			if err := store.Add(memory.Entry{
				Key:       key,
				Kind:      memory.EntryKindContent,
				Category:  prediction.Category,
				Reason:    reason,
				Scope:     "", // global: eval checkouts are scratch trees
				CreatedAt: now.UTC(),
				ExpiresAt: expires,
			}); err != nil {
				return nil, 0, fmt.Errorf("seed content entry: %w", err)
			}
			// Location channel: the same issue re-appears reworded on the same
			// file and line (measured recurrence ~60% across runs), so exact
			// content keys alone would suppress almost nothing on a rerun.
			if err := store.Add(memory.Entry{
				Key:       "loc:" + key[:16],
				Kind:      memory.EntryKindLocation,
				Category:  prediction.Category,
				Path:      prediction.Path,
				StartLine: prediction.StartLine,
				EndLine:   prediction.EndLine,
				Reason:    reason,
				Scope:     "",
				CreatedAt: now.UTC(),
				ExpiresAt: expires,
			}); err != nil {
				return nil, 0, fmt.Errorf("seed location entry: %w", err)
			}
			count++
		}
	}
	return store, count, nil
}
