// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package memory

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testEntry(key string, expires time.Time) Entry {
	return Entry{
		Key:       key,
		Category:  "bug",
		Reason:    "confirmed false positive",
		Scope:     "/repo",
		CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		ExpiresAt: expires,
	}
}

func TestStoreRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if err := store.Add(testEntry("key-1", expires)); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("store file mode = %o, want 600", perm)
	}

	reloaded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	got, ok := reloaded.Lookup("key-1", "/repo", now)
	if !ok {
		t.Fatal("entry missing after reload")
	}
	if got.Reason != "confirmed false positive" || !got.ExpiresAt.Equal(expires) {
		t.Fatalf("entry = %#v", got)
	}
}

func TestStoreMissingFileIsEmpty(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if store.Len() != 0 {
		t.Fatalf("Len = %d, want 0", store.Len())
	}
}

func TestStoreRejectsCorruptAndForeignSchema(t *testing.T) {
	dir := t.TempDir()
	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(corrupt); err == nil {
		t.Fatal("corrupt store must error")
	}

	foreign := filepath.Join(dir, "foreign.json")
	if err := os.WriteFile(foreign, []byte(`{"schema":"ocr.memory/v9","entries":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(foreign); err == nil {
		t.Fatal("foreign schema must error")
	}
}

func TestStoreExpiryAndPrune(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory.json"))
	if err != nil {
		t.Fatal(err)
	}
	past := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	future := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if err := store.Add(testEntry("expired", past)); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(testEntry("live", future)); err != nil {
		t.Fatal(err)
	}
	permanent := testEntry("permanent", time.Time{})
	if err := store.Add(permanent); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	if _, ok := store.Lookup("expired", "/repo", now); ok {
		t.Fatal("expired entry must not be returned")
	}
	if _, ok := store.Lookup("live", "/repo", now); !ok {
		t.Fatal("live entry must be returned")
	}
	if _, ok := store.Lookup("permanent", "/repo", now); !ok {
		t.Fatal("zero expiry must never expire")
	}

	if removed := store.Prune(now); removed != 1 {
		t.Fatalf("Prune removed %d, want 1", removed)
	}
	if store.Len() != 2 {
		t.Fatalf("Len = %d, want 2", store.Len())
	}
}

func TestStoreScopeMatching(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory.json"))
	if err != nil {
		t.Fatal(err)
	}
	entry := testEntry("scoped", time.Time{})
	if err := store.Add(entry); err != nil {
		t.Fatal(err)
	}
	global := testEntry("global", time.Time{})
	global.Scope = ""
	if err := store.Add(global); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	if _, ok := store.Lookup("scoped", "/other-repo", now); ok {
		t.Fatal("scoped entry must not apply to another repo")
	}
	if _, ok := store.Lookup("scoped", "/repo", now); !ok {
		t.Fatal("scoped entry must apply to its own repo")
	}
	if _, ok := store.Lookup("global", "/anything", now); !ok {
		t.Fatal("global entry must apply everywhere")
	}
}

func TestAddPreservesHitsAndCreatedAt(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory.json"))
	if err != nil {
		t.Fatal(err)
	}
	original := testEntry("key", time.Time{})
	original.CreatedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := store.Add(original); err != nil {
		t.Fatal(err)
	}
	store.RecordHit("key")
	store.RecordHit("key")

	refresh := testEntry("key", time.Time{})
	refresh.Reason = "updated reason"
	if err := store.Add(refresh); err != nil {
		t.Fatal(err)
	}
	got, ok := store.Lookup("key", "/repo", time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	if !ok {
		t.Fatal("entry missing")
	}
	if got.Hits != 2 {
		t.Fatalf("Hits = %d, want 2 (must survive re-add)", got.Hits)
	}
	if !got.CreatedAt.Equal(original.CreatedAt) {
		t.Fatalf("CreatedAt = %v, want %v", got.CreatedAt, original.CreatedAt)
	}
	if got.Reason != "updated reason" {
		t.Fatalf("Reason = %q, want updated", got.Reason)
	}
}

func TestRemoveAndRecordHit(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory.json"))
	if err != nil {
		t.Fatal(err)
	}
	if removed := store.Remove("absent"); removed != 0 {
		t.Fatalf("removed %d, want 0", removed)
	}
	if err := store.Add(testEntry("key", time.Time{})); err != nil {
		t.Fatal(err)
	}
	if removed := store.Remove("key"); removed != 1 {
		t.Fatalf("removed %d, want 1", removed)
	}
	if store.Len() != 0 {
		t.Fatalf("Len = %d, want 0", store.Len())
	}
	store.RecordHit("key") // must not panic on absent key
}

func TestListIsSortedByKey(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "memory.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"c", "a", "b"} {
		if err := store.Add(testEntry(key, time.Time{})); err != nil {
			t.Fatal(err)
		}
	}
	list := store.List()
	if len(list) != 3 {
		t.Fatalf("len = %d, want 3", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].Key >= list[i].Key {
			t.Fatalf("list not sorted: %v", list)
		}
	}
}
