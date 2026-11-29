// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package memory

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/model"
)

// mkUnwritableDir creates a directory whose permissions block file creation
// for the current user. Skipped automatically when running as root, where
// permission bits do not apply.
func mkUnwritableDir(path string) error {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	return os.Chmod(path, 0o500)
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "memory.json"))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestFilterName(t *testing.T) {
	filter := NewFilter(newTestStore(t), "/repo")
	if filter.Name() != "memory" {
		t.Fatalf("Name = %q", filter.Name())
	}
}

func TestFilterEmptyInput(t *testing.T) {
	filter := NewFilter(newTestStore(t), "/repo")
	out, stats := filter.Apply("/repo", nil)
	if out != nil {
		t.Fatalf("out = %#v, want nil", out)
	}
	if stats.Suppressed != 0 || len(stats.Reasons) != 0 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestFilterDedupsSameLocationInOneRun(t *testing.T) {
	filter := NewFilter(newTestStore(t), "/repo")
	in := []model.LlmComment{
		comment("a.go", "first finding", "bug", 10, 12),
		comment("a.go", "first finding reworded slightly", "bug", 10, 12),
		comment("b.go", "different file", "bug", 10, 12),
	}
	out, stats := filter.Apply("/repo", in)

	if len(out) != 2 {
		t.Fatalf("kept %d comments, want 2: %#v", len(out), out)
	}
	if out[0].Content != "first finding" || out[1].Content != "different file" {
		t.Fatalf("kept wrong comments: %#v", out)
	}
	if stats.Suppressed != 1 || stats.Reasons[ReasonDuplicate] != 1 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestFilterSuppressesStoredKeyIssue(t *testing.T) {
	store := newTestStore(t)
	suppressed := comment("a.go", "nil map write without check", "bug", 10, 12)
	if err := store.Add(Entry{
		Key:      KeyIssueFingerprintFromComment(suppressed),
		Category: "bug",
		Reason:   "known false positive",
		Scope:    "/repo",
	}); err != nil {
		t.Fatal(err)
	}

	filter := NewFilter(store, "/repo")
	in := []model.LlmComment{
		comment("other/path.go", "nil map write without check", "bug", 500, 501),
		comment("a.go", "unrelated finding", "performance", 3, 3),
	}
	out, stats := filter.Apply("/repo", in)

	if len(out) != 1 || out[0].Content != "unrelated finding" {
		t.Fatalf("out = %#v", out)
	}
	if stats.Suppressed != 1 || stats.Reasons[ReasonSuppressed] != 1 {
		t.Fatalf("stats = %#v", stats)
	}
	// Hit counter must be incremented and persisted by Apply's Save.
	reloaded, err := Open(store.path)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := reloaded.Lookup(KeyIssueFingerprintFromComment(suppressed), "/repo", time.Now())
	if !ok || entry.Hits != 1 {
		t.Fatalf("hit not persisted: %#v ok=%v", entry, ok)
	}
}

func TestFilterRespectsScopeAndExpiry(t *testing.T) {
	store := newTestStore(t)
	target := comment("a.go", "cross repo issue", "bug", 1, 1)
	if err := store.Add(Entry{
		Key:       KeyIssueFingerprintFromComment(target),
		Scope:     "/other-repo",
		ExpiresAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	filter := NewFilter(store, "/repo")
	in := []model.LlmComment{target}
	out, stats := filter.Apply("/repo", in)

	if len(out) != 1 {
		t.Fatalf("comment from another repo with expired entry must survive: %#v", out)
	}
	if stats.Suppressed != 0 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestFilterKeepsCommentsWithoutContent(t *testing.T) {
	filter := NewFilter(newTestStore(t), "/repo")
	empty := model.LlmComment{Path: "a.go", StartLine: 1, EndLine: 1}
	out, stats := filter.Apply("/repo", []model.LlmComment{empty, empty})

	if len(out) != 2 {
		t.Fatalf("content-less comments must pass through, got %#v", out)
	}
	if stats.Suppressed != 0 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestFilterDoesNotMutateInput(t *testing.T) {
	store := newTestStore(t)
	target := comment("a.go", "known issue", "bug", 1, 1)
	if err := store.Add(Entry{Key: KeyIssueFingerprintFromComment(target), Scope: "/repo"}); err != nil {
		t.Fatal(err)
	}
	filter := NewFilter(store, "/repo")
	in := []model.LlmComment{target}
	if _, _ = filter.Apply("/repo", in); len(in) != 1 || in[0] != target {
		t.Fatalf("input mutated: %#v", in)
	}
}

func TestFilterIsIdempotentForDuplicates(t *testing.T) {
	filter := NewFilter(newTestStore(t), "/repo")
	in := []model.LlmComment{
		comment("a.go", "dup", "bug", 1, 1),
		comment("a.go", "dup", "bug", 1, 1),
	}
	once, stats1 := filter.Apply("/repo", in)
	twice, stats2 := filter.Apply("/repo", once)

	if len(once) != 1 || len(twice) != 1 {
		t.Fatalf("once=%d twice=%d, want 1/1", len(once), len(twice))
	}
	if stats1.Suppressed != 1 || stats2.Suppressed != 0 {
		t.Fatalf("suppression must be stable: %d then %d", stats1.Suppressed, stats2.Suppressed)
	}
}

func TestFilterDoesNotSaveWhenNothingChanged(t *testing.T) {
	store := newTestStore(t)
	filter := NewFilter(store, "/repo")
	in := []model.LlmComment{comment("a.go", "unique finding", "bug", 1, 1)}
	if _, _ = filter.Apply("/repo", in); store.Len() != 0 {
		t.Fatalf("clean run must not create store entries: %d", store.Len())
	}
}

func TestFilterSaveErrorIsObservable(t *testing.T) {
	// A store whose directory is unwritable makes Save fail after suppression
	// already took effect; the failure must surface in the stats.
	dir := t.TempDir()
	unwritable := filepath.Join(dir, "ro")
	if err := mkUnwritableDir(unwritable); err != nil {
		t.Skipf("cannot set up unwritable dir: %v", err)
	}
	storePath := filepath.Join(unwritable, "memory.json")
	store, err := Open(storePath)
	if err != nil {
		t.Fatal(err)
	}
	target := comment("a.go", "suppressed anyway", "bug", 1, 1)
	if err := store.Add(Entry{Key: KeyIssueFingerprintFromComment(target), Scope: "/repo"}); err != nil {
		t.Fatal(err)
	}

	filter := NewFilter(store, "/repo")
	out, stats := filter.Apply("/repo", []model.LlmComment{target})
	if len(out) != 0 {
		t.Fatalf("suppression must still apply: %#v", out)
	}
	if stats.Reasons[ReasonSaveError] != 1 {
		t.Fatalf("save error must be observable: %#v", stats)
	}
}

func TestFilterSuppressesByLocationChannel(t *testing.T) {
	store := newTestStore(t)
	if err := store.Add(Entry{
		Key:       "loc-fixture",
		Kind:      EntryKindLocation,
		Category:  "bug",
		Path:      "a.go",
		StartLine: 10,
		EndLine:   12,
		Scope:     "/repo",
	}); err != nil {
		t.Fatal(err)
	}
	filter := NewFilter(store, "/repo")
	in := []model.LlmComment{
		comment("a.go", "reworded beyond recognition", "bug", 13, 14),   // same window
		comment("a.go", "same file wrong category", "security", 11, 11), // category mismatch
		comment("b.go", "same text other file", "bug", 11, 11),          // path mismatch
		comment("a.go", "same file far line", "bug", 40, 40),            // outside window
	}
	out, stats := filter.Apply("/repo", in)

	if len(out) != 3 {
		t.Fatalf("kept %d, want 3: %#v", len(out), out)
	}
	if stats.Reasons[ReasonSuppressedByLocation] != 1 || stats.Reasons[ReasonSuppressed] != 0 {
		t.Fatalf("stats = %#v", stats)
	}
	if out[0].Content != "same file wrong category" {
		t.Fatalf("category mismatch must survive: %#v", out)
	}
}
