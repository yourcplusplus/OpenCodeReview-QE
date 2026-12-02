// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alibaba/open-code-review/internal/diff"
	"github.com/alibaba/open-code-review/internal/gitcmd"
	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/tool"
)

// toolReplayProviders is the production read-only tool stack for one checkout.
// It deliberately uses tool.RegisterReadOnlyProviders, the same constructor the
// review command uses, so replay cannot drift from production wiring.
type toolReplayProviders struct {
	registry *tool.Registry
	runner   *gitcmd.Runner
}

func newToolReplayProviders(ctx context.Context, repoDir, base, head string, maxGitProcs int) (*toolReplayProviders, error) {
	if strings.TrimSpace(repoDir) == "" || strings.TrimSpace(base) == "" || strings.TrimSpace(head) == "" {
		return nil, fmt.Errorf("tool replay: checkout/base/head are required")
	}
	runner := gitcmd.New(maxGitProcs)
	reader := tool.FileReader{
		RepoDir: repoDir,
		Mode:    tool.ModeRange,
		Ref:     head,
		Runner:  runner,
	}
	previous := reader
	previous.Mode = tool.ModeCommit
	previous.Ref = base
	access, err := tool.NewComparisonCodeAccess(reader, previous)
	if err != nil {
		return nil, fmt.Errorf("tool replay: comparison access: %w", err)
	}
	diffs, err := diff.NewProvider(repoDir, base, head, runner).GetDiff(ctx)
	if err != nil {
		return nil, fmt.Errorf("tool replay: load diff %s..%s: %w", shortHash(base), shortHash(head), err)
	}
	diffMap := make(map[string]string, len(diffs))
	for _, d := range diffs {
		diffMap[toolReplayEffectivePath(d)] = d.Diff
	}
	reg := tool.NewRegistry()
	tool.RegisterReadOnlyProviders(reg, &reader, access, tool.NewDiffMap(diffMap))
	reg.Freeze()
	return &toolReplayProviders{registry: reg, runner: runner}, nil
}

func toolReplayEffectivePath(d model.Diff) string {
	if d.NewPath == "/dev/null" {
		return d.OldPath
	}
	return d.NewPath
}

func shortHash(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

// ToolReplayOutcome is one provider execution. Content/Err stay in memory and
// are intentionally omitted from the JSON report (which carries match hashes
// and mismatch summaries instead of multi-megabyte tool output).
type ToolReplayOutcome struct {
	CallID  string  `json:"call_id"`
	Name    string  `json:"name"`
	Content string  `json:"-"`
	Err     string  `json:"-"`
	OK      bool    `json:"ok"`
	WaitMS  float64 `json:"wait_ms"`
	ExecMS  float64 `json:"exec_ms"`
}

type turnExecution struct {
	Outcomes    []ToolReplayOutcome
	Duration    time.Duration
	MaxInFlight int
}

func parseToolReplayArgs(raw string) (map[string]any, error) {
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, err
	}
	if args == nil {
		args = make(map[string]any)
	}
	return args, nil
}

func (p *toolReplayProviders) execute(ctx context.Context, call ToolReplayCall) (string, error) {
	provider, ok := p.registry.Get(call.Name)
	if !ok {
		return "", fmt.Errorf("tool %q is not registered", call.Name)
	}
	args, err := parseToolReplayArgs(call.Arguments)
	if err != nil {
		return "", fmt.Errorf("parse tool arguments for %s: %w", call.Name, err)
	}
	return provider.Execute(ctx, args)
}

// executeReplayTurn runs one turn with the requested call concurrency and
// preserves input order. One failed call does not discard the other outcomes.
func executeReplayTurn(ctx context.Context, turn ToolReplayTurn, providers *toolReplayProviders, concurrency int) (turnExecution, error) {
	if len(turn.Calls) == 0 {
		return turnExecution{}, fmt.Errorf("tool replay: turn %s has no calls", turn.ID)
	}
	start := time.Now()
	if concurrency <= 1 {
		outcomes := make([]ToolReplayOutcome, len(turn.Calls))
		for i, call := range turn.Calls {
			callStart := time.Now()
			content, err := providers.execute(ctx, call)
			outcomes[i] = ToolReplayOutcome{
				CallID: call.ID,
				Name:   call.Name,
				Content: func() string {
					if err == nil {
						return content
					}
					return ""
				}(),
				Err:    errorString(err),
				OK:     err == nil,
				ExecMS: float64(time.Since(callStart).Microseconds()) / 1000,
			}
		}
		return turnExecution{Outcomes: outcomes, Duration: time.Since(start), MaxInFlight: 1}, nil
	}

	limit := concurrency
	if limit > len(turn.Calls) {
		limit = len(turn.Calls)
	}
	sem := make(chan struct{}, limit)
	outcomes := make([]ToolReplayOutcome, len(turn.Calls))
	var (
		wg          sync.WaitGroup
		maxInFlight atomic.Int64
		inFlight    atomic.Int64
	)
	wg.Add(len(turn.Calls))
	for i, call := range turn.Calls {
		i, call := i, call
		go func() {
			defer wg.Done()
			dispatch := time.Now()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				outcomes[i] = ToolReplayOutcome{
					CallID: call.ID,
					Name:   call.Name,
					Err:    ctx.Err().Error(),
					WaitMS: float64(time.Since(dispatch).Microseconds()) / 1000,
				}
				return
			}
			current := inFlight.Add(1)
			for {
				old := maxInFlight.Load()
				if current <= old || maxInFlight.CompareAndSwap(old, current) {
					break
				}
			}
			wait := time.Since(dispatch)
			callStart := time.Now()
			content, err := providers.execute(ctx, call)
			exec := time.Since(callStart)
			inFlight.Add(-1)
			<-sem
			outcomes[i] = ToolReplayOutcome{
				CallID: call.ID,
				Name:   call.Name,
				Content: func() string {
					if err == nil {
						return content
					}
					return ""
				}(),
				Err:    errorString(err),
				OK:     err == nil,
				WaitMS: float64(wait.Microseconds()) / 1000,
				ExecMS: float64(exec.Microseconds()) / 1000,
			}
		}()
	}
	wg.Wait()
	return turnExecution{Outcomes: outcomes, Duration: time.Since(start), MaxInFlight: int(maxInFlight.Load())}, nil
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// validateTurn compares one execution with the session-recorded outcome.
// It returns per-call mismatch details; an empty slice means exact agreement.
func validateTurn(turn ToolReplayTurn, outcomes []ToolReplayOutcome) []string {
	var mismatches []string
	if len(outcomes) != len(turn.Calls) {
		mismatches = append(mismatches, fmt.Sprintf("outcome count %d != call count %d", len(outcomes), len(turn.Calls)))
	}
	for i := 0; i < len(turn.Calls) && i < len(outcomes); i++ {
		call := turn.Calls[i]
		expected := turn.Recorded[i]
		outcome := outcomes[i]
		if outcome.CallID != call.ID {
			mismatches = append(mismatches, fmt.Sprintf("%s: call order mismatch: got %q want %q", turn.ID, outcome.CallID, call.ID))
		}
		if expected.OK != outcome.OK {
			mismatches = append(mismatches, fmt.Sprintf("%s/%s: ok mismatch: got %t want %t", turn.ID, call.Name, outcome.OK, expected.OK))
			continue
		}
		actual := outcome.Content
		if !outcome.OK {
			actual = outcome.Err
		}
		if actual != expected.Result {
			mismatches = append(mismatches, fmt.Sprintf("%s/%s: content mismatch: got %s want %s",
				turn.ID, call.Name, truncateForReport(actual), truncateForReport(expected.Result)))
		}
	}
	return mismatches
}

func truncateForReport(s string) string {
	const limit = 240
	if len(s) <= limit {
		return fmt.Sprintf("%q", s)
	}
	return fmt.Sprintf("%q...(%d bytes)", s[:limit], len(s))
}

// batchSample holds the paired timing samples for one batch. Samples are
// indexed by repetition so cumulative sums remain paired across modes.
type batchSample struct {
	Turn       ToolReplayTurn
	Serial     []float64
	Modes      map[int][]float64
	Valid      bool
	Mismatches []string
}

type batchRunConfig struct {
	Modes  []int
	Repeat int
	Warmup int
	Seed   int64
	Index  int
}

func (c batchRunConfig) normalizedModes() []int {
	seen := map[int]bool{}
	modes := make([]int, 0, len(c.Modes))
	for _, mode := range c.Modes {
		if mode < 1 || seen[mode] {
			continue
		}
		seen[mode] = true
		modes = append(modes, mode)
	}
	if !seen[1] {
		modes = append([]int{1}, modes...)
	}
	return modes
}

// measureBatch runs warmup and measured repetitions with a seeded,
// per-repetition mode order so cache warm-up does not systematically favor
// serial or parallel.
func measureBatch(ctx context.Context, turn ToolReplayTurn, providers *toolReplayProviders, cfg batchRunConfig, tracker *correctnessTracker) batchSample {
	modes := cfg.normalizedModes()
	sample := batchSample{
		Turn:  turn,
		Modes: map[int][]float64{},
		Valid: true,
	}
	warmups := cfg.Warmup
	if warmups < 1 {
		// Validation must happen before timing even when warm-up is disabled.
		warmups = 1
	}
	for w := 0; w < warmups; w++ {
		for _, mode := range modes {
			execution, err := executeReplayTurn(ctx, turn, providers, mode)
			if err != nil {
				sample.Valid = false
				sample.Mismatches = append(sample.Mismatches, err.Error())
				continue
			}
			tracker.record(turn, execution.Outcomes)
			if mismatches := validateTurn(turn, execution.Outcomes); len(mismatches) > 0 {
				sample.Valid = false
				sample.Mismatches = append(sample.Mismatches, mismatches...)
			}
		}
	}
	if !sample.Valid {
		return sample
	}
	for rep := 0; rep < cfg.Repeat; rep++ {
		order := append([]int(nil), modes...)
		rng := rand.New(rand.NewSource(cfg.Seed + int64(cfg.Index)*1000 + int64(rep)))
		rng.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		for _, mode := range order {
			execution, err := executeReplayTurn(ctx, turn, providers, mode)
			if err != nil {
				sample.Valid = false
				sample.Mismatches = append(sample.Mismatches, err.Error())
				return sample
			}
			tracker.record(turn, execution.Outcomes)
			if mismatches := validateTurn(turn, execution.Outcomes); len(mismatches) > 0 {
				sample.Valid = false
				sample.Mismatches = append(sample.Mismatches, mismatches...)
			}
			ms := float64(execution.Duration.Microseconds()) / 1000
			if mode == 1 {
				sample.Serial = append(sample.Serial, ms)
			}
			sample.Modes[mode] = append(sample.Modes[mode], ms)
		}
	}
	return sample
}

type envelopeResult struct {
	InstanceID        string
	Mode              int
	Groups            int
	Turns             int
	Calls             int
	DurationSeconds   float64
	MaxInFlight       int
	MaxGitChildren    int
	GitSamplerOK      bool
	Matched           bool
	Mismatches        []string
	RunElapsedSeconds float64
}

// replayEnvelope approximates the baseline group scheduling without LLM think
// time: groups stay independent, turns inside a group stay ordered, and the
// outer worker count is fixed at the recorded review concurrency. It is a
// tool-only critical-path estimate, not an end-to-end review measurement.
func replayEnvelope(ctx context.Context, instanceID string, turns []ToolReplayTurn, providers *toolReplayProviders, outerConcurrency, turnConcurrency int, tracker *correctnessTracker) (envelopeResult, error) {
	result := envelopeResult{
		InstanceID: instanceID,
		Mode:       turnConcurrency,
		Matched:    true,
	}
	if len(turns) == 0 {
		return result, fmt.Errorf("tool replay: envelope for %s has no read-only turns", instanceID)
	}
	result.RunElapsedSeconds = turns[0].RunElapsedSeconds
	groups := make(map[string][]ToolReplayTurn)
	var order []string
	for _, turn := range turns {
		if _, ok := groups[turn.FilePath]; !ok {
			order = append(order, turn.FilePath)
		}
		groups[turn.FilePath] = append(groups[turn.FilePath], turn)
	}
	result.Groups = len(order)
	for _, turn := range turns {
		result.Turns++
		result.Calls += len(turn.Calls)
	}

	jobs := make(chan string)
	var (
		wg          sync.WaitGroup
		mu          sync.Mutex
		maxInFlight int
		mismatches  []string
	)
	sampler := startGitChildSampler()
	start := time.Now()
	workers := outerConcurrency
	if workers > len(order) {
		workers = len(order)
	}
	if workers < 1 {
		workers = 1
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for key := range jobs {
				for _, turn := range groups[key] {
					execution, err := executeReplayTurn(ctx, turn, providers, turnConcurrency)
					if err != nil {
						mu.Lock()
						result.Matched = false
						mismatches = append(mismatches, err.Error())
						mu.Unlock()
						continue
					}
					tracker.record(turn, execution.Outcomes)
					if found := validateTurn(turn, execution.Outcomes); len(found) > 0 {
						mu.Lock()
						result.Matched = false
						mismatches = append(mismatches, found...)
						mu.Unlock()
					}
					mu.Lock()
					if execution.MaxInFlight > maxInFlight {
						maxInFlight = execution.MaxInFlight
					}
					mu.Unlock()
				}
			}
		}()
	}
	for _, key := range order {
		jobs <- key
	}
	close(jobs)
	wg.Wait()
	result.DurationSeconds = time.Since(start).Seconds()
	result.MaxInFlight = maxInFlight
	result.MaxGitChildren, result.GitSamplerOK = sampler.Stop()
	result.Mismatches = mismatches
	return result, nil
}

func waitForGoroutines(baseline int, timeout time.Duration) (int, bool) {
	deadline := time.Now().Add(timeout)
	for {
		runtime.GC()
		current := runtime.NumGoroutine()
		if current <= baseline+2 {
			return current, true
		}
		if time.Now().After(deadline) {
			return current, false
		}
		time.Sleep(50 * time.Millisecond)
	}
}
