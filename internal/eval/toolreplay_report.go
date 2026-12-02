// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import (
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"
)

const (
	toolReplayExpectedBatches         = 245
	toolReplayExpectedBatchCalls      = 506
	toolReplayP50Threshold            = 0.20
	toolReplayP90RatioThreshold       = 1.05
	toolReplayCumulativeThreshold     = 0.15
	toolReplayEnvelopeRegressionLimit = 0.05
	toolReplayGoroutineTolerance      = 2
)

// ToolReplayConfig records the pre-registered experiment configuration.
type ToolReplayConfig struct {
	TracePath          string   `json:"trace_path"`
	RepoCacheDir       string   `json:"repo_cache_dir"`
	WorkDir            string   `json:"work_dir,omitempty"`
	Repeat             int      `json:"repeat"`
	Warmup             int      `json:"warmup"`
	EnvelopeRepeat     int      `json:"envelope_repeat"`
	BatchConcurrencies []int    `json:"batch_concurrencies"`
	OuterConcurrency   int      `json:"outer_concurrency"`
	MaxGitProcs        int      `json:"max_git_procs"`
	Seed               int64    `json:"seed"`
	Instances          []string `json:"instances,omitempty"`
	BatchLimit         int      `json:"batch_limit,omitempty"`
	Envelope           bool     `json:"envelope"`
	GoVersion          string   `json:"go_version"`
	GitVersion         string   `json:"git_version,omitempty"`
	CPUModel           string   `json:"cpu_model,omitempty"`
	RaceTested         bool     `json:"race_tested"`
	RaceNote           string   `json:"race_note,omitempty"`
}

// ToolReplayBatchLatency is one paired serial/parallel batch observation.
type ToolReplayBatchLatency struct {
	BatchID    string             `json:"batch_id"`
	InstanceID string             `json:"instance_id"`
	FilePath   string             `json:"file_path"`
	Calls      int                `json:"calls"`
	Tools      []string           `json:"tools"`
	SerialMS   float64            `json:"serial_ms"`
	ParallelMS map[string]float64 `json:"parallel_ms,omitempty"`
	Ratios     map[string]float64 `json:"ratios,omitempty"`
	Matched    bool               `json:"matched"`
	Mismatches []string           `json:"mismatches,omitempty"`
}

// ToolReplayModeSummary aggregates one parallel candidate over all batches.
type ToolReplayModeSummary struct {
	Mode                  int     `json:"mode"`
	Batches               int     `json:"batches"`
	P50Improvement        float64 `json:"p50_improvement"`
	P90Ratio              float64 `json:"p90_ratio"`
	MeanImprovement       float64 `json:"mean_improvement"`
	CumulativeImprovement float64 `json:"cumulative_improvement"`
	SerialSeconds         float64 `json:"serial_seconds"`
	ParallelSeconds       float64 `json:"parallel_seconds"`
	RegressedBatches      int     `json:"regressed_batches"`
	MaxRatio              float64 `json:"max_ratio"`
}

// ToolReplayCorrectness separates the 506-call batch scope from the larger
// 623-call read-only scope used by the envelope/tool-share estimate.
type ToolReplayCorrectness struct {
	BatchCallsExpected    int      `json:"batch_calls_expected"`
	BatchCallsObserved    int      `json:"batch_calls_observed"`
	BatchCallsMatched     int      `json:"batch_calls_matched"`
	ReadonlyCallsExpected int      `json:"readonly_calls_expected"`
	ReadonlyCallsObserved int      `json:"readonly_calls_observed"`
	ReadonlyCallsMatched  int      `json:"readonly_calls_matched"`
	ExpectedFailures      int      `json:"expected_failures"`
	Missing               int      `json:"missing"`
	Extra                 int      `json:"extra"`
	ContentMismatches     int      `json:"content_mismatches"`
	OrderMismatches       int      `json:"order_mismatches"`
	UnexpectedErrors      int      `json:"unexpected_errors"`
	Executions            int      `json:"executions"`
	Details               []string `json:"details,omitempty"`
}

// ToolReplayEnvelopeSummary is the tool-only group-scheduling envelope. It is
// the guardrail against a micro win that disappears under real group
// concurrency, and it supplies the tool-time share R.
type ToolReplayEnvelopeSummary struct {
	Instances                 int                          `json:"instances"`
	Groups                    int                          `json:"groups"`
	Turns                     int                          `json:"turns"`
	Calls                     int                          `json:"calls"`
	SerialSeconds             float64                      `json:"serial_seconds"`
	ParallelSeconds           map[string]float64           `json:"parallel_seconds,omitempty"`
	Speedup                   map[string]float64           `json:"speedup,omitempty"`
	ToolShare                 float64                      `json:"tool_share"`
	MedianToolShare           float64                      `json:"median_tool_share"`
	TheoreticalOverallSpeedup map[string]float64           `json:"theoretical_overall_speedup,omitempty"`
	MaxGitChildren            int                          `json:"max_git_children"`
	MaxGitProcs               int                          `json:"max_git_procs"`
	GitSamplerOK              bool                         `json:"git_sampler_ok"`
	Matched                   bool                         `json:"matched"`
	PerInstance               []ToolReplayEnvelopeInstance `json:"per_instance,omitempty"`
}

// ToolReplayEnvelopeInstance is one PR's tool critical-path estimate. The R
// value here is the share of that PR's original review wall time accounted for
// by the replayed read-only tool critical path.
type ToolReplayEnvelopeInstance struct {
	InstanceID                string             `json:"instance_id"`
	Groups                    int                `json:"groups"`
	Turns                     int                `json:"turns"`
	Calls                     int                `json:"calls"`
	RunElapsedSeconds         float64            `json:"run_elapsed_seconds"`
	SerialSeconds             float64            `json:"serial_seconds"`
	ParallelSeconds           map[string]float64 `json:"parallel_seconds,omitempty"`
	Speedup                   map[string]float64 `json:"speedup,omitempty"`
	ToolShare                 float64            `json:"tool_share"`
	TheoreticalOverallSpeedup map[string]float64 `json:"theoretical_overall_speedup,omitempty"`
	MaxGitChildren            int                `json:"max_git_children"`
	Matched                   bool               `json:"matched"`
}

// ToolReplayVerdict is the pre-registered decision.
type ToolReplayVerdict struct {
	Decision          string             `json:"decision"`
	ChosenConcurrency int                `json:"chosen_concurrency,omitempty"`
	Gates             map[string]bool    `json:"gates"`
	Reasons           []string           `json:"reasons,omitempty"`
	Thresholds        map[string]float64 `json:"thresholds"`
}

// ToolReplayReport is the CLI document.
type ToolReplayReport struct {
	Schema         string                    `json:"schema"`
	GeneratedAt    time.Time                 `json:"generated_at"`
	Config         ToolReplayConfig          `json:"config"`
	Coverage       ToolReplayCoverage        `json:"coverage"`
	Correctness    ToolReplayCorrectness     `json:"correctness"`
	Batches        []ToolReplayBatchLatency  `json:"batches"`
	Modes          []ToolReplayModeSummary   `json:"modes"`
	Envelope       ToolReplayEnvelopeSummary `json:"envelope"`
	GoroutineDelta int                       `json:"goroutine_delta"`
	Verdict        ToolReplayVerdict         `json:"verdict"`
}

type correctnessCall struct {
	turn  ToolReplayTurn
	index int
}

type correctnessTracker struct {
	mu sync.Mutex

	expected         map[string]correctnessCall
	observed         map[string]bool
	failed           map[string]bool
	failedContent    map[string]bool
	failedOrder      map[string]bool
	failedUnexpected map[string]bool
	extra            int
	executions       int
	details          []string
}

func newCorrectnessTracker(turns []ToolReplayTurn) *correctnessTracker {
	tracker := &correctnessTracker{
		expected:         map[string]correctnessCall{},
		observed:         map[string]bool{},
		failed:           map[string]bool{},
		failedContent:    map[string]bool{},
		failedOrder:      map[string]bool{},
		failedUnexpected: map[string]bool{},
	}
	for _, turn := range turns {
		for i := range turn.Calls {
			tracker.expected[correctnessKey(turn.ID, i)] = correctnessCall{turn: turn, index: i}
		}
	}
	return tracker
}

func correctnessKey(turnID string, index int) string {
	return turnID + "/" + strconv.Itoa(index)
}

func (t *correctnessTracker) record(turn ToolReplayTurn, outcomes []ToolReplayOutcome) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.executions += len(outcomes)
	if len(outcomes) != len(turn.Calls) {
		t.addDetailLocked(fmt.Sprintf("%s: outcome count %d != call count %d", turn.ID, len(outcomes), len(turn.Calls)))
	}
	for i := 0; i < len(turn.Calls) && i < len(outcomes); i++ {
		key := correctnessKey(turn.ID, i)
		if _, ok := t.expected[key]; !ok {
			t.extra++
			continue
		}
		t.observed[key] = true
		call := turn.Calls[i]
		outcome := outcomes[i]
		if outcome.CallID != call.ID {
			t.failed[key] = true
			t.failedOrder[key] = true
			t.addDetailLocked(fmt.Sprintf("%s: call order mismatch: got %q want %q", turn.ID, outcome.CallID, call.ID))
		}
		expected := turn.Recorded[i]
		if expected.OK != outcome.OK {
			t.failed[key] = true
			if expected.OK && !outcome.OK {
				t.failedUnexpected[key] = true
			}
			t.addDetailLocked(fmt.Sprintf("%s/%s: ok mismatch: got %t want %t", turn.ID, call.Name, outcome.OK, expected.OK))
			continue
		}
		actual := outcome.Content
		if !outcome.OK {
			actual = outcome.Err
		}
		if actual != expected.Result {
			t.failed[key] = true
			t.failedContent[key] = true
			t.addDetailLocked(fmt.Sprintf("%s/%s: content mismatch: got %s want %s",
				turn.ID, call.Name, truncateForReport(actual), truncateForReport(expected.Result)))
		}
	}
}

func (t *correctnessTracker) addDetailLocked(detail string) {
	const limit = 20
	if len(t.details) < limit {
		t.details = append(t.details, detail)
	}
}

type correctnessSummary struct {
	expected         int
	observed         int
	matched          int
	expectedFailures int
	extra            int
	contentMismatch  int
	orderMismatch    int
	unexpectedErrors int
	executions       int
	details          []string
}

func (t *correctnessTracker) summary() correctnessSummary {
	if t == nil {
		return correctnessSummary{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	summary := correctnessSummary{
		expected:         len(t.expected),
		observed:         len(t.observed),
		extra:            t.extra,
		contentMismatch:  len(t.failedContent),
		orderMismatch:    len(t.failedOrder),
		unexpectedErrors: len(t.failedUnexpected),
		executions:       t.executions,
		details:          append([]string(nil), t.details...),
	}
	for key, call := range t.expected {
		if !call.turn.Recorded[call.index].OK {
			summary.expectedFailures++
		}
		if t.observed[key] && !t.failed[key] {
			summary.matched++
		}
	}
	return summary
}

func combineCorrectness(batch, readonly correctnessSummary) ToolReplayCorrectness {
	return ToolReplayCorrectness{
		BatchCallsExpected:    batch.expected,
		BatchCallsObserved:    batch.observed,
		BatchCallsMatched:     batch.matched,
		ReadonlyCallsExpected: readonly.expected,
		ReadonlyCallsObserved: readonly.observed,
		ReadonlyCallsMatched:  readonly.matched,
		ExpectedFailures:      readonly.expectedFailures,
		Missing:               batch.expected - batch.observed,
		Extra:                 batch.extra,
		ContentMismatches:     readonly.contentMismatch,
		OrderMismatches:       readonly.orderMismatch,
		UnexpectedErrors:      readonly.unexpectedErrors,
		Executions:            batch.executions + readonly.executions,
		Details:               readonly.details,
	}
}

func medianFloat(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 0 {
		return (sorted[mid-1] + sorted[mid]) / 2
	}
	return sorted[mid]
}

func percentileFloat(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[len(sorted)-1]
	}
	position := p * float64(len(sorted)-1)
	lower := int(position)
	upper := lower + 1
	if upper >= len(sorted) {
		return sorted[lower]
	}
	fraction := position - float64(lower)
	return sorted[lower]*(1-fraction) + sorted[upper]*fraction
}

func meanFloat(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	var sum float64
	for _, value := range values {
		sum += value
	}
	return sum / float64(len(values))
}

func summarizeModes(samples []batchSample, modes []int, repeat int) ([]ToolReplayModeSummary, []ToolReplayBatchLatency) {
	var latencies []ToolReplayBatchLatency
	valid := make([]batchSample, 0, len(samples))
	for _, sample := range samples {
		tools := make([]string, 0, len(sample.Turn.Calls))
		for _, call := range sample.Turn.Calls {
			tools = append(tools, call.Name)
		}
		latency := ToolReplayBatchLatency{
			BatchID:    sample.Turn.ID,
			InstanceID: sample.Turn.InstanceID,
			FilePath:   sample.Turn.FilePath,
			Calls:      len(sample.Turn.Calls),
			Tools:      tools,
			Matched:    sample.Valid,
			Mismatches: sample.Mismatches,
		}
		if sample.Valid && len(sample.Serial) == repeat {
			latency.SerialMS = medianFloat(sample.Serial)
			latency.ParallelMS = map[string]float64{}
			latency.Ratios = map[string]float64{}
			allModes := true
			for _, mode := range modes {
				if mode == 1 {
					continue
				}
				values := sample.Modes[mode]
				if len(values) != repeat {
					allModes = false
					break
				}
				par := medianFloat(values)
				key := strconv.Itoa(mode)
				latency.ParallelMS[key] = par
				if latency.SerialMS > 0 {
					latency.Ratios[key] = par / latency.SerialMS
				}
			}
			if allModes {
				valid = append(valid, sample)
			}
		}
		latencies = append(latencies, latency)
	}

	summaries := make([]ToolReplayModeSummary, 0, len(modes))
	for _, mode := range modes {
		if mode == 1 {
			continue
		}
		summary := ToolReplayModeSummary{Mode: mode}
		var (
			improvements []float64
			ratios       []float64
			cumSerial    []float64
			cumParallel  []float64
		)
		cumSerial = make([]float64, repeat)
		cumParallel = make([]float64, repeat)
		for _, sample := range valid {
			serialMedian := medianFloat(sample.Serial)
			parallelMedian := medianFloat(sample.Modes[mode])
			if serialMedian <= 0 {
				continue
			}
			ratio := parallelMedian / serialMedian
			ratios = append(ratios, ratio)
			improvements = append(improvements, 1-ratio)
			if ratio > 1 {
				summary.RegressedBatches++
			}
			if ratio > summary.MaxRatio {
				summary.MaxRatio = ratio
			}
			for rep := 0; rep < repeat; rep++ {
				cumSerial[rep] += sample.Serial[rep]
				cumParallel[rep] += sample.Modes[mode][rep]
			}
		}
		if len(ratios) == 0 {
			summaries = append(summaries, summary)
			continue
		}
		summary.Batches = len(ratios)
		summary.P50Improvement = medianFloat(improvements)
		summary.P90Ratio = percentileFloat(ratios, 0.90)
		summary.MeanImprovement = meanFloat(improvements)
		serialSeconds := medianFloat(cumSerial) / 1000
		parallelSeconds := medianFloat(cumParallel) / 1000
		summary.SerialSeconds = serialSeconds
		summary.ParallelSeconds = parallelSeconds
		if serialSeconds > 0 {
			summary.CumulativeImprovement = 1 - parallelSeconds/serialSeconds
		}
		summaries = append(summaries, summary)
	}
	return summaries, latencies
}

func summarizeEnvelope(results []envelopeResult, maxGitProcs int) ToolReplayEnvelopeSummary {
	summary := ToolReplayEnvelopeSummary{
		MaxGitProcs:               maxGitProcs,
		ParallelSeconds:           map[string]float64{},
		Speedup:                   map[string]float64{},
		TheoreticalOverallSpeedup: map[string]float64{},
		Matched:                   true,
	}
	serialByInstance := map[string]envelopeResult{}
	parallelByMode := map[int]float64{}
	parallelByInstance := map[string]map[int]float64{}
	shares := []float64{}
	for _, result := range results {
		if result.Mode == 1 {
			serialByInstance[result.InstanceID] = result
			summary.SerialSeconds += result.DurationSeconds
			summary.Groups += result.Groups
			summary.Turns += result.Turns
			summary.Calls += result.Calls
			if result.RunElapsedSeconds > 0 {
				shares = append(shares, result.DurationSeconds/result.RunElapsedSeconds)
			}
		} else {
			parallelByMode[result.Mode] += result.DurationSeconds
			if parallelByInstance[result.InstanceID] == nil {
				parallelByInstance[result.InstanceID] = map[int]float64{}
			}
			parallelByInstance[result.InstanceID][result.Mode] += result.DurationSeconds
		}
		if !result.Matched {
			summary.Matched = false
		}
		if result.MaxGitChildren > summary.MaxGitChildren {
			summary.MaxGitChildren = result.MaxGitChildren
		}
		if result.GitSamplerOK {
			summary.GitSamplerOK = true
		}
	}
	summary.Instances = len(serialByInstance)
	var runElapsed float64
	for _, result := range serialByInstance {
		runElapsed += result.RunElapsedSeconds
	}
	if runElapsed > 0 {
		summary.ToolShare = summary.SerialSeconds / runElapsed
	}
	summary.MedianToolShare = medianFloat(shares)
	for mode, duration := range parallelByMode {
		key := strconv.Itoa(mode)
		summary.ParallelSeconds[key] = duration
		if duration > 0 {
			speedup := summary.SerialSeconds / duration
			summary.Speedup[key] = speedup
			if summary.ToolShare > 0 && speedup > 0 {
				summary.TheoreticalOverallSpeedup[key] = 1 / ((1 - summary.ToolShare) + summary.ToolShare/speedup)
			}
		}
	}
	for instanceID, serial := range serialByInstance {
		detail := ToolReplayEnvelopeInstance{
			InstanceID:                instanceID,
			Groups:                    serial.Groups,
			Turns:                     serial.Turns,
			Calls:                     serial.Calls,
			RunElapsedSeconds:         serial.RunElapsedSeconds,
			SerialSeconds:             serial.DurationSeconds,
			ParallelSeconds:           map[string]float64{},
			Speedup:                   map[string]float64{},
			TheoreticalOverallSpeedup: map[string]float64{},
			MaxGitChildren:            serial.MaxGitChildren,
			Matched:                   serial.Matched,
		}
		if detail.RunElapsedSeconds > 0 {
			detail.ToolShare = detail.SerialSeconds / detail.RunElapsedSeconds
		}
		for mode, parallel := range parallelByInstance[instanceID] {
			key := strconv.Itoa(mode)
			detail.ParallelSeconds[key] = parallel
			if parallel > 0 {
				speedup := detail.SerialSeconds / parallel
				detail.Speedup[key] = speedup
				if detail.ToolShare > 0 && speedup > 0 {
					detail.TheoreticalOverallSpeedup[key] = 1 / ((1 - detail.ToolShare) + detail.ToolShare/speedup)
				}
			}
		}
		summary.PerInstance = append(summary.PerInstance, detail)
	}
	sort.Slice(summary.PerInstance, func(i, j int) bool {
		return summary.PerInstance[i].InstanceID < summary.PerInstance[j].InstanceID
	})
	return summary
}

func envelopeForMode(summary ToolReplayEnvelopeSummary, mode int) (serial, parallel float64, ok bool) {
	if summary.SerialSeconds <= 0 {
		return 0, 0, false
	}
	key := strconv.Itoa(mode)
	parallel, ok = summary.ParallelSeconds[key]
	if !ok || parallel <= 0 {
		return 0, 0, false
	}
	return summary.SerialSeconds, parallel, true
}

func evaluateVerdict(cfg ToolReplayConfig, coverage ToolReplayCoverage, correctness ToolReplayCorrectness, modes []ToolReplayModeSummary, envelope ToolReplayEnvelopeSummary, goroutineDelta int) ToolReplayVerdict {
	verdict := ToolReplayVerdict{
		Decision: "INCONCLUSIVE",
		Gates:    map[string]bool{},
		Thresholds: map[string]float64{
			"p50_improvement":        toolReplayP50Threshold,
			"p90_ratio":              toolReplayP90RatioThreshold,
			"cumulative_improvement": toolReplayCumulativeThreshold,
			"envelope_regression":    toolReplayEnvelopeRegressionLimit,
			"goroutine_tolerance":    float64(toolReplayGoroutineTolerance),
		},
	}
	coverageOK := coverage.PureReadonlyBatches == toolReplayExpectedBatches &&
		coverage.PureReadonlyBatchCalls == toolReplayExpectedBatchCalls &&
		coverage.ExcludedBatches == 0 && coverage.MissingResults == 0 &&
		coverage.PairingErrors == 0 && len(coverage.SessionErrors) == 0 &&
		len(coverage.BuildErrors) == 0
	verdict.Gates["coverage"] = coverageOK
	if !coverageOK {
		verdict.Reasons = append(verdict.Reasons, fmt.Sprintf(
			"coverage: batches %d/%d, calls %d/%d, excluded %d, missing %d, pairing errors %d",
			coverage.PureReadonlyBatches, toolReplayExpectedBatches,
			coverage.PureReadonlyBatchCalls, toolReplayExpectedBatchCalls,
			coverage.ExcludedBatches, coverage.MissingResults, coverage.PairingErrors))
	}

	correctnessOK := correctness.BatchCallsExpected == toolReplayExpectedBatchCalls &&
		correctness.BatchCallsObserved == toolReplayExpectedBatchCalls &&
		correctness.BatchCallsMatched == toolReplayExpectedBatchCalls &&
		correctness.Missing == 0 && correctness.Extra == 0 &&
		correctness.ContentMismatches == 0 && correctness.OrderMismatches == 0 &&
		correctness.UnexpectedErrors == 0
	verdict.Gates["correctness"] = correctnessOK
	if !correctnessOK {
		verdict.Reasons = append(verdict.Reasons, fmt.Sprintf(
			"correctness: batch calls %d expected/%d observed/%d matched, missing %d, extra %d, content %d, order %d, unexpected errors %d",
			correctness.BatchCallsExpected, correctness.BatchCallsObserved, correctness.BatchCallsMatched,
			correctness.Missing, correctness.Extra, correctness.ContentMismatches,
			correctness.OrderMismatches, correctness.UnexpectedErrors))
	}

	byMode := map[int]ToolReplayModeSummary{}
	for _, summary := range modes {
		byMode[summary.Mode] = summary
	}
	candidates := make([]int, 0, len(modes))
	for _, summary := range modes {
		if summary.Mode > 1 {
			candidates = append(candidates, summary.Mode)
		}
	}
	sort.Ints(candidates)
	chosen := 0
	for _, mode := range candidates {
		summary := byMode[mode]
		p50OK := summary.P50Improvement >= toolReplayP50Threshold
		p90OK := summary.P90Ratio <= toolReplayP90RatioThreshold
		cumulativeOK := summary.CumulativeImprovement >= toolReplayCumulativeThreshold
		serial, parallel, envelopeOK := envelopeForMode(envelope, mode)
		if serial > 0 {
			envelopeOK = envelopeOK && parallel <= serial*(1+toolReplayEnvelopeRegressionLimit) && envelope.Matched
		}
		verdict.Gates[fmt.Sprintf("mode_%d_p50", mode)] = p50OK
		verdict.Gates[fmt.Sprintf("mode_%d_p90", mode)] = p90OK
		verdict.Gates[fmt.Sprintf("mode_%d_cumulative", mode)] = cumulativeOK
		verdict.Gates[fmt.Sprintf("mode_%d_envelope", mode)] = envelopeOK
		if p50OK && p90OK && cumulativeOK && envelopeOK {
			chosen = mode
			break
		}
	}
	verdict.ChosenConcurrency = chosen
	if chosen == 0 {
		for _, mode := range candidates {
			summary := byMode[mode]
			verdict.Reasons = append(verdict.Reasons, fmt.Sprintf(
				"mode %d: p50 %.3f (<%.2f), p90 ratio %.3f (>%.2f), cumulative %.3f (<%.2f)",
				mode, summary.P50Improvement, toolReplayP50Threshold,
				summary.P90Ratio, toolReplayP90RatioThreshold,
				summary.CumulativeImprovement, toolReplayCumulativeThreshold))
		}
	}

	resourceOK := envelope.GitSamplerOK && envelope.MaxGitChildren <= cfg.MaxGitProcs
	verdict.Gates["git_resources"] = resourceOK
	if !resourceOK {
		verdict.Reasons = append(verdict.Reasons, fmt.Sprintf(
			"git resources: max children %d (limit %d), sampler supported %t",
			envelope.MaxGitChildren, cfg.MaxGitProcs, envelope.GitSamplerOK))
	}
	goroutineOK := goroutineDelta <= toolReplayGoroutineTolerance
	verdict.Gates["goroutines"] = goroutineOK
	if !goroutineOK {
		verdict.Reasons = append(verdict.Reasons, fmt.Sprintf(
			"goroutines: delta %d (tolerance %d)", goroutineDelta, toolReplayGoroutineTolerance))
	}
	verdict.Gates["race"] = cfg.RaceTested
	if !cfg.RaceTested {
		verdict.Reasons = append(verdict.Reasons, "race detector was not run: "+cfg.RaceNote)
	}

	switch {
	case !coverageOK:
		verdict.Decision = "INCONCLUSIVE"
	case !correctnessOK || chosen == 0 || !resourceOK || !goroutineOK:
		verdict.Decision = "NO_GO"
	case !cfg.RaceTested:
		verdict.Decision = "INCONCLUSIVE"
	default:
		verdict.Decision = "GO"
	}
	if verdict.Decision == "GO" {
		verdict.Reasons = append(verdict.Reasons, fmt.Sprintf("all pre-registered gates passed; chosen concurrency %d", chosen))
	}
	return verdict
}
