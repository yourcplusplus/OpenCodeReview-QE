// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeDataset(t *testing.T, name string, records any) string {
	t.Helper()
	data, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func sampleRecord(prURL, source, target, path, note string, from, to, label int) Record {
	return Record{
		ProjectMainLanguage: "Go",
		PRURL:               prURL,
		PRSourceCommit:      source,
		PRTargetCommit:      target,
		PRChangeLineCount:   42,
		PRCategory:          "Code Defect",
		Note:                note,
		Path:                path,
		Side:                "right",
		FromLine:            from,
		ToLine:              to,
		Category:            "Code Defect",
		Context:             "Diff Level",
		Label:               label,
	}
}

func TestLoadGroupsAndNormalizes(t *testing.T) {
	records := []Record{
		sampleRecord("https://github.com/acme/app/pull/7", "base1", "head1", "b.go", "second", 20, 22, 1),
		sampleRecord("https://github.com/acme/app/pull/7", "base1", "head1", "a.go", "first", 30, 10, 1),
		sampleRecord("https://github.com/acme/app/pull/8", "base2", "head2", "c.go", "other", 5, 5, 1),
	}
	path := writeDataset(t, "v2.json", records)

	dataset, err := Load(path, LoadOptions{PositiveOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if dataset.Name != DatasetName || dataset.Version != "v2" {
		t.Fatalf("dataset metadata = %#v", dataset)
	}
	if len(dataset.Instances) != 2 {
		t.Fatalf("instances = %d, want 2", len(dataset.Instances))
	}
	first := dataset.Instances[0]
	if first.ID != "acme__app-pr7@head1" || first.Repo != "acme/app" || first.SnapshotName != "acme__app.tar.gz" {
		t.Fatalf("instance identity = %#v", first)
	}
	if len(first.Comments) != 2 {
		t.Fatalf("comments = %d, want 2", len(first.Comments))
	}
	if first.Comments[0].Path != "a.go" || first.Comments[0].StartLine != 10 || first.Comments[0].EndLine != 30 {
		t.Fatalf("line normalization/sort failed: %#v", first.Comments[0])
	}
	if dataset.SHA256 == "" || dataset.FrozenAt.IsZero() {
		t.Fatalf("dataset provenance missing: sha=%q frozen=%v", dataset.SHA256, dataset.FrozenAt)
	}
}

func TestLoadFiltersAndLimits(t *testing.T) {
	records := []Record{
		sampleRecord("https://github.com/acme/app/pull/7", "base1", "head1", "a.go", "first", 1, 1, 1),
		sampleRecord("https://github.com/acme/app/pull/8", "base2", "head2", "b.go", "negative", 2, 2, 0),
		sampleRecord("https://github.com/other/tool/pull/9", "base3", "head3", "c.go", "third", 3, 3, 1),
	}
	path := writeDataset(t, "v1.json", records)

	all, err := Load(path, LoadOptions{PositiveOnly: true, Repos: []string{"ACME/APP"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Instances) != 1 || all.Instances[0].ID != "acme__app-pr7@head1" {
		t.Fatalf("filter result = %#v", all.Instances)
	}

	limited, err := Load(path, LoadOptions{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(limited.Instances) != 1 {
		t.Fatalf("limit result = %d, want 1", len(limited.Instances))
	}
	if limited.Instances[0].ID != "acme__app-pr7@head1" {
		t.Fatalf("limit picked %q, want deterministic first id", limited.Instances[0].ID)
	}
}

func TestLoadJSONL(t *testing.T) {
	records := []Record{
		sampleRecord("https://github.com/acme/app/pull/7", "base1", "head1", "a.go", "first", 1, 1, 1),
		sampleRecord("https://github.com/acme/app/pull/8", "base2", "head2", "b.go", "second", 2, 2, 1),
	}
	var lines []byte
	for _, record := range records {
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, data...)
		lines = append(lines, '\n')
	}
	path := filepath.Join(t.TempDir(), "samples.jsonl")
	if err := os.WriteFile(path, lines, 0o600); err != nil {
		t.Fatal(err)
	}

	dataset, err := Load(path, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(dataset.Instances) != 2 {
		t.Fatalf("instances = %d, want 2", len(dataset.Instances))
	}
}

func TestLoadRejectsInvalidRecords(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Record)
	}{
		{"bad label", func(r *Record) { r.Label = 2 }},
		{"bad url", func(r *Record) { r.PRURL = "https://example.com/x" }},
		{"empty source", func(r *Record) { r.PRSourceCommit = "" }},
		{"empty path", func(r *Record) { r.Path = " " }},
		{"empty note", func(r *Record) { r.Note = "" }},
		{"bad line", func(r *Record) { r.FromLine, r.ToLine = 0, 0 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			record := sampleRecord("https://github.com/acme/app/pull/7", "base", "head", "a.go", "note", 1, 1, 1)
			tt.mutate(&record)
			path := writeDataset(t, "v2.json", []Record{record})
			if _, err := Load(path, LoadOptions{}); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestSnapshotName(t *testing.T) {
	if got := SnapshotName("owner/repo"); got != "owner__repo.tar.gz" {
		t.Fatalf("SnapshotName = %q", got)
	}
}

func TestDatasetSelect(t *testing.T) {
	records := []Record{
		sampleRecord("https://github.com/acme/app/pull/1", "b1", "h1", "a.go", "one", 1, 1, 1),
		sampleRecord("https://github.com/acme/app/pull/2", "b2", "h2", "b.go", "two", 2, 2, 1),
		sampleRecord("https://github.com/acme/app/pull/3", "b3", "h3", "c.go", "three", 3, 3, 1),
	}
	path := writeDataset(t, "v2.json", records)
	dataset, err := Load(path, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}

	unknown := dataset.Select([]string{"acme__app-pr1@h1", "acme__app-pr3@h3", "acme__app-pr9@zzz"})
	if len(unknown) != 1 || unknown[0] != "acme__app-pr9@zzz" {
		t.Fatalf("unknown = %#v", unknown)
	}
	if len(dataset.Instances) != 2 {
		t.Fatalf("instances = %d, want 2", len(dataset.Instances))
	}
	if dataset.Instances[0].ID != "acme__app-pr1@h1" || dataset.Instances[1].ID != "acme__app-pr3@h3" {
		t.Fatalf("selection wrong: %#v", dataset.Instances)
	}
}
