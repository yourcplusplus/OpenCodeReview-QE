// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/alibaba/open-code-review/internal/eval"
	"github.com/spf13/cobra"
)

type evalTraceOptions struct {
	sessions   string
	reportPath string
	outputPath string
	asJSON     bool
}

var evalTraceOpts evalTraceOptions

var evalTraceCmd = &cobra.Command{
	Use:   "trace",
	Short: "Profile review runs from their session traces",
	Long: `Reconstruct per-run execution profiles from session JSONL: token spend by
subtask, tool-call failures, task retries, and why coverage was lost
(budget / timeout / provider / ...).

With --report, traces are joined to an ocr.eval/v1 report by head commit and
closest elapsed time, so the profile lines up with the scored runs. Without it,
every session under --sessions is profiled.`,
	Example: `  # Profile the 20 PR baseline arm
  ocr eval trace --report eval-results/abl-temp0-off.json

  # Machine-readable output
  ocr eval trace --report eval-results/abl-temp0-off.json --json -o trace.json`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return executeEvalTrace()
	},
}

func init() {
	evalCmd.AddCommand(evalTraceCmd)
	evalTraceCmd.Flags().StringVar(&evalTraceOpts.sessions, "sessions", "", "session directory (default: ~/.opencodereview/sessions)")
	evalTraceCmd.Flags().StringVar(&evalTraceOpts.reportPath, "report", "", "ocr.eval/v1 report to join traces against (matches by head commit)")
	evalTraceCmd.Flags().StringVarP(&evalTraceOpts.outputPath, "output", "o", "-", "output path ('-' = stdout)")
	evalTraceCmd.Flags().BoolVar(&evalTraceOpts.asJSON, "json", false, "emit the trace report as JSON")
}

func executeEvalTrace() error {
	sessions := strings.TrimSpace(evalTraceOpts.sessions)
	if sessions == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return fmt.Errorf("resolve home directory: %w", err)
		}
		sessions = filepath.Join(home, ".opencodereview", "sessions")
	}
	var metrics *eval.Report
	if strings.TrimSpace(evalTraceOpts.reportPath) != "" {
		data, err := os.ReadFile(evalTraceOpts.reportPath)
		if err != nil {
			return fmt.Errorf("read report: %w", err)
		}
		var report eval.Report
		if err := json.Unmarshal(data, &report); err != nil {
			return fmt.Errorf("parse report %s: %w", evalTraceOpts.reportPath, err)
		}
		metrics = &report
	}

	trace, err := eval.BuildTraceReport(sessions, metrics)
	if err != nil {
		return err
	}

	out := os.Stdout
	if evalTraceOpts.outputPath != "-" && evalTraceOpts.outputPath != "" {
		file, err := os.Create(evalTraceOpts.outputPath)
		if err != nil {
			return fmt.Errorf("create output: %w", err)
		}
		defer file.Close()
		out = file
	}
	if evalTraceOpts.asJSON {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(trace)
	}
	writeTraceText(out, trace)
	return nil
}

func writeTraceText(out io.Writer, trace eval.TraceReport) {
	fmt.Fprintf(out, "%-44s %-9s %5s %5s %5s %9s %6s %6s %6s\n",
		"INSTANCE", "STATE", "SEL", "OK", "FAIL", "TOKENS", "TOOLS", "TFAIL", "RETRY")
	for _, run := range trace.Runs {
		instance := run.InstanceID
		if instance == "" {
			instance = run.HeadCommit
			if len(instance) > 12 {
				instance = instance[:12]
			}
		}
		fmt.Fprintf(out, "%-44s %-9s %5d %5d %5d %9d %6d %6d %6d\n",
			instance, run.TerminalState, run.Coverage.Selected, run.Coverage.Completed,
			run.Coverage.Failed, run.Tokens, run.ToolCalls, run.ToolFailures, run.TaskRetries)
	}

	s := trace.Summary
	fmt.Fprintf(out, "\nsummary: %d run(s) — %d complete, %d partial, %d failed\n",
		s.Runs, s.Complete, s.Partial, s.Failed)
	fmt.Fprintf(out, "coverage: %.4f (%d/%d selected files)\n", s.Coverage, s.Completed, s.Selected)
	fmt.Fprintf(out, "tokens: %d; tool calls: %d, failures: %d (%.2f%%); task retries: %d; LLM errors: %d\n",
		s.Tokens, s.ToolCalls, s.ToolFailures, percent(s.ToolFailures, s.ToolCalls), s.TaskRetries, s.LLMErrors)
	if s.FailedItems > 0 {
		classes := make([]string, 0, len(s.FailedByClass))
		for class, count := range s.FailedByClass {
			classes = append(classes, fmt.Sprintf("%s=%d", class, count))
		}
		sort.Strings(classes)
		fmt.Fprintf(out, "failed items: %d (%s)\n", s.FailedItems, strings.Join(classes, ", "))
	}
}

func percent(part, total int) float64 {
	if total == 0 {
		return 0
	}
	return 100 * float64(part) / float64(total)
}
