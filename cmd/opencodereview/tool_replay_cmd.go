// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/alibaba/open-code-review/internal/eval"
	"github.com/spf13/cobra"
)

type toolReplayCLIOptions struct {
	tracePath        string
	repoCacheDir     string
	workDir          string
	keepWork         bool
	repeat           int
	warmup           int
	envelopeRepeat   int
	batchConcurrency []string
	outerConcurrency int
	maxGitProcs      int
	seed             int64
	instances        []string
	batchLimit       int
	envelope         bool
	extractOnly      bool
	outputPath       string
	raceTested       bool
	raceNote         string
}

var toolReplayOpts toolReplayCLIOptions

var evalToolReplayCmd = &cobra.Command{
	Use:   "tool-replay",
	Short: "Replay read-only tool calls offline to measure batch parallelism",
	Long: `Replay the read-only tool calls from the 20-PR baseline sessions against
real checkouts and the production tool providers, without any LLM calls.

The command extracts multi-call read-only turns, reconstructs each PR checkout
from the repository cache, and compares serial execution with bounded parallel
execution. It verifies every result byte-for-byte against the session trace,
then emits the pre-registered Go/No-Go verdict.

It also replays all read-only turns in a group-affinity envelope to estimate the
tool critical-path share of the original review run.`,
	Example: `  # Pilot: three representative PRs, byte-identical output required
  ocr eval tool-replay --trace eval-results/w4-runtime-trace.json \
    --instance astral-sh__uv-pr11088@ed57db2,bluewave-labs__Checkmate-pr2883@32b54dd,gofr-dev__gofr-pr1355@dc0b3e6 \
    --repeat 3 --warmup 1 -o eval-results/w5-runtime-replay-pilot.json

  # Full replay
  ocr eval tool-replay --trace eval-results/w4-runtime-trace.json \
    --repeat 5 --warmup 1 --batch-concurrency 1,2,4 --envelope \
    -o eval-results/w5-runtime-replay.json`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		modes, err := parseBatchConcurrencies(toolReplayOpts.batchConcurrency)
		if err != nil {
			return err
		}
		report, err := eval.RunToolReplay(cmd.Context(), eval.ToolReplayOptions{
			TracePath:          toolReplayOpts.tracePath,
			RepoCacheDir:       toolReplayOpts.repoCacheDir,
			WorkDir:            toolReplayOpts.workDir,
			KeepWork:           toolReplayOpts.keepWork,
			Repeat:             toolReplayOpts.repeat,
			Warmup:             toolReplayOpts.warmup,
			EnvelopeRepeat:     toolReplayOpts.envelopeRepeat,
			BatchConcurrencies: modes,
			OuterConcurrency:   toolReplayOpts.outerConcurrency,
			MaxGitProcs:        toolReplayOpts.maxGitProcs,
			Seed:               toolReplayOpts.seed,
			Instances:          toolReplayOpts.instances,
			BatchLimit:         toolReplayOpts.batchLimit,
			Envelope:           toolReplayOpts.envelope,
			ExtractOnly:        toolReplayOpts.extractOnly,
			RaceTested:         toolReplayOpts.raceTested,
			RaceNote:           toolReplayOpts.raceNote,
		}, os.Stderr)
		if err != nil {
			return err
		}
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		data = append(data, '\n')
		if toolReplayOpts.outputPath == "" || toolReplayOpts.outputPath == "-" {
			if _, err := os.Stdout.Write(data); err != nil {
				return err
			}
		} else if err := os.WriteFile(toolReplayOpts.outputPath, data, 0o644); err != nil {
			return fmt.Errorf("write replay report: %w", err)
		}
		fmt.Fprintf(os.Stderr, "[tool-replay] verdict=%s chosen_concurrency=%d\n",
			report.Verdict.Decision, report.Verdict.ChosenConcurrency)
		for _, reason := range report.Verdict.Reasons {
			fmt.Fprintf(os.Stderr, "[tool-replay]   %s\n", reason)
		}
		return nil
	},
}

func parseBatchConcurrencies(raw []string) ([]int, error) {
	seen := map[int]bool{}
	var modes []int
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			mode, err := strconv.Atoi(part)
			if err != nil || mode < 1 {
				return nil, fmt.Errorf("--batch-concurrency: invalid value %q", part)
			}
			if !seen[mode] {
				seen[mode] = true
				modes = append(modes, mode)
			}
		}
	}
	if len(modes) == 0 {
		return nil, fmt.Errorf("--batch-concurrency must not be empty")
	}
	return modes, nil
}

func init() {
	evalCmd.AddCommand(evalToolReplayCmd)
	evalToolReplayCmd.Flags().StringVar(&toolReplayOpts.tracePath, "trace", "", "ocr.eval-trace/v1 trace with the 20 session paths (required)")
	evalToolReplayCmd.Flags().StringVar(&toolReplayOpts.repoCacheDir, "repo-cache", envOr("OCR_EVAL_REPO_CACHE", ""), "extracted repository cache (default: user cache dir)")
	evalToolReplayCmd.Flags().StringVar(&toolReplayOpts.workDir, "work-dir", "", "scratch directory for prepared checkouts (default: temp dir)")
	evalToolReplayCmd.Flags().BoolVar(&toolReplayOpts.keepWork, "keep-work", false, "keep prepared checkouts after the replay")
	evalToolReplayCmd.Flags().IntVar(&toolReplayOpts.repeat, "repeat", 5, "measured repetitions per batch and mode")
	evalToolReplayCmd.Flags().IntVar(&toolReplayOpts.warmup, "warmup", 1, "unmeasured warm-up runs per batch and mode")
	evalToolReplayCmd.Flags().IntVar(&toolReplayOpts.envelopeRepeat, "envelope-repeat", 3, "envelope repetitions per PR and mode")
	evalToolReplayCmd.Flags().StringSliceVar(&toolReplayOpts.batchConcurrency, "batch-concurrency", []string{"1", "2", "4"}, "batch concurrency candidates (serial must be included)")
	evalToolReplayCmd.Flags().IntVar(&toolReplayOpts.outerConcurrency, "outer-concurrency", 4, "outer group concurrency used by the envelope replay")
	evalToolReplayCmd.Flags().IntVar(&toolReplayOpts.maxGitProcs, "max-git-procs", 16, "shared git subprocess limit")
	evalToolReplayCmd.Flags().Int64Var(&toolReplayOpts.seed, "seed", 42, "mode-order randomization seed")
	evalToolReplayCmd.Flags().StringSliceVar(&toolReplayOpts.instances, "instance", nil, "only replay these instance IDs (repeatable or comma-separated)")
	evalToolReplayCmd.Flags().IntVar(&toolReplayOpts.batchLimit, "batch-limit", 0, "maximum batches timed per instance (0 = all)")
	evalToolReplayCmd.Flags().BoolVar(&toolReplayOpts.envelope, "envelope", true, "run the group-affinity envelope and tool-share estimate")
	evalToolReplayCmd.Flags().BoolVar(&toolReplayOpts.extractOnly, "extract-only", false, "extract and report session coverage without preparing checkouts")
	evalToolReplayCmd.Flags().StringVarP(&toolReplayOpts.outputPath, "output", "o", "-", "replay JSON output path ('-' = stdout)")
	evalToolReplayCmd.Flags().BoolVar(&toolReplayOpts.raceTested, "race-tested", false, "record that the race detector suite passed")
	evalToolReplayCmd.Flags().StringVar(&toolReplayOpts.raceNote, "race-note", "not run in this environment (CGO_ENABLED=0; no C compiler)", "note recorded when --race-tested is false")
}
