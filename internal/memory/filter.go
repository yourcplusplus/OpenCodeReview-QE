// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package memory

import (
	"fmt"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/postprocess"
)

// Filter is the memory-backed PostProcessor. It runs after the agent
// pipeline and before output/gate, so suppressed findings never reach the
// emitted report or the CI decision.
//
// Two stages, in order:
//
//  1. run-level dedup: comments sharing a location fingerprint with an
//     earlier comment in the same run are dropped as duplicates;
//  2. cross-PR suppression: comments whose key-issue fingerprint is in the
//     store (live, scope-matched) are dropped and their hit counter is
//     incremented.
//
// The filter never mutates the input slice and preserves the order of the
// comments it keeps, satisfying the PostProcessor contract.
type Filter struct {
	store *Store
	scope string
	now   func() time.Time
}

// NewFilter builds a Filter over store. scope identifies the repository the
// review runs on; entries recorded for other scopes (and global entries)
// decide what applies. now is injectable for tests.
func NewFilter(store *Store, scope string) *Filter {
	return &Filter{store: store, scope: scope, now: time.Now}
}

// Name implements PostProcessor.
func (f *Filter) Name() string { return "memory" }

// reason names used in Stats.Reasons.
const (
	ReasonDuplicate            = "duplicate"
	ReasonSuppressed           = "suppressed"          // content-fingerprint hit
	ReasonSuppressedByLocation = "suppressed_location" // path+line+category hit
	ReasonSaveError            = "save_error"
)

// lineTolerance matches the eval matcher's drift window: a re-generated
// finding may shift a couple of lines while staying the same issue.
const lineTolerance = 3

// Apply implements PostProcessor.
func (f *Filter) Apply(repoDir string, in []model.LlmComment) ([]model.LlmComment, postprocess.Stats) {
	stats := postprocess.Stats{Reasons: map[string]int{}}
	if len(in) == 0 {
		return in, stats
	}
	now := f.now()
	out := make([]model.LlmComment, 0, len(in))
	seenLocation := make(map[string]struct{}, len(in))
	changed := false

	for _, comment := range in {
		// A comment without content cannot be fingerprinted reliably; keep it
		// rather than risking an unstable key suppressing arbitrary findings.
		if strings.TrimSpace(comment.Content) == "" {
			out = append(out, comment)
			continue
		}

		location := LocationFingerprint(comment)
		if _, duplicate := seenLocation[location]; duplicate {
			stats.Suppressed++
			stats.Reasons[ReasonDuplicate]++
			changed = true
			continue
		}
		seenLocation[location] = struct{}{}

		key := KeyIssueFingerprintFromComment(comment)
		if _, hit := f.store.Lookup(key, f.scope, now); hit {
			f.store.RecordHit(key)
			stats.Suppressed++
			stats.Reasons[ReasonSuppressed]++
			changed = true
			continue
		}
		if _, hit := f.store.LookupLocation(comment.Path, comment.Category, comment.StartLine, f.scope, now, lineTolerance); hit {
			f.store.RecordHit(key)
			stats.Suppressed++
			stats.Reasons[ReasonSuppressedByLocation]++
			changed = true
			continue
		}
		out = append(out, comment)
	}

	if changed {
		// Persist hit counters so off/on ablations and repeated runs see
		// cumulative evidence. Suppression itself already took effect for
		// this run; a save failure is surfaced through the stats instead of
		// failing the review.
		if err := f.store.Save(); err != nil {
			stats.Reasons[ReasonSaveError]++
		}
	}
	return out, stats
}

// Describe returns a human-readable summary for logs and debugging.
func (f *Filter) Describe() string {
	return fmt.Sprintf("memory filter (scope=%s, entries=%d)", f.scope, f.store.Len())
}
