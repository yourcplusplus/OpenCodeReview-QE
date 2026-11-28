// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"fmt"
	"io"
	"slices"

	"github.com/alibaba/open-code-review/internal/model"
)

// PostProcessor transforms the comments produced by a review run before they
// are emitted. Implementations must preserve input order, must not mutate the
// elements they receive, and should be idempotent.
//
// The chain is intentionally owned by the command layer: memory filtering and
// other output-level policies must not leak into the agent or loop packages.
type PostProcessor interface {
	Name() string
	Apply(repoDir string, in []model.LlmComment) (out []model.LlmComment, stats Stats)
}

// Stats describes what a PostProcessor changed. Suppressed is the number of
// comments removed; Reasons breaks that count down by processor-defined reason.
type Stats struct {
	Suppressed int
	Reasons    map[string]int
}

// defaultPostProcessors returns the chain used by both review and scan. It is
// deliberately empty in W1; W3 registers memory.Filter here.
func defaultPostProcessors() []PostProcessor {
	return nil
}

// applyPostProcessors runs the chain in registration order. An empty chain, a
// nil processor, and an empty input are all no-ops.
//
// Each processor receives a copy of the current slice so a processor that
// reorders or truncates its argument cannot corrupt the caller's input. The
// comment values themselves are immutable strings and ints, so a shallow copy
// is sufficient for the no-mutation contract.
func applyPostProcessors(repoDir string, cs []model.LlmComment, ps []PostProcessor) ([]model.LlmComment, Stats) {
	out := cs
	var total Stats
	for _, processor := range ps {
		if processor == nil {
			continue
		}
		next, stats := processor.Apply(repoDir, slices.Clone(out))
		out = next
		total.Suppressed += stats.Suppressed
		for reason, count := range stats.Reasons {
			if total.Reasons == nil {
				total.Reasons = make(map[string]int)
			}
			total.Reasons[reason] += count
		}
	}
	return out, total
}

// writePostProcessStats reports non-zero suppression stats to w. An empty chain
// (the default) therefore produces no output and leaves the CLI byte-identical.
func writePostProcessStats(w io.Writer, stats Stats) {
	if stats.Suppressed == 0 && len(stats.Reasons) == 0 {
		return
	}
	fmt.Fprintf(w, "[ocr] postprocess: suppressed %d comment(s)\n", stats.Suppressed)
	for _, reason := range sortedStatReasons(stats.Reasons) {
		fmt.Fprintf(w, "[ocr] postprocess:   %s: %d\n", reason, stats.Reasons[reason])
	}
}

func sortedStatReasons(reasons map[string]int) []string {
	out := make([]string, 0, len(reasons))
	for reason := range reasons {
		out = append(out, reason)
	}
	slices.Sort(out)
	return out
}
