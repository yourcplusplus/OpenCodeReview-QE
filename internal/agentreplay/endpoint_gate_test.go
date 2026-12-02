// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agentreplay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestW6EndpointSafetyGate is a fail-closed prerequisite for any Stage 2A
// review/resume experiment: it proves the real CLI itself talks to the local
// fake OpenAI endpoint, not the user's configured DeepSeek endpoint.
//
// The gate uses a temporary HOME whose config selects a custom provider pointed
// at a loopback httptest server. It then runs `ocr llm test`; zero server hits
// fails the gate even if the CLI exits successfully.
func TestW6EndpointSafetyGate(t *testing.T) {
	if os.Getenv("OCR_W6_ENDPOINT_GATE") != "1" {
		t.Skip("set OCR_W6_ENDPOINT_GATE=1 to run the endpoint safety gate")
	}
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		var req struct {
			Messages []struct {
				Role string `json:"role"`
			} `json:"messages"`
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		hasSelfTest := false
		for _, tool := range req.Tools {
			if tool.Function.Name == "ocr_selftest" {
				hasSelfTest = true
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if hasSelfTest && len(req.Messages) <= 2 {
			_, _ = w.Write([]byte(`{"id":"chatcmpl-gate-1","object":"chat.completion","created":0,"model":"fake-model","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_gate","type":"function","function":{"name":"ocr_selftest","arguments":"{\"note\":\"gate\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"chatcmpl-gate-2","object":"chat.completion","created":0,"model":"fake-model","choices":[{"index":0,"message":{"role":"assistant","content":"I am open-code-review."},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17}}`))
	}))
	defer server.Close()

	home := t.TempDir()
	configDir := filepath.Join(home, ".opencodereview")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	config := map[string]any{
		"provider": "fake-gate",
		"model":    "fake-model",
		"custom_providers": map[string]any{
			"fake-gate": map[string]any{
				"url":      server.URL,
				"protocol": "openai",
				"api_key":  "fake-key",
				"model":    "fake-model",
			},
		},
	}
	data, _ := json.MarshalIndent(config, "", "  ")
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	bin := os.Getenv("OCR_W6_BIN")
	if bin == "" {
		bin = filepath.Join(t.TempDir(), "ocr-gate")
		build := exec.Command("go", "build", "-o", bin, "./cmd/opencodereview")
		build.Dir = filepath.Join("..", "..")
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build ocr: %v\n%s", err, output)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "llm", "test")
	cmd.Env = append(os.Environ(), "HOME="+home)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ocr llm test failed: %v\n%s", err, output)
	}
	if hits.Load() == 0 {
		t.Fatalf("fail-closed: CLI completed without hitting the local fake endpoint; output:\n%s", output)
	}
	if strings.Contains(string(output), "deepseek") {
		t.Fatalf("real provider leaked into gate output:\n%s", output)
	}
	t.Logf("endpoint safety gate passed: %d fake endpoint hit(s)", hits.Load())
	fmt.Fprintf(os.Stderr, "[w6-gate] endpoint hits=%d\n", hits.Load())
}
