// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package postprocess

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/alibaba/open-code-review/internal/model"
)

func testComment(path, content string, startLine int) model.LlmComment {
	return model.LlmComment{
		Path:      path,
		Content:   content,
		StartLine: startLine,
		EndLine:   startLine,
		Category:  "bug",
		Severity:  "high",
	}
}

type recordingProcessor struct {
	name    string
	apply   func(repoDir string, in []model.LlmComment) ([]model.LlmComment, Stats)
	seenDir string
	seen    [][]string
}

func (p *recordingProcessor) Name() string { return p.name }

func (p *recordingProcessor) Apply(repoDir string, in []model.LlmComment) ([]model.LlmComment, Stats) {
	p.seenDir = repoDir
	paths := make([]string, len(in))
	for i, comment := range in {
		paths[i] = comment.Path
	}
	p.seen = append(p.seen, paths)
	if p.apply != nil {
		return p.apply(repoDir, in)
	}
	return in, Stats{}
}

func TestApplyEmptyChainPreservesInput(t *testing.T) {
	in := []model.LlmComment{
		testComment("a.go", "first", 10),
		testComment("b.go", "second", 20),
	}
	got, stats := Apply("/repo", in, nil)

	if !reflect.DeepEqual(got, in) {
		t.Fatalf("empty chain changed comments:\n got %#v\nwant %#v", got, in)
	}
	if !reflect.DeepEqual(stats, Stats{}) {
		t.Fatalf("empty chain stats = %#v, want zero", stats)
	}
}

func TestApplyEmptyInputDoesNotPanic(t *testing.T) {
	processor := &recordingProcessor{name: "noop"}
	got, stats := Apply("/repo", nil, []PostProcessor{processor})

	if got != nil {
		t.Fatalf("nil input produced %#v, want nil", got)
	}
	if len(stats.Reasons) != 0 || stats.Suppressed != 0 {
		t.Fatalf("stats = %#v, want zero", stats)
	}
	if len(processor.seen) != 1 || len(processor.seen[0]) != 0 {
		t.Fatalf("processor saw %#v, want one empty call", processor.seen)
	}
}

func TestApplyRunsInRegistrationOrder(t *testing.T) {
	in := []model.LlmComment{
		testComment("keep.go", "keep", 1),
		testComment("drop.go", "drop", 2),
	}
	first := &recordingProcessor{
		name: "first",
		apply: func(_ string, in []model.LlmComment) ([]model.LlmComment, Stats) {
			out := in[:0]
			for _, comment := range in {
				if comment.Path != "drop.go" {
					out = append(out, comment)
				}
			}
			return out, Stats{Suppressed: 1, Reasons: map[string]int{"known-false-positive": 1}}
		},
	}
	second := &recordingProcessor{name: "second"}

	got, stats := Apply("/repo", in, []PostProcessor{first, second})

	want := []model.LlmComment{testComment("keep.go", "keep", 1)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("output = %#v, want %#v", got, want)
	}
	if first.seenDir != "/repo" {
		t.Fatalf("repoDir = %q, want /repo", first.seenDir)
	}
	if len(second.seen) != 1 || !reflect.DeepEqual(second.seen[0], []string{"keep.go"}) {
		t.Fatalf("second processor saw %#v, want [keep.go]", second.seen)
	}
	if stats.Suppressed != 1 || stats.Reasons["known-false-positive"] != 1 {
		t.Fatalf("stats = %#v, want one suppression", stats)
	}
}

func TestApplyMergesStats(t *testing.T) {
	first := &recordingProcessor{
		name: "first",
		apply: func(_ string, in []model.LlmComment) ([]model.LlmComment, Stats) {
			return in, Stats{Suppressed: 2, Reasons: map[string]int{"a": 1, "shared": 1}}
		},
	}
	second := &recordingProcessor{
		name: "second",
		apply: func(_ string, in []model.LlmComment) ([]model.LlmComment, Stats) {
			return in, Stats{Suppressed: 1, Reasons: map[string]int{"shared": 1}}
		},
	}

	_, stats := Apply("/repo", nil, []PostProcessor{first, second})

	if stats.Suppressed != 3 {
		t.Fatalf("Suppressed = %d, want 3", stats.Suppressed)
	}
	wantReasons := map[string]int{"a": 1, "shared": 2}
	if !reflect.DeepEqual(stats.Reasons, wantReasons) {
		t.Fatalf("Reasons = %#v, want %#v", stats.Reasons, wantReasons)
	}
}

func TestApplyDoesNotMutateInput(t *testing.T) {
	in := []model.LlmComment{testComment("a.go", "original", 1)}
	mutator := &recordingProcessor{
		name: "mutator",
		apply: func(_ string, in []model.LlmComment) ([]model.LlmComment, Stats) {
			in[0].Path = "mutated.go"
			in[0].Content = "mutated"
			return in, Stats{}
		},
	}

	got, _ := Apply("/repo", in, []PostProcessor{mutator})

	if !reflect.DeepEqual(in, []model.LlmComment{testComment("a.go", "original", 1)}) {
		t.Fatalf("input was mutated: %#v", in)
	}
	if got[0].Path != "mutated.go" || got[0].Content != "mutated" {
		t.Fatalf("processor output not returned: %#v", got)
	}
}

func TestApplySkipsNil(t *testing.T) {
	in := []model.LlmComment{testComment("a.go", "a", 1)}
	got, stats := Apply("/repo", in, []PostProcessor{nil})

	if !reflect.DeepEqual(got, in) {
		t.Fatalf("output = %#v, want %#v", got, in)
	}
	if !reflect.DeepEqual(stats, Stats{}) {
		t.Fatalf("stats = %#v, want zero", stats)
	}
}

func TestApplyIsIdempotentForStableProcessor(t *testing.T) {
	filter := &recordingProcessor{
		name: "filter",
		apply: func(_ string, in []model.LlmComment) ([]model.LlmComment, Stats) {
			out := make([]model.LlmComment, 0, len(in))
			for _, comment := range in {
				if comment.Path != "drop.go" {
					out = append(out, comment)
				}
			}
			return out, Stats{Suppressed: len(in) - len(out)}
		},
	}
	in := []model.LlmComment{
		testComment("keep.go", "keep", 1),
		testComment("drop.go", "drop", 2),
	}

	once, firstStats := Apply("/repo", in, []PostProcessor{filter})
	twice, secondStats := Apply("/repo", once, []PostProcessor{filter})

	if !reflect.DeepEqual(once, twice) {
		t.Fatalf("second pass changed output: %#v vs %#v", once, twice)
	}
	if firstStats.Suppressed != 1 || secondStats.Suppressed != 0 {
		t.Fatalf("suppression stats = %d then %d, want 1 then 0", firstStats.Suppressed, secondStats.Suppressed)
	}
}

func TestWriteStats(t *testing.T) {
	t.Run("zero stats stays silent", func(t *testing.T) {
		var buf bytes.Buffer
		WriteStats(&buf, Stats{})
		if buf.Len() != 0 {
			t.Fatalf("output = %q, want empty", buf.String())
		}
	})

	t.Run("non-zero stats are sorted", func(t *testing.T) {
		var buf bytes.Buffer
		WriteStats(&buf, Stats{
			Suppressed: 3,
			Reasons:    map[string]int{"z-reason": 1, "a-reason": 2},
		})
		want := "[ocr] postprocess: suppressed 3 comment(s)\n" +
			"[ocr] postprocess:   a-reason: 2\n" +
			"[ocr] postprocess:   z-reason: 1\n"
		if buf.String() != want {
			t.Fatalf("output = %q, want %q", buf.String(), want)
		}
	})
}
