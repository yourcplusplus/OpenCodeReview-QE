// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// ToolReplayCall is one model-issued tool call recovered from a session trace.
type ToolReplayCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolReplayResult is the session-recorded outcome of one call.
type ToolReplayResult struct {
	OK       bool          `json:"ok"`
	Result   string        `json:"result"`
	Duration time.Duration `json:"duration_ns"`
}

// ToolReplayTurn is one LLM response's tool calls and their recorded results.
// Single-call turns are kept for the envelope/tool-share estimate; only turns
// with two or more calls are candidates for the parallel batch comparison.
type ToolReplayTurn struct {
	ID                string             `json:"id"`
	SessionPath       string             `json:"session_path"`
	SessionID         string             `json:"session_id"`
	InstanceID        string             `json:"instance_id"`
	Repo              string             `json:"repo"`
	BaseCommit        string             `json:"base_commit"`
	HeadCommit        string             `json:"head_commit"`
	RunElapsedSeconds float64            `json:"run_elapsed_seconds,omitempty"`
	FilePath          string             `json:"file_path"`
	TaskType          string             `json:"task_type"`
	Timestamp         time.Time          `json:"timestamp"`
	Ordinal           int                `json:"ordinal"`
	Calls             []ToolReplayCall   `json:"calls"`
	Recorded          []ToolReplayResult `json:"recorded"`
	HasResult         []bool             `json:"has_result"`
}

// Batch reports whether this turn is a multi-call batch.
func (t ToolReplayTurn) Batch() bool { return len(t.Calls) > 1 }

// AllReadOnly reports whether every call is one of the four read-only tools.
func (t ToolReplayTurn) AllReadOnly() bool {
	for _, call := range t.Calls {
		if !toolReplayReadOnly[call.Name] {
			return false
		}
	}
	return len(t.Calls) > 0
}

// AllRecorded reports whether every call has a session-recorded result.
func (t ToolReplayTurn) AllRecorded() bool {
	if len(t.Calls) != len(t.HasResult) {
		return false
	}
	for _, has := range t.HasResult {
		if !has {
			return false
		}
	}
	return true
}

// ToolReplayCoverage is the extraction/coverage bookkeeping that must be
// reported before any latency claim.
type ToolReplayCoverage struct {
	Sessions               int      `json:"sessions"`
	SessionsWithTurns      int      `json:"sessions_with_turns"`
	MultiToolTurns         int      `json:"multi_tool_turns"`
	MultiToolCalls         int      `json:"multi_tool_calls"`
	MixedTurns             int      `json:"mixed_turns"`
	MixedCalls             int      `json:"mixed_calls"`
	PureReadonlyTurns      int      `json:"pure_readonly_turns"`
	PureReadonlyCalls      int      `json:"pure_readonly_calls"`
	ReplayablePureCalls    int      `json:"replayable_pure_calls"`
	PureReadonlyBatches    int      `json:"pure_readonly_batches"`
	PureReadonlyBatchCalls int      `json:"pure_readonly_batch_calls"`
	SingleReadonlyTurns    int      `json:"single_readonly_turns"`
	SingleReadonlyCalls    int      `json:"single_readonly_calls"`
	ExpectedFailures       int      `json:"expected_failures"`
	ExcludedBatches        int      `json:"excluded_batches"`
	MissingResults         int      `json:"missing_results"`
	PairingErrors          int      `json:"pairing_errors"`
	OrphanToolCalls        int      `json:"orphan_tool_calls"`
	SessionErrors          []string `json:"session_errors,omitempty"`
	BuildErrors            []string `json:"build_errors,omitempty"`
}

// ToolReplayExtraction is the parsed session data plus coverage facts.
type ToolReplayExtraction struct {
	Turns    []ToolReplayTurn   `json:"turns"`
	Coverage ToolReplayCoverage `json:"coverage"`
}

var toolReplayReadOnly = map[string]bool{
	"file_read":      true,
	"code_search":    true,
	"file_find":      true,
	"file_read_diff": true,
}

type toolReplaySessionRecord struct {
	Type       string                  `json:"type"`
	Timestamp  time.Time               `json:"timestamp"`
	FilePath   string                  `json:"filePath"`
	TaskType   string                  `json:"taskType"`
	ToolName   string                  `json:"tool_name"`
	Arguments  string                  `json:"arguments"`
	Result     string                  `json:"result"`
	OK         *bool                   `json:"ok"`
	DurationMS float64                 `json:"duration_ms"`
	ToolCalls  []toolReplaySessionCall `json:"tool_calls"`
}

type toolReplaySessionCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type pendingTurn struct {
	index int
	next  int
}

// ExtractToolReplayTurns parses the 20 baseline sessions into per-response
// turns. It never calls an LLM and never mutates the session files.
func ExtractToolReplayTurns(runs []TraceRun) (ToolReplayExtraction, error) {
	if len(runs) == 0 {
		return ToolReplayExtraction{}, fmt.Errorf("tool replay: no trace runs")
	}
	extraction := ToolReplayExtraction{Coverage: ToolReplayCoverage{Sessions: len(runs)}}
	for _, run := range runs {
		turns, stats, err := extractToolReplaySession(run)
		if err != nil {
			extraction.Coverage.SessionErrors = append(extraction.Coverage.SessionErrors, err.Error())
			continue
		}
		if len(turns) > 0 {
			extraction.Coverage.SessionsWithTurns++
		}
		extraction.Turns = append(extraction.Turns, turns...)
		extraction.Coverage.MultiToolTurns += stats.multiTurns
		extraction.Coverage.MultiToolCalls += stats.multiCalls
		extraction.Coverage.MixedTurns += stats.mixedTurns
		extraction.Coverage.MixedCalls += stats.mixedCalls
		extraction.Coverage.PureReadonlyTurns += stats.pureTurns
		extraction.Coverage.PureReadonlyCalls += stats.pureCalls
		extraction.Coverage.PairingErrors += stats.pairingErrors
		extraction.Coverage.OrphanToolCalls += stats.orphanCalls
	}
	if len(extraction.Turns) == 0 {
		return extraction, fmt.Errorf("tool replay: no tool turns recovered from %d sessions", len(runs))
	}
	for i := range extraction.Turns {
		turn := &extraction.Turns[i]
		if !turn.AllReadOnly() {
			continue
		}
		if !turn.AllRecorded() {
			for _, has := range turn.HasResult {
				if !has {
					extraction.Coverage.MissingResults++
				}
			}
			if turn.Batch() {
				extraction.Coverage.ExcludedBatches++
			}
			continue
		}
		extraction.Coverage.ReplayablePureCalls += len(turn.Calls)
		for _, result := range turn.Recorded {
			if !result.OK {
				extraction.Coverage.ExpectedFailures++
			}
		}
		if turn.Batch() {
			extraction.Coverage.PureReadonlyBatches++
			extraction.Coverage.PureReadonlyBatchCalls += len(turn.Calls)
		} else {
			extraction.Coverage.SingleReadonlyTurns++
			extraction.Coverage.SingleReadonlyCalls += len(turn.Calls)
		}
	}
	return extraction, nil
}

type sessionExtractStats struct {
	multiTurns    int
	multiCalls    int
	mixedTurns    int
	mixedCalls    int
	pureTurns     int
	pureCalls     int
	pairingErrors int
	orphanCalls   int
}

func extractToolReplaySession(run TraceRun) ([]ToolReplayTurn, sessionExtractStats, error) {
	file, err := os.Open(run.SessionPath)
	if err != nil {
		return nil, sessionExtractStats{}, fmt.Errorf("open session %s: %w", run.SessionPath, err)
	}
	defer file.Close()

	sessionID := run.SessionID
	if sessionID == "" {
		sessionID = sessionIDFromPath(run.SessionPath)
	}
	instanceID := run.InstanceID
	if instanceID == "" {
		instanceID = sessionID
	}
	var (
		turns   []ToolReplayTurn
		pending = map[string]*pendingTurn{}
		stats   sessionExtractStats
		ordinal int
	)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec toolReplaySessionRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		switch rec.Type {
		case "llm_response":
			ordinal++
			calls := make([]ToolReplayCall, 0, len(rec.ToolCalls))
			for _, call := range rec.ToolCalls {
				calls = append(calls, ToolReplayCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments})
			}
			if len(calls) == 0 {
				delete(pending, rec.FilePath)
				continue
			}
			turn := ToolReplayTurn{
				ID:                fmt.Sprintf("%s#%d", sessionID, ordinal),
				SessionPath:       run.SessionPath,
				SessionID:         sessionID,
				InstanceID:        instanceID,
				Repo:              run.Repo,
				BaseCommit:        run.BaseCommit,
				HeadCommit:        run.HeadCommit,
				RunElapsedSeconds: run.ElapsedSeconds,
				FilePath:          rec.FilePath,
				TaskType:          rec.TaskType,
				Timestamp:         rec.Timestamp,
				Ordinal:           ordinal,
				Calls:             calls,
				Recorded:          make([]ToolReplayResult, len(calls)),
				HasResult:         make([]bool, len(calls)),
			}
			turns = append(turns, turn)
			pending[rec.FilePath] = &pendingTurn{index: len(turns) - 1}
			if len(calls) > 1 {
				stats.multiTurns++
				stats.multiCalls += len(calls)
				if !turn.AllReadOnly() {
					stats.mixedTurns++
					stats.mixedCalls += len(calls)
				}
			}
			if turn.AllReadOnly() {
				stats.pureTurns++
				stats.pureCalls += len(calls)
			}
		case "tool_call":
			pt := pending[rec.FilePath]
			if pt == nil || pt.index >= len(turns) {
				stats.orphanCalls++
				continue
			}
			turn := &turns[pt.index]
			if pt.next >= len(turn.Calls) {
				stats.orphanCalls++
				continue
			}
			matched := -1
			for i := pt.next; i < len(turn.Calls); i++ {
				if turn.Calls[i].Name == rec.ToolName && turn.Calls[i].Arguments == rec.Arguments {
					matched = i
					break
				}
			}
			if matched < 0 {
				stats.pairingErrors++
				continue
			}
			turn.Recorded[matched] = ToolReplayResult{
				OK:       rec.OK != nil && *rec.OK,
				Result:   rec.Result,
				Duration: time.Duration(rec.DurationMS * float64(time.Millisecond)),
			}
			turn.HasResult[matched] = true
			pt.next = matched + 1
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, stats, fmt.Errorf("scan session %s: %w", run.SessionPath, err)
	}
	return turns, stats, nil
}
