// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

// Package eval implements the AACR-Bench evaluation harness. It intentionally
// lives outside the agent/reviewtask/llmloop packages: evaluation drives the
// existing CLI through a subprocess instead of re-assembling the review stack.
package eval

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// DatasetName is the stable name written into eval reports.
	DatasetName = "aacr-bench"

	aacrV1Records = 2145
	aacrV2Records = 944
)

var prURLPattern = regexp.MustCompile(`^https?://github\.com/([^/]+)/([^/]+)/pull/(\d+)`)

// Record is one row of the frozen AACR-Bench JSON. Each row is a review
// comment, not a pull request; Group turns rows into review instances.
type Record struct {
	ProjectMainLanguage string `json:"project_main_language"`
	PRURL               string `json:"pr_url"`
	PRSourceCommit      string `json:"pr_source_commit"`
	PRTargetCommit      string `json:"pr_target_commit"`
	PRChangeLineCount   int    `json:"pr_change_line_count"`
	PRCategory          string `json:"pr_category"`
	IsAIComment         bool   `json:"is_ai_comment"`
	Note                string `json:"note"`
	Path                string `json:"path"`
	Side                string `json:"side"`
	SourceModel         string `json:"source_model"`
	FromLine            int    `json:"from_line"`
	ToLine              int    `json:"to_line"`
	Category            string `json:"category"`
	Context             string `json:"context"`
	Label               int    `json:"label"`
}

// ReferenceComment is one expert-verified ground-truth comment in the
// normalized eval model. Lines are a closed [StartLine, EndLine] interval.
type ReferenceComment struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Side      string `json:"side,omitempty"`
	Category  string `json:"category,omitempty"`
}

// Instance is one pull request worth of ground truth. All reference comments
// share the same repository and base/head commits.
type Instance struct {
	ID           string             `json:"instance_id"`
	Repo         string             `json:"repo"`
	PRURL        string             `json:"pr_url"`
	PRNumber     int                `json:"pr_number"`
	BaseCommit   string             `json:"base_commit"`
	HeadCommit   string             `json:"head_commit"`
	Language     string             `json:"language"`
	ChangeLines  int                `json:"change_lines,omitempty"`
	PRCategory   string             `json:"pr_category,omitempty"`
	SnapshotName string             `json:"snapshot_name"`
	Comments     []ReferenceComment `json:"reference_comments"`
}

// Dataset is a loaded, grouped AACR-Bench release.
type Dataset struct {
	Name      string
	Version   string
	Path      string
	SHA256    string
	FrozenAt  time.Time
	Instances []Instance
}

// LoadOptions controls normalization and deterministic selection. The zero
// value keeps every label and every repository.
type LoadOptions struct {
	PositiveOnly bool
	// NegativeOnly keeps label=0 records only (AACR expert-rejected comments).
	// Mutually exclusive with PositiveOnly; PositiveOnly wins if both are set.
	NegativeOnly bool
	Repos        []string
	Limit        int
}

// Load reads an AACR-Bench JSON array (HuggingFace releases) or JSONL file,
// validates every record, groups comments by PR, and applies the selection.
func Load(path string, opts LoadOptions) (*Dataset, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read AACR dataset: %w", err)
	}
	records, err := decodeRecords(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if len(records) == 0 {
		return nil, fmt.Errorf("%s: dataset is empty", filepath.Base(path))
	}

	instances, err := groupRecords(records, opts)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if len(instances) == 0 {
		return nil, fmt.Errorf("%s: no instances matched the selection", filepath.Base(path))
	}

	info, statErr := os.Stat(path)
	var frozenAt time.Time
	if statErr == nil {
		frozenAt = info.ModTime().UTC()
	}
	sum := sha256.Sum256(data)

	return &Dataset{
		Name:      DatasetName,
		Version:   inferVersion(path, len(records)),
		Path:      path,
		SHA256:    hex.EncodeToString(sum[:]),
		FrozenAt:  frozenAt,
		Instances: instances,
	}, nil
}

func inferVersion(path string, recordCount int) string {
	lower := strings.ToLower(filepath.ToSlash(path))
	for _, version := range []string{"v2", "v1"} {
		if strings.Contains(lower, "/"+version+"/") || strings.Contains(filepath.Base(lower), version) {
			return version
		}
	}
	switch recordCount {
	case aacrV2Records:
		return "v2"
	case aacrV1Records:
		return "v1"
	default:
		return "unknown"
	}
}

func decodeRecords(data []byte) ([]Record, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty dataset")
	}
	if trimmed[0] == '[' {
		var records []Record
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&records); err != nil {
			return nil, fmt.Errorf("decode JSON array: %w", err)
		}
		return records, nil
	}

	var records []Record
	lines := strings.Split(string(trimmed), "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var record Record
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&record); err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		records = append(records, record)
	}
	return records, nil
}

func groupRecords(records []Record, opts LoadOptions) ([]Instance, error) {
	repoFilter := make(map[string]struct{}, len(opts.Repos))
	for _, repo := range opts.Repos {
		repo = strings.ToLower(strings.TrimSpace(repo))
		if repo != "" {
			repoFilter[repo] = struct{}{}
		}
	}

	byPR := make(map[string]*Instance)
	order := make([]string, 0, len(records))
	seenIDs := make(map[string]string)
	for i, record := range records {
		where := fmt.Sprintf("record %d", i+1)
		if record.Label != 0 && record.Label != 1 {
			return nil, fmt.Errorf("%s: label must be 0 or 1, got %d", where, record.Label)
		}
		if opts.PositiveOnly && record.Label != 1 {
			continue
		}
		if opts.NegativeOnly && !opts.PositiveOnly && record.Label != 0 {
			continue
		}

		repo, prNumber, err := parsePRURL(record.PRURL)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
		if len(repoFilter) > 0 {
			if _, ok := repoFilter[strings.ToLower(repo)]; !ok {
				continue
			}
		}
		if strings.TrimSpace(record.PRSourceCommit) == "" || strings.TrimSpace(record.PRTargetCommit) == "" {
			return nil, fmt.Errorf("%s: pr_source_commit and pr_target_commit are required", where)
		}
		if strings.TrimSpace(record.Path) == "" {
			return nil, fmt.Errorf("%s: path is required", where)
		}
		if strings.TrimSpace(record.Note) == "" {
			return nil, fmt.Errorf("%s: note is required", where)
		}
		start, end := normalizeLineRange(record.FromLine, record.ToLine)
		if start <= 0 || end <= 0 {
			return nil, fmt.Errorf("%s: from_line/to_line must be positive, got %d/%d", where, record.FromLine, record.ToLine)
		}

		key := record.PRURL + "\x00" + record.PRSourceCommit + "\x00" + record.PRTargetCommit
		instance, ok := byPR[key]
		if !ok {
			id := instanceID(repo, prNumber, record.PRTargetCommit)
			if previous, duplicate := seenIDs[id]; duplicate {
				return nil, fmt.Errorf("%s: duplicate instance id %q (also used by %s)", where, id, previous)
			}
			seenIDs[id] = where
			instance = &Instance{
				ID:           id,
				Repo:         repo,
				PRURL:        record.PRURL,
				PRNumber:     prNumber,
				BaseCommit:   record.PRSourceCommit,
				HeadCommit:   record.PRTargetCommit,
				Language:     record.ProjectMainLanguage,
				ChangeLines:  record.PRChangeLineCount,
				PRCategory:   record.PRCategory,
				SnapshotName: SnapshotName(repo),
				Comments:     make([]ReferenceComment, 0, 4),
			}
			byPR[key] = instance
			order = append(order, key)
		}
		instance.Comments = append(instance.Comments, ReferenceComment{
			Path:      record.Path,
			Content:   record.Note,
			StartLine: start,
			EndLine:   end,
			Side:      record.Side,
			Category:  record.Category,
		})
	}

	instances := make([]Instance, 0, len(order))
	for _, key := range order {
		instance := byPR[key]
		slices.SortFunc(instance.Comments, func(a, b ReferenceComment) int {
			if c := strings.Compare(a.Path, b.Path); c != 0 {
				return c
			}
			if a.StartLine != b.StartLine {
				return a.StartLine - b.StartLine
			}
			return strings.Compare(a.Content, b.Content)
		})
		instances = append(instances, *instance)
	}
	slices.SortFunc(instances, func(a, b Instance) int {
		return strings.Compare(a.ID, b.ID)
	})
	if opts.Limit > 0 && len(instances) > opts.Limit {
		instances = instances[:opts.Limit]
	}
	return instances, nil
}

func parsePRURL(raw string) (repo string, prNumber int, err error) {
	match := prURLPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if match == nil {
		return "", 0, fmt.Errorf("invalid GitHub PR URL %q", raw)
	}
	number, err := strconv.Atoi(match[3])
	if err != nil || number <= 0 {
		return "", 0, fmt.Errorf("invalid PR number in %q", raw)
	}
	return match[1] + "/" + match[2], number, nil
}

func instanceID(repo string, prNumber int, headCommit string) string {
	short := strings.TrimSpace(headCommit)
	if len(short) > 7 {
		short = short[:7]
	}
	return fmt.Sprintf("%s-pr%d@%s", strings.ReplaceAll(repo, "/", "__"), prNumber, short)
}

func normalizeLineRange(from, to int) (int, int) {
	if from <= 0 {
		from = to
	}
	if to <= 0 {
		to = from
	}
	if from > to {
		from, to = to, from
	}
	return from, to
}

// Select narrows the dataset to the given instance IDs (exact match) and
// returns the number of IDs that matched nothing. Unknown IDs are reported
// rather than silently dropped so a typo cannot shrink the run unnoticed.
func (d *Dataset) Select(ids []string) (unknown []string) {
	if len(ids) == 0 {
		return nil
	}
	want := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		want[strings.TrimSpace(id)] = struct{}{}
	}
	kept := make([]Instance, 0, len(want))
	for _, inst := range d.Instances {
		if _, ok := want[inst.ID]; ok {
			kept = append(kept, inst)
			delete(want, inst.ID)
		}
	}
	d.Instances = kept
	for id := range want {
		unknown = append(unknown, id)
	}
	slices.Sort(unknown)
	return unknown
}

// SnapshotName is the AACR-Bench repository archive name for repo.
func SnapshotName(repo string) string {
	return strings.ReplaceAll(strings.TrimSpace(repo), "/", "__") + ".tar.gz"
}
