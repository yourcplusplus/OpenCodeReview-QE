// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package memory

import (
	"testing"

	"github.com/alibaba/open-code-review/internal/model"
)

func comment(path, content, category string, start, end int) model.LlmComment {
	return model.LlmComment{
		Path:      path,
		Content:   content,
		StartLine: start,
		EndLine:   end,
		Category:  category,
		Severity:  "medium",
	}
}

func TestKeyIssueFingerprintIgnoresPathAndLines(t *testing.T) {
	a := KeyIssueFingerprintFromComment(comment("a.go", "sql injection risk", "bug", 10, 12))
	b := KeyIssueFingerprintFromComment(comment("other/pkg/b.go", "sql injection risk", "bug", 900, 905))
	if a != b {
		t.Fatalf("same issue at different locations produced different keys:\n%s\n%s", a, b)
	}
}

func TestKeyIssueFingerprintNormalizesText(t *testing.T) {
	base := KeyIssueFingerprintFromComment(comment("a.go", "Possible nil pointer dereference", "bug", 1, 1))
	same := KeyIssueFingerprintFromComment(comment("a.go", "possible   NIL pointer\tdereference ", "bug", 1, 1))
	if base != same {
		t.Fatalf("case/whitespace variants produced different keys:\n%s\n%s", base, same)
	}
}

func TestKeyIssueFingerprintSeparatesCategories(t *testing.T) {
	bug := KeyIssueFingerprintFromComment(comment("a.go", "same text", "bug", 1, 1))
	perf := KeyIssueFingerprintFromComment(comment("a.go", "same text", "performance", 1, 1))
	if bug == perf {
		t.Fatal("different categories must not share a key")
	}
}

func TestKeyIssueFingerprintNormalizesUnknownCategory(t *testing.T) {
	a := KeyIssueFingerprintFromComment(comment("a.go", "text", "", 1, 1))
	b := KeyIssueFingerprintFromComment(comment("a.go", "text", "weird-category", 1, 1))
	if a != b {
		t.Fatalf("unknown categories must normalize to one bucket:\n%s\n%s", a, b)
	}
}

func TestLocationFingerprintIncludesPathAndLines(t *testing.T) {
	base := LocationFingerprint(comment("a.go", "text", "bug", 10, 12))
	sameLine := LocationFingerprint(comment("a.go", "totally different words", "bug", 10, 12))
	otherLine := LocationFingerprint(comment("a.go", "text", "bug", 11, 12))
	otherPath := LocationFingerprint(comment("b.go", "text", "bug", 10, 12))

	if base != sameLine {
		t.Fatal("same location must collide for run-level dedup")
	}
	if base == otherLine {
		t.Fatal("different line span must not collide")
	}
	if base == otherPath {
		t.Fatal("different path must not collide")
	}
}
