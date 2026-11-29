// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"testing"

	"github.com/alibaba/open-code-review/internal/model"
)

func negativeRecords() []Record {
	return []Record{
		sampleRecord("https://github.com/acme/app/pull/1", "b1", "h1", "a.go", "rejected finding text", 10, 12, 0),
		sampleRecord("https://github.com/acme/app/pull/1", "b1", "h1", "b.go", "other rejection", 30, 30, 0),
		sampleRecord("https://github.com/acme/app/pull/2", "b2", "h2", "c.go", "kept positive", 5, 5, 1),
	}
}

func TestLoadNegativesKeepsOnlyLabel0(t *testing.T) {
	path := writeDataset(t, "v1.json", negativeRecords())
	set, count, err := LoadNegatives(path)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || len(set.Locations) != 2 {
		t.Fatalf("negatives = %d / %d, want 2 / 2", count, len(set.Locations))
	}
}

func TestEchoDetectsContentAndLocation(t *testing.T) {
	path := writeDataset(t, "v1.json", negativeRecords())
	set, _, err := LoadNegatives(path)
	if err != nil {
		t.Fatal(err)
	}
	predictions := []model.LlmComment{
		rescoreComment("a.go", "rejected finding text", "bug", 10),    // content echo (verbatim)
		rescoreComment("a.go", "totally reworded version", "bug", 11), // location echo only
		rescoreComment("a.go", "unrelated real issue", "bug", 100),    // clean
		rescoreComment("z.go", "rejected finding text", "bug", 99),    // content echo on other path
	}
	echoed, byContent, byLocation := set.Echo(predictions, 3)
	if echoed != 3 || byContent != 2 || byLocation != 1 {
		t.Fatalf("echo=%d content=%d location=%d, want 3/2/1", echoed, byContent, byLocation)
	}
}

func TestEchoRespectsCategoryMismatch(t *testing.T) {
	path := writeDataset(t, "v1.json", negativeRecords())
	set, _, _ := LoadNegatives(path)
	predictions := []model.LlmComment{
		rescoreComment("a.go", "reworded version", "security", 11), // same place, different family
	}
	echoed, _, byLocation := set.Echo(predictions, 3)
	if echoed != 0 || byLocation != 0 {
		t.Fatalf("category mismatch must not echo: %d/%d", echoed, byLocation)
	}
}
