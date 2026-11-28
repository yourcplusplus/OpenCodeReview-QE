// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/memory"
)

// TestReviewMemoryEndToEnd proves the whole W3 chain against the real review
// pipeline: a seeded store suppresses the fixture's comment before output,
// and the gate sees zero findings as a result.
func TestReviewMemoryEndToEnd(t *testing.T) {
	repo := retryTestRepo(t)

	// Seed a global suppression store for the comment the fakeLLM emits.
	store, err := memory.Open(memory.DefaultStorePath(repo))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Add(memory.Entry{
		Key:      memory.KeyIssueFingerprint("bug", "gate fixture finding"),
		Category: "bug",
		Reason:   "e2e fixture false positive",
		Scope:    "", // global: matches any repo
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}

	t.Run("memory on suppresses before output and gate", func(t *testing.T) {
		srv := newFakeLLM()
		srv.commentOnFirst = true
		startFakeLLM(t, srv)
		out, errOut, err := runReviewCapturingBoth(t, repo, "json", "--no-filter", "--concurrency", "1", "--memory", "on", "--fail-on", "high")
		if err != nil {
			t.Fatalf("suppressed finding must not trigger the gate: %v\nstderr: %s", err, errOut)
		}
		var got jsonOutput
		if jsonErr := json.Unmarshal([]byte(out), &got); jsonErr != nil {
			t.Fatalf("unmarshal stdout: %v\n%s", jsonErr, out)
		}
		if len(got.Comments) != 0 {
			t.Fatalf("stored false positive must be suppressed, got %d comments:\n%s", len(got.Comments), out)
		}
		if !strings.Contains(errOut, "suppressed") {
			t.Fatalf("postprocess stats must report the suppression:\n%s", errOut)
		}
	})

	t.Run("memory off keeps the comment and the gate fires", func(t *testing.T) {
		srv := newFakeLLM()
		srv.commentOnFirst = true
		startFakeLLM(t, srv)
		out, _, err := runReviewCapturingBoth(t, repo, "json", "--no-filter", "--concurrency", "1", "--memory", "off", "--fail-on", "high")
		if err == nil {
			t.Fatalf("without memory the finding must reach the gate:\n%s", out)
		}
		var got jsonOutput
		if jsonErr := json.Unmarshal([]byte(out), &got); jsonErr != nil {
			t.Fatalf("unmarshal stdout: %v\n%s", jsonErr, out)
		}
		if len(got.Comments) == 0 {
			t.Fatal("memory off must keep the fixture comment")
		}
	})

	t.Run("memory on with different content keeps the comment", func(t *testing.T) {
		// The store only knows "gate fixture finding"; the reworded variant
		// must survive to prove the key is content-derived, not positional.
		srv := newFakeLLM()
		srv.commentOnFirst = true
		srv.commentText = "a completely different finding"
		startFakeLLM(t, srv)
		out, _, err := runReviewCapturingBoth(t, repo, "json", "--no-filter", "--concurrency", "1", "--memory", "on")
		if err != nil {
			t.Fatalf("different content must survive: %v", err)
		}
		var got jsonOutput
		if jsonErr := json.Unmarshal([]byte(out), &got); jsonErr != nil {
			t.Fatalf("unmarshal stdout: %v\n%s", jsonErr, out)
		}
		if len(got.Comments) == 0 {
			t.Fatal("unrelated content must not be suppressed")
		}
	})
}

// TestInstallMemoryStore covers the eval checkout installation path.
func TestInstallMemoryStore(t *testing.T) {
	checkout := t.TempDir()
	source := filepath.Join(t.TempDir(), "memory.json")
	if err := os.WriteFile(source, []byte(`{"schema":"ocr.memory/v1","entries":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := installMemoryStore(checkout, source); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(checkout, ".opencodereview", "memory.json")
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("store not installed: %v", err)
	}
	var file map[string]any
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if file["schema"] != memory.StoreSchema {
		t.Fatalf("schema = %v", file["schema"])
	}

	if err := installMemoryStore(checkout, filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("missing source must error")
	}
}
