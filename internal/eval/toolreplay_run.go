// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// ToolReplayOptions is the CLI-facing replay configuration.
type ToolReplayOptions struct {
	TracePath          string
	RepoCacheDir       string
	WorkDir            string
	KeepWork           bool
	Repeat             int
	Warmup             int
	EnvelopeRepeat     int
	BatchConcurrencies []int
	OuterConcurrency   int
	MaxGitProcs        int
	Seed               int64
	Instances          []string
	BatchLimit         int
	Envelope           bool
	ExtractOnly        bool
	RaceTested         bool
	RaceNote           string
}

// RunToolReplay executes the offline read-only tool replay. It never creates
// an LLM client or sends network requests; all work is local git and file I/O.
func RunToolReplay(ctx context.Context, opts ToolReplayOptions, progress io.Writer) (ToolReplayReport, error) {
	opts = normalizeToolReplayOptions(opts)
	if err := validateToolReplayOptions(opts); err != nil {
		return ToolReplayReport{}, err
	}
	logf := func(format string, args ...any) {
		if progress != nil {
			fmt.Fprintf(progress, format+"\n", args...)
		}
	}

	data, err := os.ReadFile(opts.TracePath)
	if err != nil {
		return ToolReplayReport{}, fmt.Errorf("read trace %s: %w", opts.TracePath, err)
	}
	var trace TraceReport
	if err := json.Unmarshal(data, &trace); err != nil {
		return ToolReplayReport{}, fmt.Errorf("parse trace %s: %w", opts.TracePath, err)
	}
	if len(trace.Runs) == 0 {
		return ToolReplayReport{}, fmt.Errorf("trace %s has no runs", opts.TracePath)
	}
	runs := filterTraceRuns(trace.Runs, opts.Instances)
	if len(runs) == 0 {
		return ToolReplayReport{}, fmt.Errorf("no trace runs matched --instance")
	}
	extraction, err := ExtractToolReplayTurns(runs)
	if err != nil {
		logf("[tool-replay] extraction error: %v", err)
		return ToolReplayReport{}, err
	}
	coverage := extraction.Coverage
	logf("[tool-replay] sessions=%d turns=%d batches=%d/%d calls=%d/%d mixed=%d",
		coverage.Sessions, len(extraction.Turns),
		coverage.PureReadonlyBatches, toolReplayExpectedBatches,
		coverage.PureReadonlyBatchCalls, toolReplayExpectedBatchCalls,
		coverage.MixedTurns)
	if len(coverage.SessionErrors) > 0 {
		logf("[tool-replay] session errors: %v", coverage.SessionErrors)
	}
	if opts.ExtractOnly {
		return ToolReplayReport{
			Schema:      "ocr.eval-tool-replay/v1",
			GeneratedAt: time.Now().UTC(),
			Config:      toolReplayConfig(opts, opts.RepoCacheDir),
			Coverage:    coverage,
			Verdict: ToolReplayVerdict{
				Decision: "EXTRACT_ONLY",
				Reasons:  []string{"extraction only; no checkout, replay, or timing was performed"},
			},
		}, nil
	}

	repoCache := opts.RepoCacheDir
	if repoCache == "" {
		if cacheDir, cacheErr := os.UserCacheDir(); cacheErr == nil {
			repoCache = filepath.Join(cacheDir, "opencodereview", "eval", "repos")
		}
	}
	preparer, err := NewPreparer(PreparerConfig{
		RepoCacheDir: repoCache,
		WorkDir:      opts.WorkDir,
		KeepWork:     opts.KeepWork,
	})
	if err != nil {
		return ToolReplayReport{}, err
	}
	defer preparer.Close()
	if opts.KeepWork {
		logf("[tool-replay] keeping scratch work dir: %s", preparer.WorkDir())
	}

	turnsByInstance := map[string][]ToolReplayTurn{}
	var instanceOrder []string
	for _, turn := range extraction.Turns {
		if _, ok := turnsByInstance[turn.InstanceID]; !ok {
			instanceOrder = append(instanceOrder, turn.InstanceID)
		}
		turnsByInstance[turn.InstanceID] = append(turnsByInstance[turn.InstanceID], turn)
	}

	var microTurns []ToolReplayTurn
	var readonlyTurns []ToolReplayTurn
	for _, turn := range extraction.Turns {
		if !turn.AllReadOnly() || !turn.AllRecorded() {
			continue
		}
		readonlyTurns = append(readonlyTurns, turn)
		if turn.Batch() {
			microTurns = append(microTurns, turn)
		}
	}
	microTracker := newCorrectnessTracker(microTurns)
	readonlyTracker := newCorrectnessTracker(readonlyTurns)

	var (
		samples         []batchSample
		envelopeResults []envelopeResult
		batchIndex      int
	)
	baselineGoroutines := runtime.NumGoroutine()
	for _, instanceID := range instanceOrder {
		if err := ctx.Err(); err != nil {
			return ToolReplayReport{}, err
		}
		turns := turnsByInstance[instanceID]
		if len(turns) == 0 {
			continue
		}
		first := turns[0]
		logf("[tool-replay] instance %s (%s..%s)", instanceID, shortHash(first.BaseCommit), shortHash(first.HeadCommit))
		prepared, prepErr := preparer.Prepare(ctx, Instance{
			ID:         instanceID,
			Repo:       first.Repo,
			BaseCommit: first.BaseCommit,
			HeadCommit: first.HeadCommit,
		})
		if prepErr != nil {
			coverage.BuildErrors = append(coverage.BuildErrors, fmt.Sprintf("%s: %v", instanceID, prepErr))
			logf("[tool-replay] prepare failed: %v", prepErr)
			continue
		}
		providers, providerErr := newToolReplayProviders(ctx, prepared.Dir, first.BaseCommit, first.HeadCommit, opts.MaxGitProcs)
		if providerErr != nil {
			coverage.BuildErrors = append(coverage.BuildErrors, fmt.Sprintf("%s: %v", instanceID, providerErr))
			logf("[tool-replay] provider setup failed: %v", providerErr)
			_ = prepared.Close()
			continue
		}

		instanceBatches := 0
		for _, turn := range turns {
			if !turn.Batch() || !turn.AllReadOnly() || !turn.AllRecorded() {
				continue
			}
			if opts.BatchLimit > 0 && instanceBatches >= opts.BatchLimit {
				break
			}
			sample := measureBatch(ctx, turn, providers, batchRunConfig{
				Modes:  opts.BatchConcurrencies,
				Repeat: opts.Repeat,
				Warmup: opts.Warmup,
				Seed:   opts.Seed,
				Index:  batchIndex,
			}, microTracker)
			batchIndex++
			instanceBatches++
			samples = append(samples, sample)
			if !sample.Valid {
				logf("[tool-replay]   batch %s mismatch: %v", turn.ID, sample.Mismatches)
			}
			if batchIndex%10 == 0 {
				logf("[tool-replay]   timed %d batches", batchIndex)
			}
		}

		if opts.Envelope {
			var instanceReadonly []ToolReplayTurn
			for _, turn := range turns {
				if turn.AllReadOnly() && turn.AllRecorded() {
					instanceReadonly = append(instanceReadonly, turn)
				}
			}
			if len(instanceReadonly) > 0 {
				for _, mode := range opts.BatchConcurrencies {
					durations := make([]float64, 0, opts.EnvelopeRepeat)
					var last envelopeResult
					ok := true
					for rep := 0; rep < opts.EnvelopeRepeat; rep++ {
						result, envelopeErr := replayEnvelope(ctx, instanceID, instanceReadonly, providers, opts.OuterConcurrency, mode, readonlyTracker)
						if envelopeErr != nil {
							coverage.BuildErrors = append(coverage.BuildErrors, fmt.Sprintf("%s envelope %d: %v", instanceID, mode, envelopeErr))
							logf("[tool-replay] envelope %s mode %d failed: %v", instanceID, mode, envelopeErr)
							ok = false
							break
						}
						durations = append(durations, result.DurationSeconds)
						last = result
					}
					if ok && len(durations) > 0 {
						last.DurationSeconds = medianFloat(durations)
						envelopeResults = append(envelopeResults, last)
					}
				}
				logf("[tool-replay]   envelope: %d turns, %d groups", len(instanceReadonly), envelopeResultGroups(instanceReadonly))
			}
		}
		if closeErr := prepared.Close(); closeErr != nil {
			logf("[tool-replay] close checkout %s: %v", instanceID, closeErr)
		}
	}

	afterGoroutines, goroutineOK := waitForGoroutines(baselineGoroutines, 5*time.Second)
	if !goroutineOK {
		logf("[tool-replay] goroutine leak? before=%d after=%d", baselineGoroutines, afterGoroutines)
	}
	modeSummaries, latencies := summarizeModes(samples, opts.BatchConcurrencies, opts.Repeat)
	correctness := combineCorrectness(microTracker.summary(), readonlyTracker.summary())
	envelopeSummary := summarizeEnvelope(envelopeResults, opts.MaxGitProcs)
	cfg := toolReplayConfig(opts, repoCache)
	verdict := evaluateVerdict(cfg, coverage, correctness, modeSummaries, envelopeSummary, afterGoroutines-baselineGoroutines)
	report := ToolReplayReport{
		Schema:         "ocr.eval-tool-replay/v1",
		GeneratedAt:    time.Now().UTC(),
		Config:         cfg,
		Coverage:       coverage,
		Correctness:    correctness,
		Batches:        latencies,
		Modes:          modeSummaries,
		Envelope:       envelopeSummary,
		GoroutineDelta: afterGoroutines - baselineGoroutines,
		Verdict:        verdict,
	}
	return report, nil
}

func normalizeToolReplayOptions(opts ToolReplayOptions) ToolReplayOptions {
	if opts.Repeat == 0 {
		opts.Repeat = 5
	}
	if opts.EnvelopeRepeat == 0 {
		opts.EnvelopeRepeat = 3
	}
	if len(opts.BatchConcurrencies) == 0 {
		opts.BatchConcurrencies = []int{1, 2, 4}
	}
	if opts.OuterConcurrency == 0 {
		opts.OuterConcurrency = 4
	}
	if opts.MaxGitProcs == 0 {
		opts.MaxGitProcs = 16
	}
	if opts.Seed == 0 {
		opts.Seed = 42
	}
	if opts.EnvelopeRepeat < 1 {
		opts.EnvelopeRepeat = 1
	}
	return opts
}

func validateToolReplayOptions(opts ToolReplayOptions) error {
	if strings.TrimSpace(opts.TracePath) == "" {
		return fmt.Errorf("--trace is required")
	}
	if opts.Repeat < 1 {
		return fmt.Errorf("--repeat must be positive")
	}
	if opts.Warmup < 0 {
		return fmt.Errorf("--warmup must be non-negative")
	}
	if opts.OuterConcurrency < 1 {
		return fmt.Errorf("--outer-concurrency must be positive")
	}
	if opts.MaxGitProcs < 1 {
		return fmt.Errorf("--max-git-procs must be positive")
	}
	hasParallel := false
	for _, mode := range opts.BatchConcurrencies {
		if mode < 1 {
			return fmt.Errorf("--batch-concurrency values must be positive")
		}
		if mode > 1 {
			hasParallel = true
		}
	}
	if !hasParallel {
		return fmt.Errorf("--batch-concurrency must include at least one value > 1")
	}
	return nil
}

func filterTraceRuns(runs []TraceRun, instances []string) []TraceRun {
	if len(instances) == 0 {
		return runs
	}
	want := map[string]bool{}
	for _, instance := range instances {
		want[strings.TrimSpace(instance)] = true
	}
	var filtered []TraceRun
	for _, run := range runs {
		if want[run.InstanceID] {
			filtered = append(filtered, run)
		}
	}
	return filtered
}

func envelopeResultGroups(turns []ToolReplayTurn) int {
	groups := map[string]bool{}
	for _, turn := range turns {
		groups[turn.FilePath] = true
	}
	return len(groups)
}

func toolReplayConfig(opts ToolReplayOptions, repoCache string) ToolReplayConfig {
	return ToolReplayConfig{
		TracePath:          opts.TracePath,
		RepoCacheDir:       repoCache,
		WorkDir:            opts.WorkDir,
		Repeat:             opts.Repeat,
		Warmup:             opts.Warmup,
		EnvelopeRepeat:     opts.EnvelopeRepeat,
		BatchConcurrencies: append([]int(nil), opts.BatchConcurrencies...),
		OuterConcurrency:   opts.OuterConcurrency,
		MaxGitProcs:        opts.MaxGitProcs,
		Seed:               opts.Seed,
		Instances:          append([]string(nil), opts.Instances...),
		BatchLimit:         opts.BatchLimit,
		Envelope:           opts.Envelope,
		GoVersion:          runtime.Version(),
		GitVersion:         gitVersion(),
		CPUModel:           cpuModel(),
		RaceTested:         opts.RaceTested,
		RaceNote:           opts.RaceNote,
	}
}

func gitVersion() string {
	out, err := exec.Command("git", "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func cpuModel() string {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "model name") {
			_, value, ok := strings.Cut(line, ":")
			if ok {
				return strings.TrimSpace(value)
			}
		}
	}
	return ""
}

func encodeToolReplayReport(report ToolReplayReport) ([]byte, error) {
	return json.MarshalIndent(report, "", "  ")
}

// sortModes returns a sorted copy; callers keep the configured order only for
// output readability, while candidate selection must be deterministic.
func sortModes(modes []int) []int {
	out := append([]int(nil), modes...)
	sort.Ints(out)
	return out
}
