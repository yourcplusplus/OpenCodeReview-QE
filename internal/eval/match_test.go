// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"testing"

	"github.com/alibaba/open-code-review/internal/model"
)

func prediction(path string, line int, category string) model.LlmComment {
	return model.LlmComment{
		Path:      path,
		Content:   "prediction",
		StartLine: line,
		EndLine:   line,
		Category:  category,
		Severity:  "high",
	}
}

func reference(path string, start, end int, category string) ReferenceComment {
	return ReferenceComment{
		Path:      path,
		Content:   "reference",
		StartLine: start,
		EndLine:   end,
		Category:  category,
	}
}

func TestCanonicalCategory(t *testing.T) {
	tests := map[string]string{
		"Code Defect":                     "bug",
		"bug":                             "bug",
		"Security Vulnerability":          "security",
		"performance":                     "performance",
		"Maintainability and Readability": "maintainability",
		"style":                           "maintainability",
		"test":                            "maintainability",
		"documentation":                   "maintainability",
		"other":                           "maintainability",
		"custom-category":                 "custom category",
		"":                                "",
	}
	for raw, want := range tests {
		if got := CanonicalCategory(raw); got != want {
			t.Errorf("CanonicalCategory(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestMatchExactAndLineTolerance(t *testing.T) {
	ref := reference("a.go", 10, 12, "Code Defect")
	tests := []struct {
		line int
		want bool
	}{
		{9, true},
		{10, true},
		{12, true},
		{15, true},
		{6, false},
		{16, false},
	}
	for _, tt := range tests {
		result := Match([]model.LlmComment{prediction("a.go", tt.line, "bug")}, []ReferenceComment{ref})
		if got := len(result.Matches) == 1; got != tt.want {
			t.Errorf("line %d matched = %v, want %v", tt.line, got, tt.want)
		}
	}
}

func TestMatchRequiresSamePathAndCategory(t *testing.T) {
	ref := reference("a.go", 10, 10, "Code Defect")
	pathResult := Match([]model.LlmComment{prediction("b.go", 10, "bug")}, []ReferenceComment{ref})
	if len(pathResult.Matches) != 0 {
		t.Fatal("different path must not match")
	}
	categoryResult := Match([]model.LlmComment{prediction("a.go", 10, "security")}, []ReferenceComment{ref})
	if len(categoryResult.Matches) != 0 {
		t.Fatal("different category must not match")
	}
	if categoryResult.Failures.WrongCategory != 1 || categoryResult.Failures.Missed != 1 {
		t.Fatalf("category failure = %#v", categoryResult.Failures)
	}
}

func TestMatchGreedyOneToOne(t *testing.T) {
	refs := []ReferenceComment{
		reference("a.go", 10, 10, "Code Defect"),
		reference("a.go", 20, 20, "Code Defect"),
	}
	preds := []model.LlmComment{
		prediction("a.go", 11, "bug"),
		prediction("a.go", 12, "bug"),
	}
	result := Match(preds, refs)

	if len(result.Matches) != 1 {
		t.Fatalf("matches = %d, want 1", len(result.Matches))
	}
	if result.Matches[0].Prediction != 0 || result.Matches[0].Reference != 0 {
		t.Fatalf("greedy match = %#v, want closest prediction 0 -> reference 0", result.Matches[0])
	}
	if result.Precision != 0.5 || result.Recall != 0.5 || result.F1 != 0.5 {
		t.Fatalf("scores = %v/%v/%v", result.Precision, result.Recall, result.F1)
	}
	if result.Failures.Mislocated != 1 || result.Failures.Missed != 1 {
		t.Fatalf("failures = %#v", result.Failures)
	}
}

func TestMatchPicksClosestPrediction(t *testing.T) {
	ref := reference("a.go", 10, 10, "Code Defect")
	preds := []model.LlmComment{
		prediction("a.go", 8, "bug"),
		prediction("a.go", 9, "bug"),
	}
	result := Match(preds, []ReferenceComment{ref})

	if len(result.Matches) != 1 {
		t.Fatalf("matches = %d", len(result.Matches))
	}
	if result.Matches[0].Prediction != 1 || result.Matches[0].Distance != 1 {
		t.Fatalf("closest match = %#v", result.Matches[0])
	}
}

func TestMatchFailureTaxonomy(t *testing.T) {
	t.Run("mislocated", func(t *testing.T) {
		result := Match(
			[]model.LlmComment{prediction("a.go", 30, "bug")},
			[]ReferenceComment{reference("a.go", 10, 10, "Code Defect")},
		)
		if result.Failures.Mislocated != 1 || result.Failures.Missed != 1 || result.Failures.FalsePositive != 0 {
			t.Fatalf("failures = %#v", result.Failures)
		}
	})
	t.Run("false positive", func(t *testing.T) {
		result := Match(
			[]model.LlmComment{prediction("other.go", 10, "bug")},
			[]ReferenceComment{reference("a.go", 10, 10, "Code Defect")},
		)
		if result.Failures.FalsePositive != 1 || result.Failures.Missed != 1 {
			t.Fatalf("failures = %#v", result.Failures)
		}
	})
	t.Run("missed", func(t *testing.T) {
		result := Match(nil, []ReferenceComment{reference("a.go", 10, 10, "Code Defect")})
		if result.Failures.Missed != 1 || result.Recall != 0 {
			t.Fatalf("result = %#v", result)
		}
	})
}

func TestMatchEmpty(t *testing.T) {
	result := Match(nil, nil)
	if len(result.Matches) != 0 || result.Precision != 0 || result.Recall != 0 || result.F1 != 0 {
		t.Fatalf("empty result = %#v", result)
	}
}
