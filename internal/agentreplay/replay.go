// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package agentreplay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/alibaba/open-code-review/internal/config/template"
	"github.com/alibaba/open-code-review/internal/config/toolsconfig"
	"github.com/alibaba/open-code-review/internal/diff"
	"github.com/alibaba/open-code-review/internal/gitcmd"
	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/reviewtask"
	"github.com/alibaba/open-code-review/internal/session"
	"github.com/alibaba/open-code-review/internal/tool"
)

// Options configures one group-level replay.
type Options struct {
	Session         *RecordedSession
	Group           string
	RepoDir         string
	BaseCommit      string
	HeadCommit      string
	Model           string
	Provider        string
	MaxGitProcs     int
	MaxTokensBudget int64
}

// ToolResultSnapshot is the comparable part of a persisted tool result.
type ToolResultSnapshot struct {
	ToolName  string `json:"tool_name"`
	Arguments string `json:"arguments"`
	Result    string `json:"result"`
	OK        bool   `json:"ok"`
}

// CommentSnapshot is the semantic part of a review comment. Thinking text and
// suggestion formatting are excluded; the fields a reviewer can act on remain.
type CommentSnapshot struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Category  string `json:"category"`
	Severity  string `json:"severity"`
}

// Result is one replay run's observable outcome.
type Result struct {
	Group          string               `json:"group"`
	Completed      bool                 `json:"completed"`
	StopReason     string               `json:"stop_reason"`
	Error          string               `json:"error,omitempty"`
	Requests       int                  `json:"requests"`
	Divergences    []string             `json:"divergences,omitempty"`
	Unconsumed     []RequestKey         `json:"unconsumed,omitempty"`
	Comments       []CommentSnapshot    `json:"comments"`
	ToolResults    []ToolResultSnapshot `json:"tool_results"`
	ToolDefsHash   string               `json:"tool_defs_hash"`
	ToolCallsKnown bool                 `json:"tool_calls_known"`
	Rounds         int                  `json:"rounds"`
	TokensUsed     int64                `json:"tokens_used"`
	TokenBudget    int64                `json:"token_budget"`
}

// ReplayGroup replays one main_task group against a recorded session using the
// real checkout and production read-only providers. It does not modify any
// production package.
func ReplayGroup(ctx context.Context, opts Options) (Result, error) {
	if opts.Session == nil {
		return Result{}, fmt.Errorf("agent replay: session is nil")
	}
	if opts.Group == "" {
		return Result{}, fmt.Errorf("agent replay: group is empty")
	}
	if len(opts.Session.MainKeys(opts.Group)) == 0 {
		return Result{}, fmt.Errorf("agent replay: group %q has no main_task request", opts.Group)
	}
	modelName := opts.Model
	if modelName == "" {
		modelName = opts.Session.Model
	}
	provider := opts.Provider
	if provider == "" {
		provider = "deepseek"
	}
	maxGitProcs := opts.MaxGitProcs
	if maxGitProcs <= 0 {
		maxGitProcs = 16
	}

	defaults, err := template.LoadDefault()
	if err != nil {
		return Result{}, fmt.Errorf("load default template: %w", err)
	}
	entries, err := toolsconfig.LoadDefault()
	if err != nil {
		return Result{}, fmt.Errorf("load tool config: %w", err)
	}
	mainToolDefs, err := toolsconfig.Resolve(entries, defaults.MainTask.Tools)
	if err != nil {
		return Result{}, fmt.Errorf("resolve main tools: %w", err)
	}

	runner := gitcmd.New(maxGitProcs)
	reader := tool.FileReader{
		RepoDir: opts.RepoDir,
		Mode:    tool.ModeRange,
		Ref:     opts.HeadCommit,
		Runner:  runner,
	}
	previous := reader
	previous.Mode = tool.ModeCommit
	previous.Ref = opts.BaseCommit
	access, err := tool.NewComparisonCodeAccess(reader, previous)
	if err != nil {
		return Result{}, fmt.Errorf("comparison access: %w", err)
	}
	parsedDiffs, err := diff.NewProvider(opts.RepoDir, opts.BaseCommit, opts.HeadCommit, runner).GetDiff(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("load diff: %w", err)
	}
	diffMap := make(map[string]string, len(parsedDiffs))
	diffByPath := make(map[string]*model.Diff, len(parsedDiffs))
	for i := range parsedDiffs {
		path := effectivePath(parsedDiffs[i])
		diffMap[path] = parsedDiffs[i].Diff
		diffByPath[path] = &parsedDiffs[i]
	}

	registry := tool.NewRegistry()
	tool.RegisterReadOnlyProviders(registry, &reader, access, tool.NewDiffMap(diffMap))
	collector := tool.NewCommentCollector()
	registry.Register(&tool.CodeCommentProvider{Collector: collector})
	registry.Freeze()

	sh := session.New(opts.RepoDir, "replay", modelName, session.SessionOptions{
		ReviewMode: session.ReviewModeRange,
		DiffFrom:   opts.BaseCommit,
		DiffTo:     opts.HeadCommit,
	})
	client := NewRecordedClient(opts.Session)
	runnerTask := reviewtask.NewRunner(reviewtask.Deps{
		LLMClient:         client,
		Model:             modelName,
		Template:          *defaults,
		Tools:             registry,
		MainToolDefs:      mainToolDefs,
		CommentCollector:  collector,
		CommentWorkerPool: reviewtask.NewCommentWorkerPool(4),
		Session:           sh,
		DiffLookup: func(path string) *model.Diff {
			return diffByPath[path]
		},
		AllDiffs: func() []model.Diff {
			return parsedDiffs
		},
		NewRequestMeta: func(filePath string, taskType session.TaskType, requestNo int) llm.RequestMeta {
			return llm.RequestMeta{
				Provider:  provider,
				Model:     modelName,
				FilePath:  filePath,
				TaskType:  string(taskType),
				RequestNo: requestNo,
			}
		},
		MaxTokensBudget: opts.MaxTokensBudget,
	})

	rounds := opts.Session.MainRounds(opts.Group)
	if len(rounds) == 0 {
		rounds = [][]RequestKey{{RequestKey{FilePath: opts.Group, TaskType: string(session.MainTask), RequestNo: 1}}}
	}
	completedAll := true
	stopReason := "none"
	var runErr error
	for roundIndex, round := range rounds {
		exchange := opts.Session.Exchanges[round[0]]
		if exchange == nil {
			completedAll = false
			runErr = fmt.Errorf("round %d has no initial request", roundIndex+1)
			break
		}
		completed, stop, err := runnerTask.RunMainTask(ctx, exchange.Messages, opts.Group)
		if err != nil {
			runErr = err
		}
		stopReason = stop.String()
		if !completed {
			completedAll = false
			break
		}
		if roundIndex < len(rounds)-1 && !opts.Session.FilterApprovesAll[opts.Group] {
			// Phase 0 does not apply REVIEW_FILTER deletions between rounds. The
			// recorded next-round messages already reflect the filter, so the
			// conversation can continue, but the collector would retain rejected
			// comments. Keep the warning explicit instead of silently comparing.
			runErr = fmt.Errorf("round %d->%d: review_filter did not approve all comments", roundIndex+1, roundIndex+2)
			completedAll = false
			break
		}
	}
	comments := runnerTask.CollectPendingComments()
	result := Result{
		Group:          opts.Group,
		Completed:      completedAll,
		StopReason:     stopReason,
		Requests:       client.Requests(),
		Divergences:    client.Divergences(),
		Unconsumed:     client.Unconsumed(opts.Group),
		Comments:       commentSnapshots(comments),
		ToolResults:    toolResultSnapshots(sh, opts.Group),
		ToolDefsHash:   hashToolDefs(mainToolDefs),
		ToolCallsKnown: toolCallsKnown(opts.Session, opts.Group, registry),
		Rounds:         len(rounds),
		TokensUsed:     runnerTask.TotalTokensUsed(),
		TokenBudget:    opts.MaxTokensBudget,
	}
	if runErr != nil {
		result.Error = runErr.Error()
	}
	return result, nil
}

func effectivePath(d model.Diff) string {
	if d.NewPath == "/dev/null" {
		return d.OldPath
	}
	return d.NewPath
}

func hashToolDefs(defs []llm.ToolDef) string {
	payload, _ := json.Marshal(defs)
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func toolCallsKnown(recorded *RecordedSession, group string, registry *tool.Registry) bool {
	for key, exchange := range recorded.Exchanges {
		if key.FilePath != group || key.TaskType != string(session.MainTask) {
			continue
		}
		if exchange.Response == nil || len(exchange.Response.Choices) == 0 {
			continue
		}
		for _, call := range exchange.Response.Choices[0].Message.ToolCalls {
			if call.Function.Name == tool.TaskDone.Name() {
				continue
			}
			if _, ok := registry.Get(call.Function.Name); !ok {
				return false
			}
		}
	}
	return true
}

func commentSnapshots(comments []model.LlmComment) []CommentSnapshot {
	out := make([]CommentSnapshot, 0, len(comments))
	for _, comment := range comments {
		out = append(out, CommentSnapshot{
			Path:      comment.Path,
			Content:   comment.Content,
			StartLine: comment.StartLine,
			EndLine:   comment.EndLine,
			Category:  comment.Category,
			Severity:  comment.Severity,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].StartLine != out[j].StartLine {
			return out[i].StartLine < out[j].StartLine
		}
		if out[i].Content != out[j].Content {
			return out[i].Content < out[j].Content
		}
		return out[i].Category < out[j].Category
	})
	return out
}

func toolResultSnapshots(sh *session.SessionHistory, group string) []ToolResultSnapshot {
	if sh == nil {
		return nil
	}
	fileSession := sh.GetOrCreateFileSession(group)
	var out []ToolResultSnapshot
	for _, record := range fileSession.TaskRecords[session.MainTask] {
		for _, result := range record.ToolResults {
			out = append(out, ToolResultSnapshot{
				ToolName:  result.ToolName,
				Arguments: result.Arguments,
				Result:    result.Result,
				OK:        result.OK,
			})
		}
	}
	return out
}

// CompareResults returns semantic differences between two replay runs.
func CompareResults(a, b Result) []string {
	var differences []string
	if a.Completed != b.Completed {
		differences = append(differences, fmt.Sprintf("completed: %t vs %t", a.Completed, b.Completed))
	}
	if a.StopReason != b.StopReason {
		differences = append(differences, fmt.Sprintf("stop_reason: %q vs %q", a.StopReason, b.StopReason))
	}
	if a.Requests != b.Requests {
		differences = append(differences, fmt.Sprintf("requests: %d vs %d", a.Requests, b.Requests))
	}
	if diffJSON, _ := json.Marshal(a.Comments); string(diffJSON) != mustJSON(b.Comments) {
		differences = append(differences, "comments differ")
	}
	if diffJSON, _ := json.Marshal(a.ToolResults); string(diffJSON) != mustJSON(b.ToolResults) {
		differences = append(differences, "tool results differ")
	}
	if a.ToolDefsHash != b.ToolDefsHash {
		differences = append(differences, fmt.Sprintf("tool defs hash: %s vs %s", a.ToolDefsHash, b.ToolDefsHash))
	}
	if a.ToolCallsKnown != b.ToolCallsKnown {
		differences = append(differences, fmt.Sprintf("tool calls known: %t vs %t", a.ToolCallsKnown, b.ToolCallsKnown))
	}
	if strings.Join(keyStrings(a.Unconsumed), ",") != strings.Join(keyStrings(b.Unconsumed), ",") {
		differences = append(differences, "unconsumed requests differ")
	}
	return differences
}

func mustJSON(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func keyStrings(keys []RequestKey) []string {
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, fmt.Sprintf("%s/%s#%d", key.FilePath, key.TaskType, key.RequestNo))
	}
	return out
}

// StopReasonString is exposed for callers that only have the loop stop value.
func StopReasonString(stop llmloop.MainLoopStop) string { return stop.String() }
