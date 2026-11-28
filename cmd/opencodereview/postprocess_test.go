// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alibaba/open-code-review/internal/memory"
	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/postprocess"
)

func TestDefaultPostProcessorsIsEmpty(t *testing.T) {
	if got := defaultPostProcessors(); len(got) != 0 {
		t.Fatalf("defaultPostProcessors() len = %d, want 0", len(got))
	}
}

func TestMemoryPostProcessorSuppressesStoredKey(t *testing.T) {
	repo := t.TempDir()
	store, err := memory.Open(memory.DefaultStorePath(repo))
	if err != nil {
		t.Fatal(err)
	}
	target := model.LlmComment{Path: "a.go", Content: "nil map write", StartLine: 1, EndLine: 1, Category: "bug"}
	if err := store.Add(memory.Entry{
		Key:      memory.KeyIssueFingerprintFromComment(target),
		Scope:    repo,
		Category: "bug",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}

	processor, err := memoryPostProcessor(repo)
	if err != nil {
		t.Fatal(err)
	}
	if processor.Name() != "memory" {
		t.Fatalf("Name = %q", processor.Name())
	}

	in := []model.LlmComment{
		target,
		{Path: "b.go", Content: "unrelated", StartLine: 2, EndLine: 2, Category: "performance"},
	}
	out, stats := postprocess.Apply(repo, in, []postprocess.PostProcessor{processor})
	if len(out) != 1 || out[0].Content != "unrelated" {
		t.Fatalf("out = %#v", out)
	}
	if stats.Suppressed != 1 || stats.Reasons["suppressed"] != 1 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestMemoryPostProcessorMissingStoreIsEmpty(t *testing.T) {
	repo := t.TempDir()
	processor, err := memoryPostProcessor(repo)
	if err != nil {
		t.Fatal(err)
	}
	if processor == nil {
		t.Fatal("processor must not be nil for a missing store")
	}
	out, stats := postprocess.Apply(repo, []model.LlmComment{}, []postprocess.PostProcessor{processor})
	if len(out) != 0 || stats.Suppressed != 0 {
		t.Fatalf("empty input must stay empty: %#v / %#v", out, stats)
	}
}

func TestMemoryPostProcessorRejectsCorruptStore(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, ".opencodereview")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := memoryPostProcessor(repo); err == nil {
		t.Fatal("corrupt store must surface an error so the CLI can disable memory loudly")
	}
}
