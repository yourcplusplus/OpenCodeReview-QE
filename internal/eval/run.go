// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/session"
)

// ReviewConfig is the subset of review flags the eval harness forwards to the
// child process. The child resolves its endpoint the same way an interactive
// run does (config file or OCR_LLM_* environment).
type ReviewConfig struct {
	Bin             string
	Provider        string
	Model           string
	Effort          string
	Concurrency     int
	TimeoutMinutes  int
	MaxTools        int
	MaxTokensBudget int
	NoFilter        bool
	// Memory is forwarded to the child as --memory (off|on). With on, the
	// child suppresses key issues recorded in the checkout's
	// .opencodereview/memory.json (see EvalOptions for how eval installs one).
	Memory          string
	InstanceTimeout time.Duration
	Env             []string
	ExtraArgs       []string
}

// ReviewRun is the normalized outcome of one child review process.
type ReviewRun struct {
	InstanceID        string  `json:"instance_id"`
	Repo              string  `json:"repo"`
	PRNumber          int     `json:"pr_number"`
	Language          string  `json:"language,omitempty"`
	BaseCommit        string  `json:"base_commit"`
	HeadCommit        string  `json:"head_commit"`
	SchemaVersion     string  `json:"schema_version,omitempty"`
	Status            string  `json:"status"`
	ReviewStatus      string  `json:"review_status,omitempty"`
	ExitCode          int     `json:"exit_code"`
	DurationSeconds   float64 `json:"duration_seconds"`
	Comments          int     `json:"comments"`
	ReferenceComments int     `json:"reference_comments"`
	InputTokens       int64   `json:"input_tokens"`
	OutputTokens      int64   `json:"output_tokens"`
	TotalTokens       int64   `json:"total_tokens"`
	ElapsedSeconds    float64 `json:"elapsed_seconds"`
	Model             string  `json:"model,omitempty"`
	Error             string  `json:"error,omitempty"`
	Stderr            string  `json:"stderr,omitempty"`

	// Coverage counts come from the child's run manifest; zero when the
	// child did not publish one.
	CoverageSelected  int `json:"coverage_selected,omitempty"`
	CoverageCompleted int `json:"coverage_completed,omitempty"`
	CoverageFailed    int `json:"coverage_failed,omitempty"`
	CoverageExcluded  int `json:"coverage_excluded,omitempty"`
	// UnreviewableReferences counts ground-truth comments that point at files
	// the review pipeline excluded (lockfiles, unsupported extensions, secret
	// paths, ...). They can never be matched and must not silently depress
	// recall, so the report separates them out.
	UnreviewableReferences int `json:"unreviewable_references,omitempty"`
	// PostProcess is the child's post-processing outcome parsed from its
	// diagnostics (memory suppression channels, dedup) — persisted so ablation
	// reports are self-contained without stderr scraping.
	PostProcess *PostProcessStats `json:"postprocess,omitempty"`

	// Predictions are embedded so the report is self-contained: when the
	// matching policy evolves, scores can be recomputed offline from the
	// frozen report instead of re-spending LLM tokens.
	Predictions []model.LlmComment `json:"predictions,omitempty"`
}

// Run statuses.
const (
	StatusOK          = "ok"
	StatusFailed      = "review_failed"
	StatusTimeout     = "timeout"
	StatusParseError  = "parse_error"
	StatusPrepareFail = "prepare_error"
)

// Runner executes `ocr review` as a child process.
type Runner struct {
	Config ReviewConfig
}

// Run reviews one prepared checkout. Per-instance review failures are returned
// in ReviewRun.Status; only harness-level failures (start error or caller
// cancellation) are returned as errors.
func (r *Runner) Run(ctx context.Context, repoDir string, inst Instance) (ReviewRun, error) {
	run := ReviewRun{
		InstanceID:        inst.ID,
		Repo:              inst.Repo,
		PRNumber:          inst.PRNumber,
		Language:          inst.Language,
		BaseCommit:        inst.BaseCommit,
		HeadCommit:        inst.HeadCommit,
		Status:            StatusFailed,
		ExitCode:          -1,
		ReferenceComments: len(inst.Comments),
	}
	bin := strings.TrimSpace(r.Config.Bin)
	if bin == "" {
		return run, fmt.Errorf("review binary is empty")
	}

	runCtx := ctx
	if r.Config.InstanceTimeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, r.Config.InstanceTimeout)
		defer cancel()
	}

	args := r.reviewArgs(repoDir, inst)
	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Dir = repoDir
	cmd.Env = append(cmd.Environ(), r.Config.Env...)
	var stdout bytes.Buffer
	tail := &tailBuffer{limit: 8 << 10}
	cmd.Stdout = &stdout
	cmd.Stderr = tail

	start := time.Now()
	waitErr := cmd.Run()
	run.DurationSeconds = roundSeconds(time.Since(start))
	run.ElapsedSeconds = run.DurationSeconds

	if runCtx.Err() != nil {
		if ctx.Err() != nil {
			return run, ctx.Err()
		}
		run.Status = StatusTimeout
		run.Error = fmt.Sprintf("review timed out after %s", r.Config.InstanceTimeout)
		run.Stderr = tail.String()
		return run, nil
	}
	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) {
		return run, fmt.Errorf("run review: %w", waitErr)
	}
	if exitErr != nil {
		run.ExitCode = exitErr.ExitCode()
	} else {
		run.ExitCode = 0
	}

	payload, parseErr := parseReviewOutput(stdout.Bytes())
	if parseErr != nil {
		run.Status = StatusParseError
		run.Error = parseErr.Error()
		run.Stderr = tail.String()
		if run.ExitCode != 0 {
			run.Status = StatusFailed
			run.Error = fmt.Sprintf("review exited with code %d; %s", run.ExitCode, parseErr)
		}
		return run, nil
	}

	run.SchemaVersion = payload.SchemaVersion
	run.Model = payload.LLM.Model
	if payload.Summary != nil {
		run.InputTokens = payload.Summary.InputTokens
		run.OutputTokens = payload.Summary.OutputTokens
		run.TotalTokens = payload.Summary.TotalTokens
		if run.TotalTokens == 0 {
			run.TotalTokens = run.InputTokens + run.OutputTokens
		}
		run.ElapsedSeconds = parseElapsed(payload.Summary.Elapsed, run.DurationSeconds)
	} else {
		run.ElapsedSeconds = run.DurationSeconds
	}
	run.Predictions = payload.Comments
	run.Comments = len(payload.Comments)
	run.ReviewStatus = payload.Status
	run.PostProcess = parsePostProcessStats(tail.String())
	if payload.Manifest != nil {
		coverage := payload.Manifest.Coverage
		run.CoverageSelected = len(coverage.Selected)
		run.CoverageCompleted = len(coverage.Completed)
		run.CoverageFailed = len(coverage.Failed)
		run.CoverageExcluded = len(coverage.Excluded)
		run.UnreviewableReferences = countUnreviewable(inst, excludedPaths(coverage))
	}

	switch {
	case run.ExitCode != 0:
		run.Status = StatusFailed
		run.Error = fmt.Sprintf("review exited with code %d", run.ExitCode)
	case payload.Status == "failed":
		// A failed manifest normally exits non-zero; keep the explicit guard so
		// an unexpected exit-0 failure still cannot be reported as a clean run.
		run.Status = StatusFailed
		run.Error = fmt.Sprintf("review status %q", payload.Status)
	default:
		// status is the manifest terminal state (complete, partial, skipped) or
		// success when no manifest was written. Exit code is the operational
		// signal; a budget-only partial review is still a usable evaluation run.
		run.Status = StatusOK
	}
	run.Stderr = tail.String()
	return run, nil
}

func (r *Runner) reviewArgs(repoDir string, inst Instance) []string {
	args := []string{
		"review",
		"--repo", repoDir,
		"--from", inst.BaseCommit,
		"--to", inst.HeadCommit,
		"--format", "json",
		"--audience", "agent",
	}
	if r.Config.Concurrency > 0 {
		args = append(args, "--concurrency", strconv.Itoa(r.Config.Concurrency))
	}
	if r.Config.TimeoutMinutes >= 0 {
		args = append(args, "--timeout", strconv.Itoa(r.Config.TimeoutMinutes))
	}
	if r.Config.MaxTools > 0 {
		args = append(args, "--max-tools", strconv.Itoa(r.Config.MaxTools))
	}
	if r.Config.MaxTokensBudget > 0 {
		args = append(args, "--max-tokens-budget", strconv.Itoa(r.Config.MaxTokensBudget))
	}
	if r.Config.Provider != "" {
		args = append(args, "--provider", r.Config.Provider)
	}
	if r.Config.Model != "" {
		args = append(args, "--model", r.Config.Model)
	}
	if r.Config.Effort != "" {
		args = append(args, "--effort", r.Config.Effort)
	}
	if r.Config.NoFilter {
		args = append(args, "--no-filter")
	}
	if r.Config.Memory == "on" {
		args = append(args, "--memory", "on")
	}
	args = append(args, r.Config.ExtraArgs...)
	return args
}

type reviewPayload struct {
	SchemaVersion string               `json:"schema_version"`
	Status        string               `json:"status"`
	LLM           reviewLLM            `json:"llm"`
	Summary       *reviewSummary       `json:"summary"`
	Comments      []model.LlmComment   `json:"comments"`
	Manifest      *session.RunManifest `json:"manifest,omitempty"`
}

type reviewLLM struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

type reviewSummary struct {
	FilesReviewed int64  `json:"files_reviewed"`
	Comments      int64  `json:"comments"`
	TotalTokens   int64  `json:"total_tokens"`
	InputTokens   int64  `json:"input_tokens"`
	OutputTokens  int64  `json:"output_tokens"`
	Elapsed       string `json:"elapsed"`
}

// PostProcessStats mirrors the child's [ocr] postprocess diagnostics.
type PostProcessStats struct {
	Suppressed int            `json:"suppressed"`
	ByReason   map[string]int `json:"by_reason"`
}

// parsePostProcessStats reads the postprocess block from child stderr:
//
//	[ocr] postprocess: suppressed 5 comment(s)
//	[ocr] postprocess:   suppressed: 2
//	[ocr] postprocess:   suppressed_location: 3
//
// Returns nil when the child printed no suppression block (empty chain).
func parsePostProcessStats(stderr string) *PostProcessStats {
	total := -1
	byReason := map[string]int{}
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimSpace(line)
		if trimmedBody, isTotal := strings.CutPrefix(line, "[ocr] postprocess: suppressed "); isTotal {
			if n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(trimmedBody), " comment(s)")); err == nil {
				total = n
			}
			continue
		}
		if rest, ok := strings.CutPrefix(line, "[ocr] postprocess:"); ok {
			rest = strings.TrimSpace(rest)
			if reason, num, found := strings.Cut(rest, ": "); found {
				if n, err := strconv.Atoi(strings.TrimSpace(num)); err == nil {
					byReason[strings.TrimSpace(reason)] = n
				}
			}
		}
	}
	if total < 0 {
		return nil
	}
	return &PostProcessStats{Suppressed: total, ByReason: byReason}
}

// excludedPaths flattens the manifest's excluded set into a lookup of the
// paths the review pipeline refused to dispatch.
func excludedPaths(coverage session.Coverage) map[string]struct{} {
	paths := make(map[string]struct{}, len(coverage.Excluded))
	for _, item := range coverage.Excluded {
		if item.Path != "" {
			paths[item.Path] = struct{}{}
		}
	}
	return paths
}

// countUnreviewable counts reference comments aimed at excluded files. Old
// and new paths both matter: a reference pointing at a deleted side of an
// excluded file is equally unmatchable.
func countUnreviewable(inst Instance, excluded map[string]struct{}) int {
	if len(excluded) == 0 {
		return 0
	}
	count := 0
	for _, ref := range inst.Comments {
		if _, ok := excluded[ref.Path]; ok {
			count++
		}
	}
	return count
}

func parseReviewOutput(data []byte) (reviewPayload, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return reviewPayload{}, fmt.Errorf("review produced no JSON output")
	}
	var payload reviewPayload
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&payload); err != nil {
		return reviewPayload{}, fmt.Errorf("decode review JSON: %w", err)
	}
	return payload, nil
}

func parseElapsed(raw string, fallback float64) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	duration, err := time.ParseDuration(raw)
	if err != nil {
		return fallback
	}
	return roundSeconds(duration)
}

func roundSeconds(duration time.Duration) float64 {
	return float64(duration.Round(10*time.Millisecond)) / float64(time.Second)
}

// tailBuffer keeps the last limit bytes written to it.
type tailBuffer struct {
	limit int
	data  []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	b.data = append(b.data, p...)
	if len(b.data) > b.limit {
		b.data = b.data[len(b.data)-b.limit:]
	}
	return n, nil
}

func (b *tailBuffer) String() string {
	if b == nil {
		return ""
	}
	return strings.TrimSpace(string(b.data))
}

// ReportConfig is the non-secret run configuration recorded in the metrics
// document.
type ReportConfig struct {
	Model           string `json:"model"`
	Provider        string `json:"provider,omitempty"`
	Effort          string `json:"effort"`
	Memory          string `json:"memory"`
	Filter          bool   `json:"filter"`
	Concurrency     int    `json:"concurrency"`
	TimeoutMinutes  int    `json:"timeout_minutes"`
	MaxTools        int    `json:"max_tools,omitempty"`
	MaxTokensBudget int    `json:"max_tokens_budget,omitempty"`
}

// Score is the per-language/per-category breakdown entry.
type Score struct {
	Precision   float64 `json:"precision"`
	Recall      float64 `json:"recall"`
	F1          float64 `json:"f1"`
	Predictions int     `json:"predictions"`
	References  int     `json:"references"`
	Matched     int     `json:"matched"`
}

// Metrics is the stable `ocr.eval/v1` metrics object.
type Metrics struct {
	Precision    float64          `json:"precision"`
	Recall       float64          `json:"recall"`
	F1           float64          `json:"f1"`
	ByLanguage   map[string]Score `json:"by_language"`
	ByCategory   map[string]Score `json:"by_category"`
	Predictions  int              `json:"predictions"`
	References   int              `json:"references"`
	Matched      int              `json:"matched"`
	TokensPerPR  float64          `json:"tokens_per_pr"`
	P50Seconds   float64          `json:"p50_seconds"`
	P95Seconds   float64          `json:"p95_seconds"`
	CostPerPRUSD float64          `json:"cost_per_pr_usd"`
	// Coverage aggregates the child manifests: completed / selected over runs
	// that published one. Separate from recall: a file never dispatched is an
	// operational gap, not a model miss.
	Coverage float64 `json:"coverage"`
	// UnreviewableReferences sums per-run ground-truth comments that pointed
	// at excluded files; they are reported so recall can be read both ways.
	UnreviewableReferences int `json:"unreviewable_references"`
	// LineDistance splits matched pairs by how far the prediction's start
	// line sat from the reference interval: exact (0) vs within the ±3
	// tolerance, a direct read on the "location drift" the upstream team
	// calls out for generic agents.
	LineDistance LineDistance `json:"line_distance"`
	Scored       bool         `json:"scored"`
}

// LineDistance is the location-drift breakdown of accepted matches.
type LineDistance struct {
	Exact   int `json:"exact"`
	Within3 int `json:"within_3"`
}

// Failures is the failure taxonomy emitted alongside the scores.
type Failures struct {
	Mislocated    int `json:"mislocated"`
	WrongCategory int `json:"wrong_category"`
	Missed        int `json:"missed"`
	FalsePositive int `json:"false_positive"`
	// Unreviewable is the count of references that could never match because
	// their file was excluded by the pipeline (lockfiles, unsupported ext,
	// secret paths). It is a coverage fact, not a model failure.
	Unreviewable int `json:"unreviewable"`
}

type datasetReport struct {
	Name     string `json:"name"`
	Version  string `json:"version,omitempty"`
	Subset   int    `json:"subset"`
	FrozenAt string `json:"frozen_at,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
}

// Report is the `ocr.eval/v1` metrics document.
type Report struct {
	Schema       string        `json:"schema"`
	Dataset      datasetReport `json:"dataset"`
	Config       ReportConfig  `json:"config"`
	Metrics      Metrics       `json:"metrics"`
	Failures     Failures      `json:"failures"`
	Runs         []ReviewRun   `json:"runs"`
	NegativeEcho *NegativeEcho `json:"negative_echo,omitempty"`
	// Verify is set only by an offline verification replay (ocr eval verify).
	Verify *VerifyReplayStats `json:"verify,omitempty"`
}

// BuildReport aggregates child runs into the stable metrics document.
func BuildReport(dataset *Dataset, cfg ReportConfig, runs []ReviewRun) Report {
	report := Report{
		Schema: "ocr.eval/v1",
		Dataset: datasetReport{
			Name:   DatasetName,
			Subset: len(runs),
		},
		Config: cfg,
		Metrics: Metrics{
			ByLanguage: map[string]Score{},
			ByCategory: map[string]Score{},
		},
		Failures: Failures{},
		Runs:     runs,
	}
	if dataset != nil {
		report.Dataset.Version = dataset.Version
		report.Dataset.FrozenAt = formatTime(dataset.FrozenAt)
		report.Dataset.SHA256 = dataset.SHA256
		if report.Dataset.Subset == 0 {
			report.Dataset.Subset = len(dataset.Instances)
		}
	}
	if report.Config.Memory == "" {
		report.Config.Memory = "off"
	}
	if report.Config.Model == "" {
		for _, run := range runs {
			if run.Model != "" {
				report.Config.Model = run.Model
				break
			}
		}
	}

	var (
		tokens         int64
		elapsed        []float64
		selectedTotal  int
		completedTotal int
		unreviewable   int
	)
	for _, run := range runs {
		tokens += run.TotalTokens
		elapsed = append(elapsed, run.ElapsedSeconds)
		selectedTotal += run.CoverageSelected
		completedTotal += run.CoverageCompleted
		unreviewable += run.UnreviewableReferences
	}
	if selectedTotal > 0 {
		report.Metrics.Coverage = roundFloat(float64(completedTotal)/float64(selectedTotal), 4)
	}
	report.Metrics.UnreviewableReferences = unreviewable
	if len(runs) > 0 {
		report.Metrics.TokensPerPR = roundFloat(float64(tokens)/float64(len(runs)), 2)
	}
	report.Metrics.P50Seconds = percentile(elapsed, 0.50)
	report.Metrics.P95Seconds = percentile(elapsed, 0.95)
	report.Failures = applyScores(&report.Metrics, dataset, runs)
	// applyScores rebuilds the taxonomy from matching; the coverage fact is
	// run-derived, so it is layered on top afterwards rather than inside it.
	report.Failures.Unreviewable = unreviewable
	return report
}

// OutputPath resolves the write target for a rescored report: an explicit
// path wins; "-" keeps stdout. An empty target (report originally written to
// stdout) also stays on stdout so a piped rescore round-trips.
func (r Report) OutputPath(configured string) string {
	if configured != "" && configured != "-" {
		return configured
	}
	return "-"
}

func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[len(sorted)-1]
	}
	position := p * float64(len(sorted)-1)
	lower := int(position)
	upper := lower + 1
	if upper >= len(sorted) {
		return sorted[lower]
	}
	fraction := position - float64(lower)
	return roundFloat(sorted[lower]*(1-fraction)+sorted[upper]*fraction, 3)
}

func roundFloat(value float64, places int) float64 {
	pow := 1.0
	for range places {
		pow *= 10
	}
	return float64(int(value*pow+0.5)) / pow
}

func formatTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}
