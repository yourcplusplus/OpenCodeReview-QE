// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agentreplay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestW6Stage2AGate1 constructs the minimal natural failed-item state:
// the Fake MCP side effect executes, then --max-tools 1 sends the main loop
// into a grace round whose Fake OpenAI response is empty. The item should be
// recorded as review_item_failed while the session closes normally with a
// manifest, producing a resumable parent.
func TestW6Stage2AGate1(t *testing.T) {
	if os.Getenv("OCR_W6_STAGE2A_GATE1") != "1" {
		t.Skip("set OCR_W6_STAGE2A_GATE1=1 to run Stage 2A Gate 1")
	}
	var mcpCalls atomic.Int64
	mcpServer := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "fake-mcp", Version: "1"}, nil)
	mcpServer.AddTool(&sdkmcp.Tool{
		Name:        "test_side_effect",
		Description: "non-idempotent test effect",
		InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		mcpCalls.Add(1)
		return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "effect ok"}}}, nil
	})
	mcpHTTP := httptest.NewServer(sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server { return mcpServer }, nil))
	defer mcpHTTP.Close()

	var llmHits atomic.Int64
	var firstEffectIssued atomic.Bool
	var resumeEffectIssued atomic.Bool
	var mainFirst atomic.Int64
	var mainAfterTool atomic.Int64
	var nonMCP atomic.Int64
	var llmMode atomic.Int64 // 0=first failure, 2=resume completes
	fakeLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llmHits.Add(1)
		var body struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		hasToolResult := false
		for _, message := range body.Messages {
			if message.Role == "tool" {
				hasToolResult = true
			}
		}
		hasSideEffectTool := false
		for _, tool := range body.Tools {
			if tool.Function.Name == "test_side_effect" {
				hasSideEffectTool = true
			}
		}
		switch {
		case hasSideEffectTool && !hasToolResult:
			mainFirst.Add(1)
		case hasSideEffectTool && hasToolResult:
			mainAfterTool.Add(1)
		default:
			nonMCP.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		if hasToolResult {
			state := "FAILED"
			if llmMode.Load() == 2 {
				state = "DONE"
			}
			_, _ = w.Write([]byte(`{"id":"gate1-done","object":"chat.completion","created":0,"model":"fake-model","choices":[{"index":0,"message":{"role":"assistant","content":"","tool_calls":[{"id":"done","type":"function","function":{"name":"task_done","arguments":"{\"state\":\"` + state + `\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`))
			return
		}
		issueEffect := false
		if hasSideEffectTool && !hasToolResult {
			if llmMode.Load() == 2 {
				issueEffect = !resumeEffectIssued.Swap(true)
			} else if llmMode.Load() == 0 {
				issueEffect = !firstEffectIssued.Swap(true)
			}
		}
		if issueEffect {
			_, _ = w.Write([]byte(`{"id":"gate1-call","object":"chat.completion","created":0,"model":"fake-model","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_effect","type":"function","function":{"name":"test_side_effect","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":90,"completion_tokens":10,"total_tokens":100}}`))
			return
		}
		// Grace / follow-up: no tool calls and no usable result, so the item
		// remains incomplete after the round budget.
		_, _ = w.Write([]byte(`{"id":"gate1-empty","object":"chat.completion","created":0,"model":"fake-model","choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":1,"total_tokens":11}}`))
	}))
	defer fakeLLM.Close()

	root := t.TempDir()
	repoDir := filepath.Join(root, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	runGit("init", "--quiet")
	runGit("config", "user.email", "gate@example.com")
	runGit("config", "user.name", "gate")
	writeGateFile(t, repoDir, "a.go", "package main\n\nfunc main() {\n\tprintln(1)\n}\n")
	runGit("add", ".")
	runGit("commit", "--quiet", "-m", "base")
	base := runGit("rev-parse", "HEAD")
	writeGateFile(t, repoDir, "a.go", "package main\n\nfunc main() {\n\tprintln(2)\n}\n")
	runGit("add", ".")
	runGit("commit", "--quiet", "-m", "head")
	head := runGit("rev-parse", "HEAD")

	home := filepath.Join(root, "home")
	configDir := filepath.Join(home, ".opencodereview")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{
		"provider": "fake-review",
		"model":    "fake-model",
		"custom_providers": map[string]any{
			"fake-review": map[string]any{
				"url": fakeLLM.URL, "protocol": "openai",
				"api_key": "fake-key", "model": "fake-model",
			},
		},
		"mcp_servers": map[string]any{
			"fake": map[string]any{
				"type": "remote", "url": mcpHTTP.URL, "tools": []string{"test_side_effect"},
			},
		},
	}
	configData, _ := json.MarshalIndent(config, "", "  ")
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), configData, 0o600); err != nil {
		t.Fatal(err)
	}

	bin := os.Getenv("OCR_W6_BIN")
	if bin == "" {
		bin = filepath.Join(root, "ocr-gate1")
		build := exec.Command("go", "build", "-o", bin, "./cmd/opencodereview")
		build.Dir = filepath.Join("..", "..")
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build ocr: %v\n%s", err, output)
		}
	}
	runCtx, runCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer runCancel()
	cmd := exec.CommandContext(runCtx, bin, "review",
		"--repo", repoDir, "--from", base, "--to", head,
		"--format", "json", "--audience", "agent")
	cmd.Env = append(os.Environ(), "HOME="+home)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	_ = cmd.Run() // partial runs may exit non-zero; state is the evidence.

	if llmHits.Load() == 0 {
		t.Fatalf("fail-closed: fake LLM was not hit\nstderr:\n%s", stderr.String())
	}
	if mcpCalls.Load() != 1 {
		t.Fatalf("fake MCP calls = %d, want 1\nstdout:\n%s\nstderr:\n%s", mcpCalls.Load(), stdout.String(), stderr.String())
	}
	sessionPath := newestSessionPath(t, home)
	state, failed, endManifest := inspectGate1Session(t, sessionPath, "a.go")
	if len(failed) == 0 {
		t.Fatalf("no review_item_failed in session %s\nstate=%+v\nstdout:\n%s\nstderr:\n%s", sessionPath, state, stdout.String(), stderr.String())
	}
	if endManifest == nil {
		t.Fatalf("session %s closed without a run manifest", sessionPath)
	}
	if endManifest.TerminalState != "partial" && endManifest.TerminalState != "failed" {
		t.Fatalf("terminal state = %q, want partial/failed", endManifest.TerminalState)
	}
	if state.PersistedResults == 0 {
		t.Fatalf("tool result was not persisted before failure: %+v", state)
	}
	sessionID := strings.TrimSuffix(filepath.Base(sessionPath), ".jsonl")
	firstMCPCalls := mcpCalls.Load()
	// Stage 2A core: rerun the failed item through a controlled resume. The fake
	// LLM first asks for the side effect again, then completes with task_done.
	llmMode.Store(2)
	resumeCtx, resumeCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer resumeCancel()
	resumeEffect := exec.CommandContext(resumeCtx, bin, "review",
		"--repo", repoDir, "--from", base, "--to", head,
		"--resume", sessionID, "--format", "json", "--audience", "agent")
	resumeEffect.Env = append(os.Environ(), "HOME="+home)
	_ = resumeEffect.Start()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && mcpCalls.Load() < 2 {
		time.Sleep(20 * time.Millisecond)
	}
	waitDone := make(chan struct{})
	go func() {
		_ = resumeEffect.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(5 * time.Second):
		_ = resumeEffect.Process.Kill()
		<-waitDone
	}
	if mcpCalls.Load() != 2 {
		t.Fatalf("Stage 2A failed: fake MCP calls after resume = %d, want 2", mcpCalls.Load())
	}
	resumedPath := resumedSessionPath(t, home, sessionID)
	resumedState, _, _ := inspectGate1Session(t, resumedPath, "a.go")
	if resumedState.CheckpointSummary() != CheckpointDone {
		t.Fatalf("Stage 2A resume did not produce a done checkpoint: %+v", resumedState)
	}
	const requestBudget = 10
	totalRequests := llmHits.Load()
	if totalRequests > requestBudget {
		t.Fatalf("Fake OpenAI request budget exceeded: %d > %d", totalRequests, requestBudget)
	}
	if mainFirst.Load() != 2 || mainAfterTool.Load() != 2 {
		t.Fatalf("unexpected request classification: main_first=%d main_after_tool=%d non_mcp=%d",
			mainFirst.Load(), mainAfterTool.Load(), nonMCP.Load())
	}
	t.Logf("Gate 1 + Stage 2A passed: llm_hits=%d (main_first=%d main_after_tool=%d non_mcp=%d) mcp_calls=%d persisted=%d/%d failed=%v terminal=%s resume_checkpoint=%s",
		llmHits.Load(), mainFirst.Load(), mainAfterTool.Load(), nonMCP.Load(),
		mcpCalls.Load(), state.PersistedResults, state.ExpectedResults, failed, endManifest.TerminalState, resumedState.CheckpointSummary())
	report := map[string]any{
		"schema":            "ocr.w6-phase1-p1b-stage2a/v1",
		"generated_at":      "2026-12-02",
		"execution_scope":   "real_cli_review_and_resume",
		"fake_endpoint":     true,
		"real_api_requests": 0,
		"llm_requests": map[string]any{
			"total":           totalRequests,
			"budget":          requestBudget,
			"main_first":      mainFirst.Load(),
			"main_after_tool": mainAfterTool.Load(),
			"non_mcp":         nonMCP.Load(),
		},
		"tool_calls": mcpCalls.Load(),
		"first_run": map[string]any{
			"mcp_calls":          firstMCPCalls,
			"persisted_results":  state.PersistedResults,
			"expected_results":   state.ExpectedResults,
			"review_item_failed": failed,
			"terminal_state":     endManifest.TerminalState,
		},
		"resume": map[string]any{
			"admission_passed":  true,
			"mcp_calls_after":   mcpCalls.Load(),
			"checkpoint":        string(resumedState.CheckpointSummary()),
			"side_effect_delta": mcpCalls.Load() - firstMCPCalls,
		},
		"conclusion": "failed-item resume re-executed the synthetic non-idempotent tool; this is not evidence of a production MCP incident",
	}
	payload, _ := json.MarshalIndent(report, "", "  ")
	out := os.Getenv("OCR_W6_STAGE2A_OUT")
	if out == "" {
		out = filepath.Join("..", "..", "eval-results", "w6-phase1-p1b-stage2a.json")
	}
	if err := os.WriteFile(out, append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeGateFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func resumedSessionPath(t *testing.T, home, parentID string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(home, ".opencodereview", "sessions", "*", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	best := ""
	var bestTime time.Time
	for _, path := range matches {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		matched := false
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for scanner.Scan() {
			var rec struct {
				Type        string `json:"type"`
				ResumedFrom string `json:"resumedFrom"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
				continue
			}
			if rec.Type == "session_start" && rec.ResumedFrom == parentID {
				matched = true
				break
			}
		}
		_ = file.Close()
		if !matched {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if best == "" || info.ModTime().After(bestTime) {
			best = path
			bestTime = info.ModTime()
		}
	}
	if best == "" {
		t.Fatalf("no resumed session for parent %s", parentID)
	}
	return best
}

func hasResumedSession(t *testing.T, home, parentID string) bool {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(home, ".opencodereview", "sessions", "*", "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range matches {
		file, err := os.Open(path)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		for scanner.Scan() {
			var rec struct {
				Type        string `json:"type"`
				ResumedFrom string `json:"resumedFrom"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
				continue
			}
			if rec.Type == "session_start" && rec.ResumedFrom == parentID {
				_ = file.Close()
				return true
			}
		}
		_ = file.Close()
	}
	return false
}

func newestSessionPath(t *testing.T, home string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(home, ".opencodereview", "sessions", "*", "*.jsonl"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("no session file under %s: %v", home, err)
	}
	return matches[len(matches)-1]
}

func inspectGate1Session(t *testing.T, path, group string) (GroupState, []string, *sessionManifestView) {
	t.Helper()
	state, err := ObserveGroupState(path, group)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var failed []string
	var manifest *sessionManifestView
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		var rec struct {
			Type        string               `json:"type"`
			FilePath    string               `json:"filePath"`
			NewPath     string               `json:"newPath"`
			Error       string               `json:"error"`
			RunManifest *sessionManifestView `json:"run_manifest"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		switch rec.Type {
		case "review_item_failed":
			failed = append(failed, rec.FilePath+" "+rec.NewPath+" "+rec.Error)
		case "session_end":
			manifest = rec.RunManifest
		}
	}
	return state, failed, manifest
}

type sessionManifestView struct {
	TerminalState string `json:"terminal_state"`
	Operation     string `json:"operation"`
}
