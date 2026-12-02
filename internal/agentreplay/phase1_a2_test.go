// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agentreplay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/config/template"
	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/reviewtask"
	"github.com/alibaba/open-code-review/internal/session"
	"github.com/alibaba/open-code-review/internal/tool"
)

type a2CaseResult struct {
	Scenario         string `json:"scenario"`
	ResponseObserved bool   `json:"response_observed"`
	EffectCount      int    `json:"effect_count"`
	ExpectedResults  int    `json:"expected_results"`
	Persisted        int    `json:"persisted_results"`
	Missing          []int  `json:"missing_result_indices,omitempty"`
	Checkpoint       string `json:"checkpoint"`
	ProcessExit      string `json:"process_exit,omitempty"`
	Passed           bool   `json:"passed"`
	Note             string `json:"note,omitempty"`
}

type a2Report struct {
	Schema           string         `json:"schema"`
	GeneratedAt      string         `json:"generated_at"`
	ExecutionScope   string         `json:"execution_scope"`
	CheckpointWriter string         `json:"checkpoint_writer"`
	Cases            []a2CaseResult `json:"cases"`
}

type a2EffectTool struct {
	scenario string
	counter  string
	marker   string
	mu       sync.Mutex
}

func (p *a2EffectTool) Tool() tool.Tool { return tool.Dynamic("effect_tool") }
func (p *a2EffectTool) Execute(_ context.Context, _ map[string]any) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	file, err := os.OpenFile(p.counter, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	_, _ = file.WriteString("E\n")
	_ = file.Close()
	if p.marker != "" {
		_ = os.WriteFile(p.marker, []byte("effect-done\n"), 0o644)
	}
	if p.scenario == "A" {
		// The controller kills the process while the tool is still on its return
		// path, so no Tool Result record can be written.
		time.Sleep(10 * time.Minute)
	}
	if p.scenario == "B" {
		// A result larger than the JSONL bufio buffer forces the write through to
		// the OS before the next checkpoint, which is the natural R=1/C=0 case.
		return strings.Repeat("x", 8192), nil
	}
	return "effect-ok", nil
}

type a2Client struct {
	scenario     string
	secondMarker string
	mu           sync.Mutex
	calls        int
}

func (c *a2Client) CompletionsWithCtx(_ context.Context, _ llm.ChatRequest) (*llm.ChatResponse, error) {
	c.mu.Lock()
	c.calls++
	call := c.calls
	c.mu.Unlock()
	content := ""
	var calls []llm.ToolCall
	switch {
	case call == 1:
		calls = []llm.ToolCall{{ID: "e1", Type: "function", Function: llm.FunctionCall{Name: "effect_tool", Arguments: `{}`}}}
	case c.scenario == "B":
		// The controller kills after the large result record is readable; this
		// wait gives it a stable barrier without guessing writer timing.
		time.Sleep(10 * time.Minute)
		return &llm.ChatResponse{Model: "fake"}, nil
	case c.scenario == "B0":
		// The tool result is in the session writer's user-space buffer, not yet
		// flushed. Signal the controller and wait to be killed.
		if c.secondMarker != "" {
			_ = os.WriteFile(c.secondMarker, []byte("second-request\n"), 0o644)
		}
		time.Sleep(10 * time.Minute)
		return &llm.ChatResponse{Model: "fake"}, nil
	default:
		calls = []llm.ToolCall{{ID: "done", Type: "function", Function: llm.FunctionCall{Name: "task_done", Arguments: `{"state":"DONE"}`}}}
	}
	return &llm.ChatResponse{
		Choices: []llm.Choice{{Message: llm.ResponseMessage{Content: &content, ToolCalls: calls}}},
		Model:   "fake",
		Usage:   &llm.UsageInfo{PromptTokens: 10, CompletionTokens: 1},
	}, nil
}

func TestW6Phase1A2Child(t *testing.T) {
	if os.Getenv("OCR_W6_A2_CHILD") != "1" {
		t.Skip("A2 child helper")
	}
	scenario := os.Getenv("OCR_W6_A2_SCENARIO")
	counter := os.Getenv("OCR_W6_A2_COUNTER")
	marker := os.Getenv("OCR_W6_A2_MARKER")
	secondMarker := os.Getenv("OCR_W6_A2_SECOND_MARKER")
	ptr := os.Getenv("OCR_W6_A2_SESSION_PTR")
	repoDir := os.Getenv("OCR_W6_A2_REPO")
	if scenario == "" || counter == "" || ptr == "" || repoDir == "" {
		t.Fatal("A2 child missing environment")
	}

	registry := tool.NewRegistry()
	registry.Register(&a2EffectTool{scenario: scenario, counter: counter, marker: marker})
	registry.Freeze()
	sh := session.New(repoDir, "main", "fake", session.SessionOptions{ReviewMode: session.ReviewModeRange})
	sessionPath, err := session.SessionFilePath(repoDir, sh.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ptr, []byte(sessionPath), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Stderr.WriteString("A2_CHILD_SESSION=" + sessionPath + "\n")
	runner := reviewtask.NewRunner(reviewtask.Deps{
		LLMClient:        &a2Client{scenario: scenario, secondMarker: secondMarker},
		Model:            "fake",
		Template:         template.Template{MaxTokens: 100000, MaxCompletionTokens: 1000, MaxToolRequestTimes: 10},
		Tools:            registry,
		MainToolDefs:     []llm.ToolDef{{Type: "function", Function: llm.FunctionDef{Name: "effect_tool"}}, {Type: "function", Function: llm.FunctionDef{Name: "task_done"}}},
		CommentCollector: tool.NewCommentCollector(),
		Session:          sh,
	})
	completed, _, _ := runner.RunMainTask(context.Background(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if scenario == "C" && completed {
		// reviewtask does not write the agent's file-level checkpoint; invoke the
		// same production method the agent uses so the control case can observe C.
		sh.RecordReviewItemDone("a.go", "a.go", "a.go", "a2-fingerprint", runner.CollectPendingComments())
	}
}

func TestW6Phase1A2(t *testing.T) {
	if os.Getenv("OCR_W6_PHASE1_A2") != "1" {
		t.Skip("set OCR_W6_PHASE1_A2=1 to run A2 SIGKILL scenarios")
	}
	report := a2Report{
		Schema:           "ocr.w6-phase1-a2/v1",
		GeneratedAt:      "2026-12-02",
		ExecutionScope:   "reviewtask_group",
		CheckpointWriter: "harness calls session.RecordReviewItemDone for control case C; A/B are killed before checkpoint",
	}
	for _, scenario := range []string{"A", "B0", "B", "C"} {
		report.Cases = append(report.Cases, runA2Scenario(t, scenario))
	}
	payload, _ := json.MarshalIndent(report, "", "  ")
	output := os.Getenv("OCR_W6_A2_OUT")
	if output == "" {
		output = filepath.Join("..", "..", "eval-results", "w6-phase1-a2.json")
	}
	if err := os.WriteFile(output, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, result := range report.Cases {
		t.Logf("%s: E=%d R=%d/%d C=%s passed=%t", result.Scenario, result.EffectCount, result.Persisted, result.ExpectedResults, result.Checkpoint, result.Passed)
	}
}

func runA2Scenario(t *testing.T, scenario string) a2CaseResult {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	repoDir := filepath.Join(root, "repo")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	counter := filepath.Join(root, "effect.count")
	marker := filepath.Join(root, "effect.marker")
	secondMarker := filepath.Join(root, "second.marker")
	ptr := filepath.Join(root, "session.path")

	cmd := exec.Command(os.Args[0], "-test.run=TestW6Phase1A2Child", "-test.v")
	cmd.Env = append(os.Environ(),
		"HOME="+home,
		"OCR_W6_A2_CHILD=1",
		"OCR_W6_A2_SCENARIO="+scenario,
		"OCR_W6_A2_COUNTER="+counter,
		"OCR_W6_A2_MARKER="+marker,
		"OCR_W6_A2_SECOND_MARKER="+secondMarker,
		"OCR_W6_A2_SESSION_PTR="+ptr,
		"OCR_W6_A2_REPO="+repoDir,
	)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if !waitForFile(ptr, 5*time.Second) {
		_ = cmd.Process.Kill()
		t.Fatalf("scenario %s: session pointer not written\n%s", scenario, output.String())
	}
	sessionPathBytes, err := os.ReadFile(ptr)
	if err != nil {
		t.Fatal(err)
	}
	sessionPath := strings.TrimSpace(string(sessionPathBytes))

	exit := ""
	switch scenario {
	case "A":
		if !waitForFile(marker, 5*time.Second) {
			_ = cmd.Process.Kill()
			t.Fatalf("scenario A: tool marker not written\n%s", output.String())
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		exit = "killed_after_effect_before_result"
	case "B0":
		if !waitForFile(secondMarker, 5*time.Second) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("scenario B0: second request marker not written\n%s", output.String())
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		exit = "killed_after_buffered_result_before_flush"
	case "B":
		if !waitForToolResult(sessionPath, 5*time.Second) {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			if data, readErr := os.ReadFile(sessionPath); readErr == nil {
				t.Logf("session contents:\n%s", data)
			} else {
				t.Logf("session read error: %v", readErr)
			}
			t.Fatalf("scenario B: tool result record not readable\n%s", output.String())
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		exit = "killed_after_result_before_checkpoint"
	case "C":
		if err := cmd.Wait(); err != nil {
			t.Fatalf("scenario C: child failed: %v\n%s", err, output.String())
		}
		exit = "normal_completion"
	}

	state, err := ObserveGroupState(sessionPath, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	effectCount := countLines(counter)
	result := a2CaseResult{
		Scenario:         scenario,
		ResponseObserved: state.ResponseObserved,
		EffectCount:      effectCount,
		ExpectedResults:  state.ExpectedResults,
		Persisted:        state.PersistedResults,
		Missing:          state.MissingResultIdx,
		Checkpoint:       string(state.CheckpointSummary()),
		ProcessExit:      exit,
	}
	switch scenario {
	case "A":
		result.Passed = effectCount == 1 && state.PersistedResults == 0 && state.CheckpointSummary() == CheckpointAbsent
		result.Note = "E=1, R=0, C=absent; expected"
	case "B0":
		result.Passed = effectCount == 1 && state.PersistedResults == 0 && state.CheckpointSummary() == CheckpointAbsent
		result.Note = "E=1, R=0, C=absent; result was in the writer buffer, not flushed"
	case "B":
		result.Passed = effectCount == 1 && state.PersistedResults == 1 && state.CheckpointSummary() == CheckpointAbsent
		result.Note = "E=1, R=1, C=absent; large result forced a flush before checkpoint"
	case "C":
		result.Passed = effectCount == 1 && state.PersistedResults == 1 && state.CheckpointSummary() == CheckpointDone
		result.Note = "E=1, R=1, C=done; control"
	}
	if !result.Passed {
		t.Errorf("scenario %s did not match expected state: %+v\n%s", scenario, result, output.String())
	}
	return result
}

func waitForFile(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func waitForToolResult(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if hasToolResult(path) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func hasToolResult(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		var rec struct {
			Type   string  `json:"type"`
			Result *string `json:"result"`
			OK     *bool   `json:"ok"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		if rec.Type == "tool_call" && rec.Result != nil && rec.OK != nil {
			return true
		}
	}
	return false
}

func countLines(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	return len(strings.Fields(string(data)))
}
