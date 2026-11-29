// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

// Package verify implements the optional second-stage verification pass
// (HANDOFF H3): high-severity findings are re-checked by a judge LLM call
// with a budget-aware context, and withdrawn when the judge rules them false
// positives. It is a comment post-processor — the review pipeline and the
// gate are untouched, and the gate keeps judging whatever survives.
package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/postprocess"
)

// Severity ranks for the verify threshold. Kept local to avoid coupling the
// gate package into the verify package's contract.
var severityRank = map[string]int{
	"critical": 3,
	"high":     2,
	"medium":   1,
	"low":      0,
}

// SeverityRank maps a severity label onto the verify/gate rank scale. Unknown
// or empty labels rank 0 (low).
func SeverityRank(label string) int {
	return severityRank[strings.ToLower(strings.TrimSpace(label))]
}

// ContextProvider builds the evidence text a judge sees for one finding.
// The diff is the precise context for review findings; providers exist so a
// future richer context (repo search, dependency graph) can be swapped in
// without touching the judge loop.
type ContextProvider interface {
	Build(ctx context.Context, c model.LlmComment, budgetTokens int) (string, error)
}

// FileContextProvider reads the finding's file from the checkout and returns
// a window around the finding's line span.
type FileContextProvider struct {
	RepoDir string
	// Window is how many lines of context precede and follow the finding.
	Window int
}

// NewFileContextProvider returns a provider with a 40-line window.
func NewFileContextProvider(repoDir string) *FileContextProvider {
	return &FileContextProvider{RepoDir: repoDir, Window: 40}
}

// Build implements ContextProvider.
func (p *FileContextProvider) Build(_ context.Context, c model.LlmComment, _ int) (string, error) {
	path := filepath.Join(p.RepoDir, filepath.FromSlash(c.Path))
	// Guard against path traversal: the cleaned path must stay under RepoDir.
	clean := filepath.Clean(path)
	if !strings.HasPrefix(clean, filepath.Clean(p.RepoDir)+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes the repository", c.Path)
	}
	data, err := os.ReadFile(clean)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", c.Path, err)
	}
	lines := strings.Split(string(data), "\n")
	start := c.StartLine - 1 - p.Window
	if start < 0 {
		start = 0
	}
	end := c.EndLine + p.Window
	if end > len(lines) {
		end = len(lines)
	}
	var sb strings.Builder
	for i := start; i < end; i++ {
		sb.WriteString(fmt.Sprintf("%4d| %s\n", i+1, lines[i]))
	}
	return sb.String(), nil
}

// Verdict is the judge's decision for one finding.
type Verdict struct {
	Verdict string `json:"verdict"` // uphold | withdraw
	Reason  string `json:"reason"`
}

// Verifier is the verify PostProcessor.
type Verifier struct {
	Client       llm.LLMClient
	Model        string
	RepoDir      string
	MinSeverity  int // verify findings at or above this rank
	BudgetTokens int
	Provider     ContextProvider
	// TokensUsed is the judge token total of the last Apply call. Replay and
	// the eval harness read it; the review path reports it via postprocess
	// stats instead.
	TokensUsed int64
	now        func() time.Time
}

// NewVerifier builds a Verifier over the given client. minSeverity uses the
// gate's rank scale (2 = high, 3 = critical).
func NewVerifier(client llm.LLMClient, model, repoDir string, minSeverity, budgetTokens int) *Verifier {
	return &Verifier{
		Client:       client,
		Model:        model,
		RepoDir:      repoDir,
		MinSeverity:  minSeverity,
		BudgetTokens: budgetTokens,
		Provider:     NewFileContextProvider(repoDir),
		now:          time.Now,
	}
}

// Name implements postprocess.PostProcessor.
func (v *Verifier) Name() string { return "verify" }

// Reasons used in Stats.
const (
	ReasonUpheld    = "verify_upheld"
	ReasonWithdrawn = "verify_withdrawn"
	ReasonError     = "verify_error"
	ReasonBudget    = "verify_budget"
)

const verifySystemPrompt = `You are a code review verification judge. You receive one code review finding plus the surrounding source code. Decide whether the finding describes a real issue in the code or a false positive.
Respond with ONLY a JSON object: {"verdict":"uphold"|"withdraw","reason":"<one sentence>"}. "uphold" means the finding is real and worth reporting to the developer; "withdraw" means it is a false positive or not worth reporting.`

// Apply implements postprocess.PostProcessor. Findings below the severity
// threshold pass through untouched; findings at or above it are judged, and
// withdrawn findings are dropped.
func (v *Verifier) Apply(repoDir string, in []model.LlmComment) ([]model.LlmComment, postprocess.Stats) {
	stats := postprocess.Stats{Reasons: map[string]int{}}
	v.TokensUsed = 0
	if len(in) == 0 || v.Client == nil || v.BudgetTokens <= 0 {
		return in, stats
	}
	ctx := context.Background()
	provider := v.Provider
	if provider == nil {
		provider = NewFileContextProvider(v.RepoDir)
	}

	used := int64(0)
	out := make([]model.LlmComment, 0, len(in))
	for _, comment := range in {
		if SeverityRank(comment.Severity) < v.MinSeverity {
			out = append(out, comment)
			continue
		}
		if used >= int64(v.BudgetTokens) {
			stats.Reasons[ReasonBudget]++
			out = append(out, comment)
			continue
		}

		contextText, err := provider.Build(ctx, comment, v.BudgetTokens-int(used))
		if err != nil {
			stats.Reasons[ReasonError]++
			out = append(out, comment)
			continue
		}

		verdict, tokens, err := v.judge(ctx, comment, contextText)
		used += tokens
		switch {
		case err != nil:
			stats.Reasons[ReasonError]++
			out = append(out, comment)
			continue
		case verdict.Verdict == "withdraw":
			stats.Suppressed++
			stats.Reasons[ReasonWithdrawn]++
			continue
		default:
			stats.Reasons[ReasonUpheld]++
			out = append(out, comment)
		}
	}
	v.TokensUsed = used
	return out, stats
}

// judge runs one verification request and returns the parsed verdict plus
// the tokens it consumed.
func (v *Verifier) judge(ctx context.Context, c model.LlmComment, contextText string) (Verdict, int64, error) {
	user := fmt.Sprintf("Finding:\n%s\n\nSuggested code:\n%s\n\nFile %s lines %d-%d:\n%s\n\nVerify this finding.",
		c.Content, c.SuggestionCode, c.Path, c.StartLine, c.EndLine, contextText)
	resp, err := v.Client.CompletionsWithCtx(ctx, llm.ChatRequest{
		Model:     v.Model,
		Messages:  []llm.Message{llm.NewTextMessage("system", verifySystemPrompt), llm.NewTextMessage("user", user)},
		MaxTokens: 512,
	})
	if err != nil {
		return Verdict{}, 0, err
	}
	var tokens int64
	if resp.Usage != nil {
		tokens = resp.Usage.TotalTokens
	}
	verdict, err := parseVerdict(resp.Content())
	if err != nil {
		return Verdict{}, tokens, err
	}
	return verdict, tokens, nil
}

// parseVerdict extracts the verdict JSON from a model response, tolerating
// markdown fences and stray prose around the object.
func parseVerdict(content string) (Verdict, error) {
	cleaned := strings.TrimSpace(content)
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)
	if start := strings.Index(cleaned, "{"); start >= 0 {
		if end := strings.LastIndex(cleaned, "}"); end > start {
			cleaned = cleaned[start : end+1]
		}
	}
	var verdict Verdict
	if err := json.Unmarshal([]byte(cleaned), &verdict); err != nil {
		return Verdict{}, fmt.Errorf("parse verdict JSON: %w", err)
	}
	verdict.Verdict = strings.ToLower(strings.TrimSpace(verdict.Verdict))
	if verdict.Verdict != "uphold" && verdict.Verdict != "withdraw" {
		return Verdict{}, fmt.Errorf("unknown verdict %q", verdict.Verdict)
	}
	return verdict, nil
}
