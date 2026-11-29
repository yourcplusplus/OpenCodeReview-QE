// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package memory

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// DefaultTTL is how long a suppression entry stays active. Suppressions are
// judgements about a moving codebase, so they expire rather than accumulate
// forever; re-adding an entry refreshes it.
const DefaultTTL = 90 * 24 * time.Hour

// StoreSchema identifies the on-disk format. Load rejects other versions so
// a future format change fails loudly instead of silently ignoring entries.
const StoreSchema = "ocr.memory/v1"

// Entry kinds. Content entries suppress by exact fingerprint; location
// entries suppress any comment of the same category that lands on the same
// file and line window — LLMs reword findings across runs (measured: content
// keys recur ~0%, location keys ~60%), so suppression needs both channels.
const (
	EntryKindContent  = "content"
	EntryKindLocation = "location"
)

// Entry is one suppressed key issue.
type Entry struct {
	Key       string    `json:"key"`
	Kind      string    `json:"kind,omitempty"` // content (default) | location
	Category  string    `json:"category,omitempty"`
	Path      string    `json:"path,omitempty"`       // location entries only
	StartLine int       `json:"start_line,omitempty"` // location entries only
	EndLine   int       `json:"end_line,omitempty"`   // location entries only
	Reason    string    `json:"reason,omitempty"`
	Scope     string    `json:"scope,omitempty"` // absolute repo path; empty = global
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Hits      int       `json:"hits"`
}

// Expired reports whether the entry is past its TTL at the given time. A
// zero ExpiresAt never expires (explicit permanent suppression).
func (e Entry) Expired(now time.Time) bool {
	return !e.ExpiresAt.IsZero() && !now.Before(e.ExpiresAt)
}

// MatchesScope reports whether the entry applies to the given repo scope.
// An entry with an empty scope is global.
func (e Entry) MatchesScope(scope string) bool {
	return e.Scope == "" || e.Scope == scope
}

// storeFile is the on-disk document.
type storeFile struct {
	Schema  string           `json:"schema"`
	Entries map[string]Entry `json:"entries"`
}

// Store is a JSON-file-backed suppression table. Safe for concurrent use
// within one process; cross-process writers rely on the atomic replace in
// Save.
type Store struct {
	path    string
	entries map[string]Entry
}

// DefaultStorePath is the per-project suppression table location, next to
// the project rule file the review pipeline already reads.
func DefaultStorePath(repoDir string) string {
	return filepath.Join(repoDir, ".opencodereview", "memory.json")
}

// NewStore returns an empty store bound to path. Use it to build a store
// programmatically (e.g. eval memory seeding); Open is for reading existing
// files.
func NewStore(path string) *Store {
	return &Store{path: path, entries: make(map[string]Entry)}
}

// SetPath rebinds where Save writes. Used when a store was built
// programmatically and the caller decides the destination afterwards.
func (s *Store) SetPath(path string) {
	if s != nil {
		s.path = path
	}
}

// Open loads the store at path. A missing file yields an empty store; a
// corrupt file or a foreign schema is an error so the caller can disable
// memory loudly instead of silently reviewing with no suppressions.
func Open(path string) (*Store, error) {
	s := &Store{path: path, entries: make(map[string]Entry)}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("read memory store %s: %w", path, err)
	}
	var file storeFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("parse memory store %s: %w", path, err)
	}
	if file.Schema != StoreSchema {
		return nil, fmt.Errorf("memory store %s has schema %q, want %q", path, file.Schema, StoreSchema)
	}
	if file.Entries != nil {
		s.entries = file.Entries
	}
	return s, nil
}

// Save atomically writes the store: temp file in the same directory, then
// rename. The file is created 0600 because entries quote review content.
func (s *Store) Save() error {
	if s == nil {
		return fmt.Errorf("memory store is nil")
	}
	file := storeFile{Schema: StoreSchema, Entries: s.entries}
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("encode memory store: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create memory store dir: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write memory store: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("install memory store %s: %w", s.path, err)
	}
	return nil
}

// Lookup returns the live entry for key, if any. Expired entries are treated
// as absent (and remain on disk until Prune).
func (s *Store) Lookup(key, scope string, now time.Time) (Entry, bool) {
	if s == nil {
		return Entry{}, false
	}
	entry, ok := s.entries[key]
	if !ok || entry.Expired(now) || !entry.MatchesScope(scope) {
		return Entry{}, false
	}
	return entry, true
}

// Add inserts or refreshes an entry. Re-adding an existing key updates the
// reason, scope, category and expiry but preserves the cumulative Hits
// count: hits are evidence about the key, not about one edit session.
func (s *Store) Add(entry Entry) error {
	if s == nil {
		return fmt.Errorf("memory store is nil")
	}
	if entry.Key == "" {
		return fmt.Errorf("memory entry key is empty")
	}
	if existing, ok := s.entries[entry.Key]; ok {
		entry.Hits = existing.Hits
		if entry.CreatedAt.IsZero() {
			entry.CreatedAt = existing.CreatedAt
		}
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	entry.CreatedAt = entry.CreatedAt.UTC()
	if !entry.ExpiresAt.IsZero() {
		entry.ExpiresAt = entry.ExpiresAt.UTC()
	}
	if s.entries == nil {
		s.entries = make(map[string]Entry)
	}
	s.entries[entry.Key] = entry
	return nil
}

// Remove deletes the given keys. It reports how many were actually present.
func (s *Store) Remove(keys ...string) int {
	if s == nil {
		return 0
	}
	removed := 0
	for _, key := range keys {
		if _, ok := s.entries[key]; ok {
			delete(s.entries, key)
			removed++
		}
	}
	return removed
}

// Prune drops expired entries and reports how many were removed. It does not
// Save; callers decide when to persist.
func (s *Store) Prune(now time.Time) int {
	if s == nil {
		return 0
	}
	removed := 0
	for key, entry := range s.entries {
		if entry.Expired(now) {
			delete(s.entries, key)
			removed++
		}
	}
	return removed
}

// LookupLocation finds a live location entry covering the given finding:
// same file, compatible category, and a line window that contains the
// prediction's start line. Location entries cannot be hash-keyed because
// their whole point is range matching, so they are scanned linearly —
// suppression tables are small (hundreds of entries), and this runs once per
// generated comment.
func (s *Store) LookupLocation(path, category string, startLine int, scope string, now time.Time, lineTolerance int) (Entry, bool) {
	if s == nil {
		return Entry{}, false
	}
	for _, entry := range s.entries {
		if entry.Kind != EntryKindLocation || entry.Expired(now) || !entry.MatchesScope(scope) {
			continue
		}
		if entry.Path != path || normalizeCategoryStr(entry.Category) != normalizeCategoryStr(category) {
			continue
		}
		if startLine >= entry.StartLine-lineTolerance && startLine <= entry.EndLine+lineTolerance {
			return entry, true
		}
	}
	return Entry{}, false
}

// RecordHit increments the hit counter of a live entry. It is a no-op for
// absent keys.
func (s *Store) RecordHit(key string) {
	if s == nil {
		return
	}
	if entry, ok := s.entries[key]; ok {
		entry.Hits++
		s.entries[key] = entry
	}
}

// List returns all entries sorted by key for stable output.
func (s *Store) List() []Entry {
	if s == nil {
		return nil
	}
	out := make([]Entry, 0, len(s.entries))
	for _, entry := range s.entries {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Len reports the number of stored entries, including expired ones.
func (s *Store) Len() int {
	if s == nil {
		return 0
	}
	return len(s.entries)
}
