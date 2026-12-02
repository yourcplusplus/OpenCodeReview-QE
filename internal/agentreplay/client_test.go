// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agentreplay

import (
	"context"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
)

func testRecordedSession() (*RecordedSession, RequestKey) {
	content := "ok"
	key := RequestKey{FilePath: "a.go", TaskType: "main_task", RequestNo: 1}
	key2 := RequestKey{FilePath: "a.go", TaskType: "main_task", RequestNo: 2}
	return &RecordedSession{
		Model: "m",
		Exchanges: map[RequestKey]*RecordedExchange{
			key: {
				Key:           key,
				Messages:      []llm.Message{{Role: "user", Content: "hello"}},
				ResponseModel: "m",
				Response: &llm.ChatResponse{Choices: []llm.Choice{{
					Message: llm.ResponseMessage{Content: &content},
				}}},
			},
			key2: {
				Key:           key2,
				Messages:      []llm.Message{{Role: "user", Content: "again"}},
				ResponseModel: "m",
				Response: &llm.ChatResponse{Choices: []llm.Choice{{
					Message: llm.ResponseMessage{Content: &content},
				}}},
			},
		},
		MainRequests: map[string][]RequestKey{"a.go": {key, key2}},
	}, key
}

func testReplayContext(key RequestKey) context.Context {
	return llm.WithRequestMeta(context.Background(), llm.RequestMeta{
		Model: "m", FilePath: key.FilePath, TaskType: key.TaskType, RequestNo: key.RequestNo,
	})
}

func TestRecordedClientStrictMatching(t *testing.T) {
	session, key := testRecordedSession()
	client := NewRecordedClient(session)
	request := llm.ChatRequest{
		Model:    "m",
		Messages: []llm.Message{{Role: "user", Content: "hello"}},
	}
	if _, err := client.CompletionsWithCtx(testReplayContext(key), request); err != nil {
		t.Fatalf("matching request failed: %v", err)
	}
	if _, err := client.CompletionsWithCtx(testReplayContext(key), request); err == nil {
		t.Fatal("second consumption of the same response was accepted")
	}

	divergent := request
	divergent.Messages = []llm.Message{{Role: "user", Content: "different"}}
	if _, err := client.CompletionsWithCtx(testReplayContext(key), divergent); err == nil {
		t.Fatal("divergent request was accepted")
	}
	if len(client.Divergences()) == 0 {
		t.Fatal("divergence was not recorded")
	}
}

func TestRecordedClientMissingResponse(t *testing.T) {
	session, _ := testRecordedSession()
	client := NewRecordedClient(session)
	missing := RequestKey{FilePath: "a.go", TaskType: "main_task", RequestNo: 99}
	if _, err := client.CompletionsWithCtx(testReplayContext(missing), llm.ChatRequest{}); err == nil {
		t.Fatal("missing recorded response was accepted")
	}
}

func TestMainRoundsAndGraceBudget(t *testing.T) {
	session, key := testRecordedSession()
	key3 := RequestKey{FilePath: "a.go", TaskType: "main_task", RequestNo: 3}
	grace := llm.Message{Role: "user", Content: "Your review budget is exhausted. This is your FINAL round."}
	session.Exchanges[key3] = &RecordedExchange{
		Key:      key3,
		Messages: []llm.Message{{Role: "system", Content: "s"}, grace},
	}
	session.MainRequests["a.go"] = []RequestKey{key, key3}
	rounds := session.MainRounds("a.go")
	if len(rounds) != 2 {
		t.Fatalf("rounds = %d, want 2", len(rounds))
	}
	if budget, ok := session.GraceTokenBudget("a.go"); !ok || budget != 0 {
		t.Fatalf("grace budget = %d, %t", budget, ok)
	}
	session.Exchanges[key].Response.Usage = &llm.UsageInfo{PromptTokens: 10, CompletionTokens: 5}
	if budget, ok := session.GraceTokenBudget("a.go"); !ok || budget != 15 {
		t.Fatalf("grace budget = %d, %t, want 15", budget, ok)
	}
	if !messagesContain([]llm.Message{grace}, "review budget is exhausted") {
		t.Fatal("grace message not detected")
	}
}

func TestCompareResults(t *testing.T) {
	first := Result{
		Completed: true, StopReason: "none", Requests: 2,
		Comments:    []CommentSnapshot{{Path: "a.go", Content: "x", StartLine: 1}},
		ToolResults: []ToolResultSnapshot{{ToolName: "file_read", Result: "x", OK: true}},
	}
	second := Result{
		Completed: true, StopReason: "none", Requests: 2,
		Comments:    append([]CommentSnapshot(nil), first.Comments...),
		ToolResults: append([]ToolResultSnapshot(nil), first.ToolResults...),
	}
	if differences := CompareResults(first, second); len(differences) != 0 {
		t.Fatalf("identical results differ: %v", differences)
	}
	second.Comments[0].Content = "y"
	differences := CompareResults(first, second)
	if len(differences) != 1 || !strings.Contains(differences[0], "comments") {
		t.Fatalf("differences = %v", differences)
	}
}
