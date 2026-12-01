// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/session"
)

// TraceRun is the execution profile of one review session, reconstructed from
// its JSONL trace. It answers the questions a quality report cannot: where the
// tokens went, which tool calls failed, and why coverage was lost.
type TraceRun struct {
	SessionPath    string           `json:"session_path"`
	SessionID      string           `json:"session_id"`
	InstanceID     string           `json:"instance_id,omitempty"` // filled by JoinTraceReport
	Repo           string           `json:"repo,omitempty"`
	BaseCommit     string           `json:"base_commit,omitempty"`
	HeadCommit     string           `json:"head_commit,omitempty"`
	Model          string           `json:"model,omitempty"`
	StartedAt      time.Time        `json:"started_at,omitempty"`
	TerminalState  string           `json:"terminal_state,omitempty"`
	ElapsedSeconds float64          `json:"elapsed_seconds"`
	Tokens         int64            `json:"tokens"` // prompt + completion, matching the eval report
	Groups         []TraceGroup     `json:"groups,omitempty"`
	ToolCalls      int              `json:"tool_calls"`
	ToolFailures   int              `json:"tool_failures"`
	ToolFailuresBy map[string]int   `json:"tool_failures_by_tool,omitempty"`
	TaskRetries    int              `json:"task_retries"`
	LLMErrors      int              `json:"llm_errors"`
	Coverage       TraceRunCoverage `json:"coverage"`
}

// TraceGroup is one subtask's token spend. Paths are the group's file list as
// recorded on its LLM responses (a bundle reports several paths).
type TraceGroup struct {
	Paths  []string `json:"paths"`
	Tokens int64    `json:"tokens"`
}

// TraceRunCoverage mirrors the manifest coverage counts plus the failure
// classification, which is the part that explains a partial run.
type TraceRunCoverage struct {
	Selected      int            `json:"selected"`
	Completed     int            `json:"completed"`
	Failed        int            `json:"failed"`
	FailedByClass map[string]int `json:"failed_by_class,omitempty"`
	FailedPaths   []string       `json:"failed_paths,omitempty"`
}

// TraceSummary aggregates a set of runs.
type TraceSummary struct {
	Runs          int            `json:"runs"`
	Complete      int            `json:"complete"`
	Partial       int            `json:"partial"`
	Failed        int            `json:"failed"`
	Selected      int            `json:"selected"`
	Completed     int            `json:"completed"`
	FailedItems   int            `json:"failed_items"`
	Coverage      float64        `json:"coverage"`
	Tokens        int64          `json:"tokens"`
	ToolCalls     int            `json:"tool_calls"`
	ToolFailures  int            `json:"tool_failures"`
	TaskRetries   int            `json:"task_retries"`
	LLMErrors     int            `json:"llm_errors"`
	FailedByClass map[string]int `json:"failed_by_class,omitempty"`
}

// TraceReport is the CLI document: summary plus per-run detail.
type TraceReport struct {
	Schema  string       `json:"schema"`
	Summary TraceSummary `json:"summary"`
	Runs    []TraceRun   `json:"runs"`
}

// sessionRecord is the superset of the JSONL record fields the analyzer reads.
// The session writer emits heterogeneous records keyed by "type"; decoding into
// a superset keeps the parser tolerant of new record types.
type sessionRecord struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	FilePath  string    `json:"filePath"`
	Model     string    `json:"model"`
	DiffFrom  string    `json:"diffFrom"`
	DiffTo    string    `json:"diffTo"`
	ToolName  string    `json:"tool_name"`
	OK        *bool     `json:"ok"`
	Result    string    `json:"result"`
	Error     string    `json:"error"`
	Usage     *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
	DurationSeconds float64              `json:"duration_seconds"`
	LLMFailures     int64                `json:"llm_failures"`
	RunManifest     *session.RunManifest `json:"run_manifest"`
}

// ParseSessionFile reconstructs one run's execution profile from its JSONL
// trace. A missing session_end (a crashed run) still yields the partial
// profile rather than an error; only an unreadable file or malformed first
// record fails.
func ParseSessionFile(path string) (TraceRun, error) {
	file, err := os.Open(path)
	if err != nil {
		return TraceRun{}, err
	}
	defer file.Close()

	run := TraceRun{SessionPath: path}
	groupTokens := map[string]int64{}
	var sawStart bool

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var rec sessionRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			// A torn trailing line must not discard the rest of the trace.
			continue
		}
		switch rec.Type {
		case "session_start":
			sawStart = true
			run.StartedAt = rec.Timestamp
			run.Model = rec.Model
			run.BaseCommit = rec.DiffFrom
			run.HeadCommit = rec.DiffTo
			run.SessionID = sessionIDFromPath(path)
		case "session_end":
			run.ElapsedSeconds = rec.DurationSeconds
			run.LLMErrors += int(rec.LLMFailures)
			applyManifest(&run, rec.RunManifest)
		case "llm_response":
			if rec.Usage != nil {
				tokens := rec.Usage.PromptTokens + rec.Usage.CompletionTokens
				run.Tokens += tokens
				group := rec.FilePath
				if group != "" && !strings.HasPrefix(group, "__") {
					groupTokens[group] += tokens
				}
			}
		case "tool_call":
			run.ToolCalls++
			if rec.OK != nil && !*rec.OK {
				run.ToolFailures++
				if run.ToolFailuresBy == nil {
					run.ToolFailuresBy = map[string]int{}
				}
				run.ToolFailuresBy[rec.ToolName]++
			}
		case "review_item_failed":
			run.TaskRetries++
		case "llm_error":
			run.LLMErrors++
		}
	}
	if err := scanner.Err(); err != nil {
		return TraceRun{}, fmt.Errorf("scan %s: %w", path, err)
	}
	if !sawStart {
		return TraceRun{}, fmt.Errorf("%s: no session_start record", path)
	}

	groups := make([]TraceGroup, 0, len(groupTokens))
	for paths, tokens := range groupTokens {
		groups = append(groups, TraceGroup{Paths: strings.Split(paths, ","), Tokens: tokens})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Tokens == groups[j].Tokens {
			return strings.Join(groups[i].Paths, ",") < strings.Join(groups[j].Paths, ",")
		}
		return groups[i].Tokens > groups[j].Tokens
	})
	run.Groups = groups
	return run, nil
}

func applyManifest(run *TraceRun, manifest *session.RunManifest) {
	if manifest == nil {
		return
	}
	run.TerminalState = string(manifest.TerminalState)
	if manifest.Input.ResolvedBase != "" {
		run.BaseCommit = manifest.Input.ResolvedBase
	}
	if manifest.Input.ResolvedHead != "" {
		run.HeadCommit = manifest.Input.ResolvedHead
	}
	run.Coverage.Selected = len(manifest.Coverage.Selected)
	run.Coverage.Completed = len(manifest.Coverage.Completed)
	run.Coverage.Failed = len(manifest.Coverage.Failed)
	for _, item := range manifest.Coverage.Failed {
		if run.Coverage.FailedByClass == nil {
			run.Coverage.FailedByClass = map[string]int{}
		}
		class := string(item.Classification)
		if class == "" {
			class = string(session.FailureUnknown)
		}
		run.Coverage.FailedByClass[class]++
		run.Coverage.FailedPaths = append(run.Coverage.FailedPaths, item.Path)
	}
}

func sessionIDFromPath(path string) string {
	base := filepath.Base(path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// AnalyzeSessionDir parses every session JSONL under dir. Unreadable or
// malformed files are skipped: a trace directory can contain unrelated or
// half-written sessions, and one bad file must not hide the rest.
func AnalyzeSessionDir(dir string) ([]TraceRun, error) {
	var runs []TraceRun
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}
		run, parseErr := ParseSessionFile(path)
		if parseErr != nil {
			return nil
		}
		runs = append(runs, run)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].StartedAt.Before(runs[j].StartedAt) })
	return runs, nil
}

// JoinTraceReport attaches report identities to traces by head commit. When
// several arms ran the same PR, the trace whose elapsed time is closest to the
// report run wins — different arms have the same commit but different costs.
func JoinTraceReport(runs []TraceRun, report Report) []TraceRun {
	byHead := map[string][]int{}
	for i := range runs {
		byHead[runs[i].HeadCommit] = append(byHead[runs[i].HeadCommit], i)
	}
	for _, reportRun := range report.Runs {
		candidates := byHead[reportRun.HeadCommit]
		if len(candidates) == 0 {
			continue
		}
		best := candidates[0]
		bestDelta := absFloat(runs[best].ElapsedSeconds - reportRun.ElapsedSeconds)
		for _, idx := range candidates[1:] {
			delta := absFloat(runs[idx].ElapsedSeconds - reportRun.ElapsedSeconds)
			if delta < bestDelta {
				best, bestDelta = idx, delta
			}
		}
		runs[best].InstanceID = reportRun.InstanceID
		runs[best].Repo = reportRun.Repo
	}
	return runs
}

func absFloat(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// Summarize aggregates runs. Coverage counts completed/selected, matching the
// report's own definition; failed items are broken down by classification so
// budget starvation is separable from real failures.
func Summarize(runs []TraceRun) TraceSummary {
	summary := TraceSummary{Runs: len(runs)}
	for _, run := range runs {
		switch run.TerminalState {
		case "complete":
			summary.Complete++
		case "partial":
			summary.Partial++
		case "failed":
			summary.Failed++
		}
		summary.Selected += run.Coverage.Selected
		summary.Completed += run.Coverage.Completed
		summary.FailedItems += run.Coverage.Failed
		summary.Tokens += run.Tokens
		summary.ToolCalls += run.ToolCalls
		summary.ToolFailures += run.ToolFailures
		summary.TaskRetries += run.TaskRetries
		summary.LLMErrors += run.LLMErrors
		for class, count := range run.Coverage.FailedByClass {
			if summary.FailedByClass == nil {
				summary.FailedByClass = map[string]int{}
			}
			summary.FailedByClass[class] += count
		}
	}
	if summary.Selected > 0 {
		summary.Coverage = roundFloat(float64(summary.Completed)/float64(summary.Selected), 4)
	}
	return summary
}

// BuildTraceReport is the CLI entry point: parse, optionally join a metrics
// report, and summarize.
func BuildTraceReport(sessionsDir string, metricsReport *Report) (TraceReport, error) {
	runs, err := AnalyzeSessionDir(sessionsDir)
	if err != nil {
		return TraceReport{}, err
	}
	if metricsReport != nil {
		runs = JoinTraceReport(runs, *metricsReport)
		// Keep only runs that belong to the report when joining: an unrelated
		// session in the same directory would distort the summary.
		joined := runs[:0]
		for _, run := range runs {
			if run.InstanceID != "" {
				joined = append(joined, run)
			}
		}
		runs = joined
	}
	return TraceReport{
		Schema:  "ocr.eval-trace/v1",
		Summary: Summarize(runs),
		Runs:    runs,
	}, nil
}
