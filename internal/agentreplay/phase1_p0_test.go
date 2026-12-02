// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agentreplay

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/config/template"
	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/reviewtask"
	"github.com/alibaba/open-code-review/internal/session"
	"github.com/alibaba/open-code-review/internal/tool"
)

type p0CancelInTool struct {
	ProviderObservedCancel bool    `json:"provider_observed_cancel"`
	RunReturned            bool    `json:"run_returned"`
	RunCompleted           bool    `json:"run_completed"`
	RunError               string  `json:"run_error,omitempty"`
	DurationMS             float64 `json:"duration_ms"`
	GoroutinesBefore       int     `json:"goroutines_before"`
	GoroutinesAfter        int     `json:"goroutines_after"`
	GoroutineDelta         int     `json:"goroutine_delta"`
}

type p0AsyncDrain struct {
	RelocationStarted        bool    `json:"relocation_started"`
	RunCompletedBeforeCancel bool    `json:"run_completed_before_cancel"`
	AwaitBlockedAfterCancel  bool    `json:"await_blocked_after_cancel"`
	WorkerSawCancel          bool    `json:"worker_saw_cancel"`
	CommentsAfterCancel      int     `json:"comments_after_cancel"`
	AwaitDurationMS          float64 `json:"await_duration_ms"`
	GoroutinesBefore         int     `json:"goroutines_before"`
	GoroutinesAfter          int     `json:"goroutines_after"`
	GoroutineDelta           int     `json:"goroutine_delta"`
	Error                    string  `json:"error,omitempty"`
}

type p0Report struct {
	Schema       string         `json:"schema"`
	GeneratedAt  time.Time      `json:"generated_at"`
	CancelInTool p0CancelInTool `json:"cancel_in_tool"`
	AsyncDrain   p0AsyncDrain   `json:"async_drain"`
}

type p0BlockingProvider struct {
	toolName string
	started  chan struct{}
	canceled chan struct{}
	once     sync.Once
}

func (p *p0BlockingProvider) Tool() tool.Tool { return tool.Dynamic(p.toolName) }
func (p *p0BlockingProvider) Execute(ctx context.Context, _ map[string]any) (string, error) {
	p.once.Do(func() { close(p.started) })
	<-ctx.Done()
	select {
	case <-p.canceled:
	default:
		close(p.canceled)
	}
	return "", ctx.Err()
}

type p0CancelClient struct {
	mu    sync.Mutex
	next  int
	calls []llm.ChatRequest
}

func (c *p0CancelClient) CompletionsWithCtx(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	c.mu.Lock()
	c.calls = append(c.calls, req)
	c.mu.Unlock()
	content := ""
	var calls []llm.ToolCall
	switch c.next {
	case 0:
		calls = []llm.ToolCall{{ID: "1", Type: "function", Function: llm.FunctionCall{Name: "block_tool", Arguments: `{}`}}}
	default:
		calls = []llm.ToolCall{{ID: "2", Type: "function", Function: llm.FunctionCall{Name: "task_done", Arguments: `{"state":"DONE"}`}}}
	}
	c.next++
	return &llm.ChatResponse{
		Choices: []llm.Choice{{Message: llm.ResponseMessage{Content: &content, ToolCalls: calls}}},
		Model:   "fake",
		Usage:   &llm.UsageInfo{PromptTokens: 10, CompletionTokens: 1},
	}, nil
}

type p0RelocationClient struct {
	mu                sync.Mutex
	next              int
	mainCalls         int
	relocationStarted chan struct{}
	release           chan struct{}
	startOnce         sync.Once
	relocationCtxErr  chan error
}

func (c *p0RelocationClient) CompletionsWithCtx(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	if meta, ok := llm.RequestMetaFromContext(ctx); ok && meta.TaskType == string(session.ReLocationTask) {
		c.startOnce.Do(func() { close(c.relocationStarted) })
		select {
		case <-ctx.Done():
			c.relocationCtxErr <- ctx.Err()
			return nil, ctx.Err()
		case <-c.release:
		}
		content := "```go\nline2\n```"
		return &llm.ChatResponse{
			Choices: []llm.Choice{{Message: llm.ResponseMessage{Content: &content}}},
			Model:   "fake",
			Usage:   &llm.UsageInfo{PromptTokens: 5, CompletionTokens: 3},
		}, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mainCalls++
	content := ""
	var calls []llm.ToolCall
	switch c.next {
	case 0:
		calls = []llm.ToolCall{{
			ID: "cc1", Type: "function",
			Function: llm.FunctionCall{
				Name:      "code_comment",
				Arguments: `{"comments":[{"path":"a.go","content":"issue","existing_code":"missing code"}]}`,
			},
		}}
	default:
		calls = []llm.ToolCall{{ID: "done", Type: "function", Function: llm.FunctionCall{Name: "task_done", Arguments: `{"state":"DONE"}`}}}
	}
	c.next++
	return &llm.ChatResponse{
		Choices: []llm.Choice{{Message: llm.ResponseMessage{Content: &content, ToolCalls: calls}}},
		Model:   "fake",
		Usage:   &llm.UsageInfo{PromptTokens: 10, CompletionTokens: 1},
	}, nil
}

func p0Deps(t *testing.T, client llm.LLMClient, registry *tool.Registry, defs []llm.ToolDef, tpl template.Template) reviewtask.Deps {
	t.Helper()
	collector := tool.NewCommentCollector()
	return reviewtask.Deps{
		LLMClient:        client,
		Model:            "fake",
		Template:         tpl,
		Tools:            registry,
		MainToolDefs:     defs,
		CommentCollector: collector,
		Session:          session.New("/tmp/p0", "main", "fake", session.SessionOptions{}),
		NewRequestMeta: func(filePath string, taskType session.TaskType, requestNo int) llm.RequestMeta {
			return llm.RequestMeta{Provider: "fake", Model: "fake", FilePath: filePath, TaskType: string(taskType), RequestNo: requestNo}
		},
	}
}

func settleGoroutines(baseline int) (int, int) {
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		runtime.GC()
		current := runtime.NumGoroutine()
		if current <= baseline+2 || time.Now().After(deadline) {
			return current, current - baseline
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func runP0CancelInTool(t *testing.T) p0CancelInTool {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	started := make(chan struct{})
	canceled := make(chan struct{})
	provider := &p0BlockingProvider{toolName: "block_tool", started: started, canceled: canceled}
	registry := tool.NewRegistry()
	registry.Register(provider)
	registry.Freeze()
	tpl := template.Template{MaxTokens: 100000, MaxCompletionTokens: 1000, MaxToolRequestTimes: 10}
	deps := p0Deps(t, &p0CancelClient{}, registry, []llm.ToolDef{
		{Type: "function", Function: llm.FunctionDef{Name: "block_tool"}},
		{Type: "function", Function: llm.FunctionDef{Name: "task_done"}},
	}, tpl)
	runner := reviewtask.NewRunner(deps)

	baseline := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		completed bool
		err       error
	}
	done := make(chan outcome, 1)
	start := time.Now()
	go func() {
		completed, _, err := runner.RunMainTask(ctx, []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
		done <- outcome{completed: completed, err: err}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("blocking provider was not called")
	}
	cancel()
	var result outcome
	select {
	case result = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunMainTask did not return after cancel")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("provider did not observe cancellation")
	}
	after, delta := settleGoroutines(baseline)
	out := p0CancelInTool{
		ProviderObservedCancel: true,
		RunReturned:            true,
		RunCompleted:           result.completed,
		DurationMS:             float64(time.Since(start).Microseconds()) / 1000,
		GoroutinesBefore:       baseline,
		GoroutinesAfter:        after,
		GoroutineDelta:         delta,
	}
	if result.err != nil {
		out.RunError = result.err.Error()
	}
	return out
}

func runP0AsyncDrain(t *testing.T) p0AsyncDrain {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	defaults, err := template.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	d := &model.Diff{NewPath: "a.go", NewFileContent: "line1\nline2\n"}
	collector := tool.NewCommentCollector()
	registry := tool.NewRegistry()
	registry.Register(&tool.CodeCommentProvider{Collector: collector})
	registry.Freeze()
	client := &p0RelocationClient{
		relocationStarted: make(chan struct{}),
		release:           make(chan struct{}),
		relocationCtxErr:  make(chan error, 1),
	}
	deps := p0Deps(t, client, registry, []llm.ToolDef{
		{Type: "function", Function: llm.FunctionDef{Name: "code_comment"}},
		{Type: "function", Function: llm.FunctionDef{Name: "task_done"}},
	}, *defaults)
	deps.CommentWorkerPool = reviewtask.NewCommentWorkerPool(1)
	deps.DiffLookup = func(path string) *model.Diff {
		if path == "a.go" {
			return d
		}
		return nil
	}
	deps.AllDiffs = func() []model.Diff { return []model.Diff{*d} }
	runner := reviewtask.NewRunner(deps)

	baseline := runtime.NumGoroutine()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		_, _, _ = runner.RunMainTask(ctx, []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
		close(done)
	}()
	select {
	case <-client.relocationStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("re-location request was not issued")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunMainTask did not return")
	}
	cancel()

	awaitDone := make(chan []model.LlmComment, 1)
	start := time.Now()
	go func() { awaitDone <- runner.CollectPendingComments() }()
	select {
	case <-awaitDone:
		t.Fatal("CollectPendingComments returned before the blocked worker was released")
	case <-time.After(100 * time.Millisecond):
	}
	select {
	case <-client.relocationCtxErr:
		t.Fatal("re-location worker observed context cancellation; expected WithoutCancel semantics")
	default:
	}
	close(client.release)
	var comments []model.LlmComment
	select {
	case comments = <-awaitDone:
	case <-time.After(2 * time.Second):
		t.Fatal("CollectPendingComments did not return after worker release")
	}
	after, delta := settleGoroutines(baseline)
	return p0AsyncDrain{
		RelocationStarted:        true,
		RunCompletedBeforeCancel: true,
		AwaitBlockedAfterCancel:  true,
		WorkerSawCancel:          false,
		CommentsAfterCancel:      len(comments),
		AwaitDurationMS:          float64(time.Since(start).Microseconds()) / 1000,
		GoroutinesBefore:         baseline,
		GoroutinesAfter:          after,
		GoroutineDelta:           delta,
	}
}

func TestW6Phase1P0(t *testing.T) {
	if os.Getenv("OCR_W6_PHASE1_P0") != "1" {
		t.Skip("set OCR_W6_PHASE1_P0=1 to run Phase 1 P0 cancellation diagnostics")
	}
	report := p0Report{
		Schema:       "ocr.w6-phase1-p0/v1",
		GeneratedAt:  time.Now().UTC(),
		CancelInTool: runP0CancelInTool(t),
		AsyncDrain:   runP0AsyncDrain(t),
	}
	payload, _ := json.MarshalIndent(report, "", "  ")
	output := os.Getenv("OCR_W6_PHASE1_OUT")
	if output == "" {
		output = filepath.Join("..", "..", "eval-results", "w6-phase1-p0.json")
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("P0 report written to %s", output)
	t.Logf("cancel_in_tool: %+v", report.CancelInTool)
	t.Logf("async_drain: %+v", report.AsyncDrain)
	fmt.Fprintf(os.Stderr, "[w6-p0] cancel_in_tool=%+v\n", report.CancelInTool)
	fmt.Fprintf(os.Stderr, "[w6-p0] async_drain=%+v\n", report.AsyncDrain)
}
