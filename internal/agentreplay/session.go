// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

// Package agentreplay replays a recorded OpenCodeReview agent session without
// contacting an LLM. Phase 0 is deliberately messages-strict: the recorded
// session stores messages but not model parameters or tool definitions, so the
// replay compares messages exactly and records the current tool-definition hash
// separately instead of claiming full-request fidelity.
package agentreplay

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/model"
)

// RequestKey identifies one logical LLM request inside a session. request_no is
// unique per (filePath, taskType) in the session writer; adding the session path
// at the RecordedSession boundary keeps the key unambiguous.
type RequestKey struct {
	FilePath  string `json:"file_path"`
	TaskType  string `json:"task_type"`
	RequestNo int    `json:"request_no"`
}

// RecordedExchange is one request and its recorded response.
type RecordedExchange struct {
	Key           RequestKey    `json:"key"`
	Messages      []llm.Message `json:"messages"`
	Response      *llm.ChatResponse
	ResponseModel string
}

// RecordedToolResult mirrors one persisted tool_call record.
type RecordedToolResult struct {
	ToolName  string        `json:"tool_name"`
	Arguments string        `json:"arguments"`
	Result    string        `json:"result"`
	OK        bool          `json:"ok"`
	Duration  time.Duration `json:"duration_ns"`
}

// RecordedSession is the parsed JSONL trace of one review run.
type RecordedSession struct {
	Path      string
	SessionID string
	Model     string

	Exchanges map[RequestKey]*RecordedExchange
	// MainRequests maps a group key (filePath) to its main_task request keys in
	// issue order. The first entry is the group's initial conversation.
	MainRequests map[string][]RequestKey
	// DoneComments maps each completed file path to its final comments.
	DoneComments map[string][]model.LlmComment
	// ToolResults maps the group filePath to its tool_call records in order.
	ToolResults map[string][]RecordedToolResult
	// FilterApprovesAll records whether a review_filter_task response approved
	// every candidate. Phase 0 only supports groups whose filter made no
	// deletions; otherwise comments would need to be removed between rounds.
	FilterApprovesAll map[string]bool
	// OrphanResponses counts responses with no preceding request for their key.
	OrphanResponses int
}

type sessionRecord struct {
	Type       string             `json:"type"`
	Timestamp  time.Time          `json:"timestamp"`
	FilePath   string             `json:"filePath"`
	TaskType   string             `json:"taskType"`
	RequestNo  int                `json:"request_no"`
	Messages   []llm.Message      `json:"messages"`
	Model      string             `json:"model"`
	Content    string             `json:"content"`
	Reasoning  string             `json:"reasoning_content"`
	ToolCalls  []sessionToolCall  `json:"tool_calls"`
	Usage      *sessionUsage      `json:"usage"`
	ToolName   string             `json:"tool_name"`
	Arguments  string             `json:"arguments"`
	Result     string             `json:"result"`
	OK         *bool              `json:"ok"`
	DurationMS float64            `json:"duration_ms"`
	Comments   []model.LlmComment `json:"comments"`
	NewPath    string             `json:"newPath"`
}

type sessionToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type sessionUsage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
}

// LoadRecordedSession parses a session JSONL file. It is strict about
// request/response pairing but tolerant of unrelated record types.
func LoadRecordedSession(path string) (*RecordedSession, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	session := &RecordedSession{
		Path:              path,
		Exchanges:         map[RequestKey]*RecordedExchange{},
		MainRequests:      map[string][]RequestKey{},
		DoneComments:      map[string][]model.LlmComment{},
		ToolResults:       map[string][]RecordedToolResult{},
		FilterApprovesAll: map[string]bool{},
	}
	// pending tracks the most recent request for each (filePath, taskType) so a
	// response can be attached even when other groups interleave their writes.
	pending := map[string]RequestKey{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var rec sessionRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			// A torn trailing line is not a replayable exchange.
			continue
		}
		switch rec.Type {
		case "llm_request":
			key := RequestKey{FilePath: rec.FilePath, TaskType: rec.TaskType, RequestNo: rec.RequestNo}
			session.Exchanges[key] = &RecordedExchange{
				Key:      key,
				Messages: rec.Messages,
			}
			pending[groupTaskKey(rec.FilePath, rec.TaskType)] = key
			if rec.TaskType == "main_task" {
				if _, ok := session.MainRequests[rec.FilePath]; !ok {
					session.MainRequests[rec.FilePath] = nil
				}
				session.MainRequests[rec.FilePath] = append(session.MainRequests[rec.FilePath], key)
			}
		case "llm_response":
			key, ok := pending[groupTaskKey(rec.FilePath, rec.TaskType)]
			if !ok {
				session.OrphanResponses++
				continue
			}
			exchange := session.Exchanges[key]
			if exchange == nil {
				session.OrphanResponses++
				continue
			}
			exchange.Response = recordedResponse(rec)
			exchange.ResponseModel = rec.Model
			if session.Model == "" {
				session.Model = exchange.ResponseModel
			}
			if rec.TaskType == "review_filter_task" {
				approvesAll := false
				for _, call := range rec.ToolCalls {
					if call.Name == "approve_all_comments" {
						approvesAll = true
					}
				}
				session.FilterApprovesAll[rec.FilePath] = approvesAll
			}
		case "review_item_done":
			path := rec.FilePath
			if path == "" {
				path = rec.NewPath
			}
			if path != "" {
				session.DoneComments[path] = append(session.DoneComments[path], rec.Comments...)
			}
		case "tool_call":
			session.ToolResults[rec.FilePath] = append(session.ToolResults[rec.FilePath], RecordedToolResult{
				ToolName:  rec.ToolName,
				Arguments: rec.Arguments,
				Result:    rec.Result,
				OK:        rec.OK != nil && *rec.OK,
				Duration:  time.Duration(rec.DurationMS * float64(time.Millisecond)),
			})
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan session %s: %w", path, err)
	}
	return session, nil
}

func groupTaskKey(filePath, taskType string) string {
	return filePath + "\x00" + taskType
}

func recordedResponse(rec sessionRecord) *llm.ChatResponse {
	content := rec.Content
	message := llm.ResponseMessage{
		Content:          &content,
		ReasoningContent: rec.Reasoning,
		ToolCalls:        make([]llm.ToolCall, 0, len(rec.ToolCalls)),
	}
	for _, call := range rec.ToolCalls {
		message.ToolCalls = append(message.ToolCalls, llm.ToolCall{
			ID:   call.ID,
			Type: "function",
			Function: llm.FunctionCall{
				Name:      call.Name,
				Arguments: call.Arguments,
			},
		})
	}
	response := &llm.ChatResponse{
		Choices: []llm.Choice{{
			Message:      message,
			FinishReason: "stop",
		}},
	}
	if rec.Usage != nil {
		response.Usage = &llm.UsageInfo{
			PromptTokens:     rec.Usage.PromptTokens,
			CompletionTokens: rec.Usage.CompletionTokens,
			TotalTokens:      rec.Usage.PromptTokens + rec.Usage.CompletionTokens,
			CacheReadTokens:  rec.Usage.CacheReadTokens,
			CacheWriteTokens: rec.Usage.CacheWriteTokens,
		}
	}
	return response
}

// InitialMessages returns the first main_task request messages for a group.
func (s *RecordedSession) InitialMessages(group string) ([]llm.Message, bool) {
	keys := s.MainRequests[group]
	if len(keys) == 0 {
		return nil, false
	}
	exchange := s.Exchanges[keys[0]]
	if exchange == nil {
		return nil, false
	}
	return exchange.Messages, true
}

// MainKeys returns the main_task request keys for a group in issue order.
func (s *RecordedSession) MainKeys(group string) []RequestKey {
	return append([]RequestKey(nil), s.MainRequests[group]...)
}

// MainRounds splits a group's main_task requests into review rounds. A round
// starts with the initial two-message conversation; later rounds begin after a
// review_filter_task and their recorded initial messages already include the
// confirmed-comments block.
func (s *RecordedSession) MainRounds(group string) [][]RequestKey {
	var rounds [][]RequestKey
	for _, key := range s.MainRequests[group] {
		exchange := s.Exchanges[key]
		if exchange == nil {
			continue
		}
		if len(rounds) == 0 || len(exchange.Messages) <= 2 {
			rounds = append(rounds, nil)
		}
		rounds[len(rounds)-1] = append(rounds[len(rounds)-1], key)
	}
	return rounds
}

// GraceTokenBudget returns the token total consumed before the recorded grace
// round's request. The loop triggers grace when usage is strictly greater than
// the budget, so callers should pass this value minus one. A false result means
// the group did not enter a grace round.
func (s *RecordedSession) GraceTokenBudget(group string) (int64, bool) {
	var total int64
	for _, key := range s.MainRequests[group] {
		exchange := s.Exchanges[key]
		if exchange == nil {
			continue
		}
		if messagesContain(exchange.Messages, "Your review budget is exhausted") {
			return total, true
		}
		if exchange.Response != nil && exchange.Response.Usage != nil {
			total += exchange.Response.Usage.PromptTokens + exchange.Response.Usage.CompletionTokens
		}
	}
	return 0, false
}

func messagesContain(messages []llm.Message, needle string) bool {
	for _, message := range messages {
		if strings.Contains(fmt.Sprint(message.Content), needle) {
			return true
		}
	}
	return false
}

// GroupComments returns the recorded final comments for every file in a group.
// Multi-file groups write one review_item_done per file, so the group result is
// the concatenation across its paths.
func (s *RecordedSession) GroupComments(group string) []model.LlmComment {
	var out []model.LlmComment
	for _, path := range splitGroupPaths(group) {
		out = append(out, s.DoneComments[path]...)
	}
	return out
}

func splitGroupPaths(group string) []string {
	var out []string
	start := 0
	for i := 0; i < len(group); i++ {
		if group[i] == ',' {
			out = append(out, group[start:i])
			start = i + 1
		}
	}
	if start < len(group) {
		out = append(out, group[start:])
	}
	return out
}
