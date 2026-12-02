// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agentreplay

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// CheckpointStatus is the persisted review_item_* state for one file.
type CheckpointStatus string

const (
	CheckpointAbsent CheckpointStatus = "absent"
	CheckpointDone   CheckpointStatus = "done"
	CheckpointFailed CheckpointStatus = "failed"
)

// ToolCallState is one model-issued tool call and whether its *result* record
// is readable from the persisted JSONL.
type ToolCallState struct {
	Index     int    `json:"index"`
	CallID    string `json:"call_id,omitempty"`
	ToolName  string `json:"tool_name"`
	Arguments string `json:"arguments"`
	// RequiresResult is false for task_done, which has no tool result row.
	RequiresResult bool   `json:"requires_result"`
	Persisted      bool   `json:"persisted"`
	OK             bool   `json:"ok"`
	Result         string `json:"result,omitempty"`
}

// GroupState is the persisted observation of one group. E and M are not
// derivable from the file: EffectCount must come from an external side-effect
// counter, and MemoryObservable is false once the process is gone.
type GroupState struct {
	Group            string                      `json:"group"`
	ResponseObserved bool                        `json:"response_observed"`
	Calls            []ToolCallState             `json:"calls"`
	ExpectedResults  int                         `json:"expected_results"`
	PersistedResults int                         `json:"persisted_results"`
	MissingResultIdx []int                       `json:"missing_result_indices,omitempty"`
	Checkpoints      map[string]CheckpointStatus `json:"checkpoints"`
	MemoryObservable bool                        `json:"memory_observable"`
	EffectCount      int                         `json:"effect_count"` // -1 = not supplied
}

type stateRecord struct {
	Type      string          `json:"type"`
	FilePath  string          `json:"filePath"`
	TaskType  string          `json:"taskType"`
	ToolCalls []stateToolCall `json:"tool_calls"`
	ToolName  string          `json:"tool_name"`
	Arguments string          `json:"arguments"`
	Result    *string         `json:"result"`
	OK        *bool           `json:"ok"`
	NewPath   string          `json:"newPath"`
}

type stateToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ObserveGroupState reads one session JSONL and reports the persisted R and C
// states for a group. It deliberately does not infer E or M:
// - E requires an external side-effect counter supplied by the caller;
// - M lives only in the process and is gone after kill.
func ObserveGroupState(path, group string) (GroupState, error) {
	file, err := os.Open(path)
	if err != nil {
		return GroupState{}, err
	}
	defer file.Close()

	state := GroupState{
		Group:            group,
		Checkpoints:      map[string]CheckpointStatus{},
		MemoryObservable: false,
		EffectCount:      -1,
	}
	var resultRecords []stateRecord
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec stateRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			continue
		}
		switch rec.Type {
		case "llm_response":
			if rec.FilePath != group || rec.TaskType != "main_task" {
				continue
			}
			state.ResponseObserved = true
			for _, call := range rec.ToolCalls {
				state.Calls = append(state.Calls, ToolCallState{
					Index:          len(state.Calls),
					CallID:         call.ID,
					ToolName:       call.Name,
					Arguments:      call.Arguments,
					RequiresResult: call.Name != "task_done",
				})
			}
		case "tool_call":
			if rec.FilePath != group {
				continue
			}
			resultRecords = append(resultRecords, rec)
		case "review_item_done":
			resultPath := rec.FilePath
			if resultPath == "" {
				resultPath = rec.NewPath
			}
			if resultPath != "" {
				state.Checkpoints[resultPath] = CheckpointDone
			}
		case "review_item_failed":
			resultPath := rec.FilePath
			if resultPath == "" {
				resultPath = rec.NewPath
			}
			if resultPath != "" {
				state.Checkpoints[resultPath] = CheckpointFailed
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return GroupState{}, fmt.Errorf("scan session %s: %w", path, err)
	}

	// Match result records to calls in issue order. A tool_call row without an
	// ok field is request-like, not evidence that the result was persisted.
	nextResult := 0
	for i := range state.Calls {
		call := &state.Calls[i]
		if !call.RequiresResult {
			continue
		}
		state.ExpectedResults++
		for nextResult < len(resultRecords) {
			rec := resultRecords[nextResult]
			nextResult++
			if rec.ToolName != call.ToolName || rec.Arguments != call.Arguments {
				continue
			}
			if rec.OK == nil || rec.Result == nil {
				// A request-shaped record is not a persisted result.
				break
			}
			call.Persisted = true
			call.OK = *rec.OK
			call.Result = *rec.Result
			state.PersistedResults++
			break
		}
		if !call.Persisted {
			state.MissingResultIdx = append(state.MissingResultIdx, call.Index)
		}
	}
	return state, nil
}

// CheckpointSummary is a coarse summary for reporting; the fine-grained map is
// kept in GroupState.Checkpoints.
func (s GroupState) CheckpointSummary() CheckpointStatus {
	if len(s.Checkpoints) == 0 {
		return CheckpointAbsent
	}
	for _, status := range s.Checkpoints {
		if status == CheckpointFailed {
			return CheckpointFailed
		}
	}
	for _, status := range s.Checkpoints {
		if status == CheckpointDone {
			return CheckpointDone
		}
	}
	return CheckpointAbsent
}

// HasPath reports whether a group key contains path.
func HasPath(group, path string) bool {
	for _, candidate := range strings.Split(group, ",") {
		if candidate == path {
			return true
		}
	}
	return false
}
