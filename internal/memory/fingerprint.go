// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

// Package memory implements cross-PR false-positive suppression for review
// comments. It is a comment post-processor, not an agent-loop change: the
// agent pipeline is untouched, and the gate keeps judging whatever survives
// the filter.
//
// Two fingerprint levels, mirroring the pr-agent design:
//
//   - key_issue_fingerprint: normalized content + category, deliberately
//     excluding path and line numbers, so the same issue survives comment
//     drift across PRs. This is the cross-PR suppression key.
//   - location_fingerprint: path + line + category, used only for run-level
//     deduplication (the same finding filed twice in one review).
package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/alibaba/open-code-review/internal/model"
)

// Fingerprint kinds, exported for store records and debugging.
const (
	KindKeyIssue  = "key_issue"
	KindLocation  = "location"
	fingerprintV1 = "v1"
)

// normalizeText collapses the aspects of comment content that LLMs reword
// freely — case and whitespace — while keeping the wording itself, which is
// what makes the same finding recognizable across PRs.
func normalizeText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// KeyIssueFingerprint derives the cross-PR suppression key from a comment's
// category and content. Path and line numbers are deliberately excluded:
// review pipelines relocate comments and diffs shift lines between runs, so
// a key that includes them would never match on the second appearance.
func KeyIssueFingerprint(category, content string) string {
	h := sha256.New()
	h.Write([]byte(KindKeyIssue))
	h.Write([]byte("\x00"))
	h.Write([]byte(fingerprintV1))
	h.Write([]byte("\x00"))
	h.Write([]byte(normalizeCategory(category)))
	h.Write([]byte("\x00"))
	h.Write([]byte(normalizeText(content)))
	return hex.EncodeToString(h.Sum(nil))
}

// KeyIssueFingerprintFromComment is a convenience wrapper for model comments.
func KeyIssueFingerprintFromComment(c model.LlmComment) string {
	return KeyIssueFingerprint(c.Category, c.Content)
}

// LocationFingerprint derives the run-level dedup key: same file, same line
// span, same category. Two comments sharing it in one review are the same
// finding filed twice.
func LocationFingerprint(c model.LlmComment) string {
	h := sha256.New()
	h.Write([]byte(KindLocation))
	h.Write([]byte("\x00"))
	h.Write([]byte(fingerprintV1))
	h.Write([]byte("\x00"))
	h.Write([]byte(c.Path))
	h.Write([]byte("\x00"))
	h.Write([]byte(strconv.Itoa(c.StartLine)))
	h.Write([]byte("\x00"))
	h.Write([]byte(strconv.Itoa(c.EndLine)))
	h.Write([]byte("\x00"))
	h.Write([]byte(normalizeCategory(c.Category)))
	return hex.EncodeToString(h.Sum(nil))
}

// normalizeCategoryStr is the exported-behavior twin of normalizeCategory for
// store-side location matching (package-internal alias).
func normalizeCategoryStr(category string) string { return normalizeCategory(category) }

// normalizeCategory canonicalizes the OCR category vocabulary. Unknown or
// empty categories normalize to "unknown" so they still form stable keys.
func normalizeCategory(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "bug", "security", "performance", "maintainability", "test", "style", "documentation", "other":
		return strings.ToLower(strings.TrimSpace(category))
	default:
		return "unknown"
	}
}
