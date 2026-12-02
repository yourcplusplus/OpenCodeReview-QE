// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agentreplay

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/alibaba/open-code-review/internal/llm"
)

// RecordedClient serves the responses stored in a session trace. It is strict:
// every request must match its recorded messages, every recorded response is
// consumed at most once, and a request without a recorded response is an error.
// It never silently advances the trace.
type RecordedClient struct {
	Session *RecordedSession

	mu          sync.Mutex
	used        map[RequestKey]int
	requests    int
	divergences []string
}

// NewRecordedClient creates a client over one parsed session.
func NewRecordedClient(session *RecordedSession) *RecordedClient {
	return &RecordedClient{
		Session: session,
		used:    map[RequestKey]int{},
	}
}

// CompletionsWithCtx implements llm.LLMClient.
func (c *RecordedClient) CompletionsWithCtx(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	meta, ok := llm.RequestMetaFromContext(ctx)
	if !ok {
		return nil, c.diverge("request metadata missing: cannot identify recorded response")
	}
	key := RequestKey{FilePath: meta.FilePath, TaskType: meta.TaskType, RequestNo: meta.RequestNo}
	exchange := c.Session.Exchanges[key]
	if exchange == nil || exchange.Response == nil {
		return nil, c.diverge(fmt.Sprintf("no recorded response for %s/%s#%d", key.FilePath, key.TaskType, key.RequestNo))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.used[key] > 0 {
		return nil, c.divergeLocked(fmt.Sprintf("recorded response consumed twice for %s/%s#%d", key.FilePath, key.TaskType, key.RequestNo))
	}
	if exchange.ResponseModel != "" && req.Model != "" && req.Model != exchange.ResponseModel {
		return nil, c.divergeLocked(fmt.Sprintf("model mismatch for %s/%s#%d: got %q want %q",
			key.FilePath, key.TaskType, key.RequestNo, req.Model, exchange.ResponseModel))
	}
	if mismatch := compareMessages(exchange.Messages, req.Messages); mismatch != "" {
		return nil, c.divergeLocked(fmt.Sprintf("messages divergence for %s/%s#%d: %s",
			key.FilePath, key.TaskType, key.RequestNo, mismatch))
	}
	c.used[key]++
	c.requests++
	response := *exchange.Response
	return &response, nil
}

func compareMessages(want, got []llm.Message) string {
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)
	if string(wantJSON) == string(gotJSON) {
		return ""
	}
	if len(want) != len(got) {
		return fmt.Sprintf("message count: recorded %d %v, replay %d %v",
			len(want), messageRoles(want), len(got), messageRoles(got))
	}
	for i := range want {
		wantMessage, _ := json.Marshal(want[i])
		gotMessage, _ := json.Marshal(got[i])
		if string(wantMessage) == string(gotMessage) {
			continue
		}
		return fmt.Sprintf("message[%d] role=%q: recorded %d bytes, replay %d bytes",
			i, want[i].Role, len(wantMessage), len(gotMessage))
	}
	return fmt.Sprintf("recorded %d bytes, replay %d bytes", len(wantJSON), len(gotJSON))
}

func messageRoles(messages []llm.Message) []string {
	roles := make([]string, 0, len(messages))
	for _, message := range messages {
		role := message.Role
		if len(message.ToolCalls) > 0 {
			role += "+calls"
		}
		if message.ToolCallID != "" {
			role += "+tool"
		}
		roles = append(roles, role)
	}
	return roles
}

func (c *RecordedClient) diverge(message string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.divergeLocked(message)
}

func (c *RecordedClient) divergeLocked(message string) error {
	c.divergences = append(c.divergences, message)
	return fmt.Errorf("agent replay divergence: %s", message)
}

// Unconsumed returns the main_task requests for group that were never served.
func (c *RecordedClient) Unconsumed(group string) []RequestKey {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []RequestKey
	for _, key := range c.Session.MainKeys(group) {
		if c.used[key] == 0 {
			out = append(out, key)
		}
	}
	return out
}

// Divergences returns every strict-matching failure observed so far.
func (c *RecordedClient) Divergences() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.divergences...)
}

// Requests returns the number of recorded responses served.
func (c *RecordedClient) Requests() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests
}
