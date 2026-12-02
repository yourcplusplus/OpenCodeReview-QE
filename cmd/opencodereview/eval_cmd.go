// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/eval"
	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/verify"
	"github.com/spf13/cobra"
)

type evalOptions struct {
	dataset         string
	limit           int
	repos           []string
	instances       []string
	allLabels       bool
	snapshotDir     string
	repoCacheDir    string
	workDir         string
	keepWork        bool
	outputPath      string
	reviewBin       string
	reviewArgs      []string
	provider        string
	model           string
	effort          string
	concurrency     int
	timeoutMinutes  int
	maxTools        int
	maxTokensBudget int
	noFilter        bool
	memory          string
	memoryStore     string
	instanceTimeout time.Duration
}

var evalOpts evalOptions

type evalRescoreOptions struct {
	dataset    string
	outputPath string
	memorySeed string
	negatives  string
	instances  []string
}

var evalRescoreOpts evalRescoreOptions

var evalRescoreCmd = &cobra.Command{
	Use:   "rescore <report.json>",
	Short: "Recompute matching metrics from a self-contained report",
	Long: `Recompute every matching-derived metric of an ocr.eval/v1 report against a
frozen dataset, without re-running any review. Works because reports embed
each child's predictions: when the matching policy evolves, old runs are
re-scored offline instead of re-spending LLM tokens.

With --memory-seed, also writes a memory store seeded with every unmatched
(false-positive) prediction — the simulated developer feedback used for the
memory off/on ablation.`,
	Example: `  # Re-score an old report after tweaking the matcher
  ocr eval rescore metrics.json --dataset data/v2/dataset.json -o rescored.json

  # Produce the FP seed for a memory-on ablation run
  ocr eval rescore metrics.json --dataset data/v2/dataset.json \
    --memory-seed fp-seed.json`,
	Args: exactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return executeEvalRescore(args[0])
	},
}

type evalVerifyOptions struct {
	dataset      string
	snapshotDir  string
	repoCacheDir string
	workDir      string
	keepWork     bool
	outputPath   string
	minSeverity  string
	budget       int
	provider     string
	model        string
}

var evalVerifyOpts evalVerifyOptions

var evalVerifyCmd = &cobra.Command{
	Use:   "verify <report.json>",
	Short: "Replay second-stage verification over archived predictions",
	Long: `Re-apply the verify judge to the predictions embedded in an ocr.eval/v1
report, without re-running any review. The review generations stay frozen, so
the precision/recall delta isolates the verify decision itself instead of
mixing in generation variance; only judge calls are spent.

Every checkout is reconstructed from the AACR snapshots named by --snapshot-dir.
Runs without embedded predictions are left untouched. The output report carries
a "verify" section with the withdraw/uphold/error/budget counts and judge tokens.`,
	Example: `  # Replay the judge over a baseline arm's predictions
  ocr eval verify arm.json --dataset data/v2/dataset.json \
    --snapshot-dir ~/aacr/snapshots --verify-budget 200000 -o arm-verified.json`,
	Args: exactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return executeEvalVerify(args[0])
	},
}

// parseVerifySeverity maps a name to the gate/verify rank scale.
func parseVerifySeverity(raw string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "high":
		return 2, nil
	case "critical":
		return 3, nil
	case "medium":
		return 1, nil
	default:
		return 0, fmt.Errorf("--min-severity: must be medium, high or critical")
	}
}

func executeEvalVerify(reportPath string) (retErr error) {
	opts := evalVerifyOpts
	if strings.TrimSpace(opts.dataset) == "" {
		return fmt.Errorf("--dataset is required")
	}
	if opts.budget < 0 {
		return fmt.Errorf("--verify-budget must be non-negative")
	}
	minSeverity, err := parseVerifySeverity(opts.minSeverity)
	if err != nil {
		return err
	}
	dataset, err := eval.Load(opts.dataset, eval.LoadOptions{PositiveOnly: true})
	if err != nil {
		return err
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		return fmt.Errorf("read report: %w", err)
	}
	var report eval.Report
	if err := json.Unmarshal(data, &report); err != nil {
		return fmt.Errorf("parse report %s: %w", reportPath, err)
	}

	repoCache := strings.TrimSpace(opts.repoCacheDir)
	if repoCache == "" {
		if cacheDir, cacheErr := os.UserCacheDir(); cacheErr == nil {
			repoCache = filepath.Join(cacheDir, "opencodereview", "eval", "repos")
		}
	}
	preparer, err := eval.NewPreparer(eval.PreparerConfig{
		SnapshotDir:  opts.snapshotDir,
		RepoCacheDir: repoCache,
		WorkDir:      opts.workDir,
		KeepWork:     opts.keepWork,
	})
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := preparer.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close eval preparer: %w", closeErr))
		}
	}()

	cfgPath, err := defaultConfigPath()
	if err != nil {
		return err
	}
	endpoint, err := llm.ResolveEndpointWithOptions(cfgPath, llm.ResolveOptions{
		Context:  context.Background(),
		Provider: opts.provider,
		Model:    opts.model,
	})
	if err != nil {
		return fmt.Errorf("resolve LLM endpoint: %w", err)
	}
	client := llm.NewLLMClient(endpoint, nil, nil)

	replayed, stats, err := eval.ReplayVerify(context.Background(), dataset, report, eval.VerifyReplayConfig{
		MinSeverity:  minSeverity,
		BudgetTokens: opts.budget,
		Checkout: func(ctx context.Context, inst eval.Instance) (string, func(), error) {
			prepared, prepErr := preparer.Prepare(ctx, inst)
			if prepErr != nil {
				return "", nil, prepErr
			}
			return prepared.Dir, func() { _ = prepared.Close() }, nil
		},
		NewVerifier: func(repoDir string) *verify.Verifier {
			return verify.NewVerifier(client, endpoint.Model, repoDir, minSeverity, opts.budget)
		},
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "[eval] %s\n", stats.Describe())
	if err := writeEvalReport(replayed.OutputPath(opts.outputPath), replayed); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "[eval] replay P/R/F1 = %.4f/%.4f/%.4f\n",
		replayed.Metrics.Precision, replayed.Metrics.Recall, replayed.Metrics.F1)
	return nil
}

func executeEvalRescore(reportPath string) error {
	if strings.TrimSpace(evalRescoreOpts.dataset) == "" {
		return fmt.Errorf("--dataset is required")
	}
	dataset, err := eval.Load(evalRescoreOpts.dataset, eval.LoadOptions{
		PositiveOnly: true,
	})
	if err != nil {
		return err
	}
	if len(evalRescoreOpts.instances) > 0 {
		if unknown := dataset.Select(evalRescoreOpts.instances); len(unknown) > 0 {
			fmt.Fprintf(os.Stderr, "[eval] warning: %d --instance id(s) matched nothing: %s\n", len(unknown), strings.Join(unknown, ", "))
		}
		if len(dataset.Instances) == 0 {
			return fmt.Errorf("dataset selection is empty")
		}
	}
	data, err := os.ReadFile(reportPath)
	if err != nil {
		return fmt.Errorf("read report: %w", err)
	}
	var report eval.Report
	if err := json.Unmarshal(data, &report); err != nil {
		return fmt.Errorf("parse report %s: %w", reportPath, err)
	}
	if len(evalRescoreOpts.instances) > 0 {
		// A subset rescore scores only the selected runs; dropping the others
		// keeps Rescore's dataset-mismatch guard meaningful.
		kept := make(map[string]struct{}, len(dataset.Instances))
		for _, inst := range dataset.Instances {
			kept[inst.ID] = struct{}{}
		}
		filtered := make([]eval.ReviewRun, 0, len(report.Runs))
		for _, run := range report.Runs {
			if _, ok := kept[run.InstanceID]; ok {
				filtered = append(filtered, run)
			}
		}
		report.Runs = filtered
	}

	rescored, err := eval.Rescore(dataset, report, evalRescoreOpts.negatives)
	if err != nil {
		return err
	}
	if strings.TrimSpace(evalRescoreOpts.memorySeed) != "" {
		store, count, seedErr := eval.MemorySeed(dataset, rescored, time.Now())
		if seedErr != nil {
			return seedErr
		}
		store.SetPath(evalRescoreOpts.memorySeed)
		if saveErr := store.Save(); saveErr != nil {
			return saveErr
		}
		fmt.Fprintf(os.Stderr, "[eval] seeded %d false-positive key(s) into %s\n", count, evalRescoreOpts.memorySeed)
	}
	if err := writeEvalReport(rescored.OutputPath(evalRescoreOpts.outputPath), rescored); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "[eval] rescored %d run(s): P/R/F1 = %.4f/%.4f/%.4f\n",
		len(rescored.Runs), rescored.Metrics.Precision, rescored.Metrics.Recall, rescored.Metrics.F1)
	return nil
}

var evalCmd = &cobra.Command{
	Use:   "eval [flags]",
	Short: "Run the AACR-Bench evaluation harness",
	Long: `OpenCodeReview - AACR-Bench Evaluation

Evaluate the installed review pipeline against a frozen AACR-Bench dataset.
Each reference PR is materialized from a repository snapshot, reviewed through
a child 'ocr review --format json --audience agent' process, and reported as an
ocr.eval/v1 metrics document.

The dataset may be the HuggingFace JSON array or a JSONL file derived from it.
Repository snapshots are read from --snapshot-dir and cached under --repo-cache;
extracted caches are reused across runs.`,
	Example: `  # Smoke 20 PRs from the small-repository subset
  ocr eval --dataset ~/aacr/v2.json --limit 20 \
    --repo browser-use/browser-use --repo sveltejs/svelte \
    --snapshot-dir ~/aacr/snapshots --output metrics.json

  # Use the currently configured model and disable the LLM filter
  ocr eval --dataset ~/aacr/v2.json --limit 50 --no-filter

  # Reuse an already-built binary instead of the running executable
  ocr eval --dataset ~/aacr/v2.json --limit 1 --review-bin ./opencodereview`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := validateEvalOptions(&evalOpts); err != nil {
			return err
		}
		return executeEvalContext(cmd.Context(), evalOpts)
	},
}

func init() {
	registerEvalFlags(evalCmd, &evalOpts)
	evalCmd.AddCommand(evalRescoreCmd)
	evalCmd.AddCommand(evalInstancesCmd)
	evalRescoreCmd.Flags().StringVar(&evalRescoreOpts.dataset, "dataset", "", "frozen AACR dataset the report was scored against (required)")
	evalRescoreCmd.Flags().StringVarP(&evalRescoreOpts.outputPath, "output", "o", "-", "rescored report output path ('-' = stdout)")
	evalRescoreCmd.Flags().StringVar(&evalRescoreOpts.memorySeed, "memory-seed", "", "write a memory.json seeded with unmatched predictions (for --memory on ablations)")
	evalRescoreCmd.Flags().StringVar(&evalRescoreOpts.negatives, "negatives", "", "AACR v1 dataset file: score predictions against expert-rejected comments (label=0) and embed negative_echo")
	evalRescoreCmd.Flags().StringSliceVar(&evalRescoreOpts.instances, "instance", nil, "rescore only these instance IDs (exact match; repeatable or comma-separated)")
	evalCmd.AddCommand(evalVerifyCmd)
	evalVerifyCmd.Flags().StringVar(&evalVerifyOpts.dataset, "dataset", "", "frozen AACR dataset the report was scored against (required)")
	evalVerifyCmd.Flags().StringVar(&evalVerifyOpts.snapshotDir, "snapshot-dir", envOr("OCR_EVAL_SNAPSHOT_DIR", ""), "directory containing <owner>__<repo>.tar.gz AACR snapshots")
	evalVerifyCmd.Flags().StringVar(&evalVerifyOpts.repoCacheDir, "repo-cache", envOr("OCR_EVAL_REPO_CACHE", ""), "extracted repository cache (default: user cache dir)")
	evalVerifyCmd.Flags().StringVar(&evalVerifyOpts.workDir, "work-dir", "", "scratch directory for per-instance checkouts (default: temp dir)")
	evalVerifyCmd.Flags().BoolVar(&evalVerifyOpts.keepWork, "keep-work", false, "keep scratch checkouts after the replay")
	evalVerifyCmd.Flags().StringVarP(&evalVerifyOpts.outputPath, "output", "o", "-", "replayed report output path ('-' = stdout)")
	evalVerifyCmd.Flags().StringVar(&evalVerifyOpts.minSeverity, "min-severity", "high", "lowest severity to judge: medium | high | critical")
	evalVerifyCmd.Flags().IntVar(&evalVerifyOpts.budget, "verify-budget", 50000, "total judge token budget for the replay (0 = disabled)")
	evalVerifyCmd.Flags().StringVar(&evalVerifyOpts.provider, "provider", "", "override the judge provider")
	evalVerifyCmd.Flags().StringVar(&evalVerifyOpts.model, "model", "", "override the judge model")
	rootCmd.AddCommand(evalCmd)
}

func registerEvalFlags(cmd *cobra.Command, opts *evalOptions) {
	cmd.Flags().StringVar(&opts.dataset, "dataset", "", "path to AACR-Bench JSON array or JSONL (required)")
	cmd.Flags().IntVar(&opts.limit, "limit", 20, "maximum number of PR instances to evaluate (0 = all)")
	cmd.Flags().StringSliceVar(&opts.repos, "repo", nil, "only evaluate these repositories (owner/name; repeatable or comma-separated)")
	cmd.Flags().StringSliceVar(&opts.instances, "instance", nil, "only evaluate these instance IDs (exact match; repeatable or comma-separated)")
	cmd.Flags().BoolVar(&opts.allLabels, "all-labels", false, "include label=0 (incorrect) AACR records; default keeps expert-verified positives")
	cmd.Flags().StringVar(&opts.snapshotDir, "snapshot-dir", envOr("OCR_EVAL_SNAPSHOT_DIR", ""), "directory containing <owner>__<repo>.tar.gz AACR snapshots")
	cmd.Flags().StringVar(&opts.repoCacheDir, "repo-cache", envOr("OCR_EVAL_REPO_CACHE", ""), "extracted repository cache (default: user cache dir)")
	cmd.Flags().StringVar(&opts.workDir, "work-dir", "", "scratch directory for per-instance checkouts (default: temp dir)")
	cmd.Flags().BoolVar(&opts.keepWork, "keep-work", false, "keep scratch checkouts after the run")
	cmd.Flags().StringVarP(&opts.outputPath, "output", "o", "-", "metrics JSON output path ('-' = stdout)")
	cmd.Flags().StringVar(&opts.reviewBin, "review-bin", "", "ocr binary to run (default: current executable)")
	cmd.Flags().StringArrayVar(&opts.reviewArgs, "review-arg", nil, "extra argument passed to the child review command (repeatable)")
	cmd.Flags().StringVar(&opts.provider, "provider", "", "override the child review provider")
	cmd.Flags().StringVar(&opts.model, "model", "", "override the child review model")
	cmd.Flags().StringVar(&opts.effort, "effort", "", "child review effort preset: low | medium | high")
	cmd.Flags().IntVar(&opts.concurrency, "concurrency", 8, "max concurrent subtasks inside each child review")
	cmd.Flags().IntVar(&opts.timeoutMinutes, "timeout", 15, "child review task budget in minutes (0 = unlimited)")
	cmd.Flags().IntVar(&opts.maxTools, "max-tools", 0, "child review max tool rounds per subtask (0 = template default)")
	cmd.Flags().IntVar(&opts.maxTokensBudget, "max-tokens-budget", 0, "cap total tokens per child review (0 = unlimited)")
	cmd.Flags().BoolVar(&opts.noFilter, "no-filter", false, "pass --no-filter to the child review")
	cmd.Flags().StringVar(&opts.memory, "memory", "off", "pass --memory to the child review: off | on")
	cmd.Flags().StringVar(&opts.memoryStore, "memory-store", "", "memory.json to install into each prepared checkout (enables cross-PR suppression during eval; required with --memory on)")
	cmd.Flags().DurationVar(&opts.instanceTimeout, "instance-timeout", 0, "outer wall-clock limit per child review (0 = disabled)")
}

func validateEvalOptions(opts *evalOptions) error {
	if strings.TrimSpace(opts.dataset) == "" {
		return fmt.Errorf("--dataset is required")
	}
	if opts.limit < 0 {
		return fmt.Errorf("--limit must be non-negative")
	}
	if opts.concurrency <= 0 {
		return fmt.Errorf("--concurrency must be positive")
	}
	if opts.timeoutMinutes < 0 {
		return fmt.Errorf("--timeout must be non-negative")
	}
	if opts.maxTools < 0 {
		return fmt.Errorf("--max-tools must be non-negative")
	}
	if opts.maxTokensBudget < 0 {
		return fmt.Errorf("--max-tokens-budget must be non-negative")
	}
	if opts.instanceTimeout < 0 {
		return fmt.Errorf("--instance-timeout must be non-negative")
	}
	switch strings.ToLower(strings.TrimSpace(opts.memory)) {
	case "", "off":
		opts.memory = "off"
	case "on":
		opts.memory = "on"
		if strings.TrimSpace(opts.memoryStore) == "" {
			return fmt.Errorf("--memory on requires --memory-store (path to a memory.json to install into checkouts)")
		}
	default:
		return fmt.Errorf("--memory: must be off or on")
	}
	if strings.TrimSpace(opts.outputPath) == "" {
		opts.outputPath = "-"
	}
	return nil
}

func executeEvalContext(ctx context.Context, opts evalOptions) (retErr error) {
	// Explicit --instance ids are the most precise selector and must bypass
	// the default --limit window: the dataset's lexicographic head (uppercase
	// repo names) would otherwise silently cut the requested instances out
	// before Select ever runs.
	loadLimit := opts.limit
	if len(opts.instances) > 0 {
		loadLimit = 0
	}
	dataset, err := eval.Load(opts.dataset, eval.LoadOptions{
		PositiveOnly: !opts.allLabels,
		Repos:        opts.repos,
		Limit:        loadLimit,
	})
	if err != nil {
		return err
	}
	if len(opts.instances) > 0 {
		if unknown := dataset.Select(opts.instances); len(unknown) > 0 {
			fmt.Fprintf(os.Stderr, "[eval] warning: %d --instance id(s) matched nothing: %s\n", len(unknown), strings.Join(unknown, ", "))
		}
		if len(dataset.Instances) == 0 {
			return fmt.Errorf("dataset selection is empty")
		}
		// An explicit --limit still applies on top of the instance selection.
		if opts.limit > 0 && len(dataset.Instances) > opts.limit {
			dataset.Instances = dataset.Instances[:opts.limit]
		}
	}
	if opts.limit > 0 && len(opts.instances) == 0 && len(dataset.Instances) < opts.limit {
		fmt.Fprintf(os.Stderr, "[eval] warning: requested %d instances, dataset selection has %d\n", opts.limit, len(dataset.Instances))
	}
	if len(opts.instances) > 0 {
		if unknown := dataset.Select(opts.instances); len(unknown) > 0 {
			fmt.Fprintf(os.Stderr, "[eval] warning: %d --instance id(s) matched nothing: %s\n", len(unknown), strings.Join(unknown, ", "))
		}
	}
	if len(dataset.Instances) == 0 {
		return fmt.Errorf("dataset selection is empty")
	}

	reviewBin, err := resolveEvalReviewBin(opts.reviewBin)
	if err != nil {
		return err
	}
	repoCache := strings.TrimSpace(opts.repoCacheDir)
	if repoCache == "" {
		if cacheDir, cacheErr := os.UserCacheDir(); cacheErr == nil {
			repoCache = filepath.Join(cacheDir, "opencodereview", "eval", "repos")
		}
	}
	preparer, err := eval.NewPreparer(eval.PreparerConfig{
		SnapshotDir:  opts.snapshotDir,
		RepoCacheDir: repoCache,
		WorkDir:      opts.workDir,
		KeepWork:     opts.keepWork,
	})
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := preparer.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close eval preparer: %w", closeErr))
		}
	}()
	if opts.keepWork {
		fmt.Fprintf(os.Stderr, "[eval] keeping scratch work dir: %s\n", preparer.WorkDir())
	}

	runner := &eval.Runner{Config: eval.ReviewConfig{
		Bin:             reviewBin,
		Provider:        opts.provider,
		Model:           opts.model,
		Effort:          opts.effort,
		Concurrency:     opts.concurrency,
		TimeoutMinutes:  opts.timeoutMinutes,
		MaxTools:        opts.maxTools,
		MaxTokensBudget: opts.maxTokensBudget,
		NoFilter:        opts.noFilter,
		Memory:          opts.memory,
		InstanceTimeout: opts.instanceTimeout,
		ExtraArgs:       opts.reviewArgs,
	}}

	runs := make([]eval.ReviewRun, 0, len(dataset.Instances))
	for i, instance := range dataset.Instances {
		if err := ctx.Err(); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "[eval] %d/%d %s (%s#%d, %d reference comments)\n",
			i+1, len(dataset.Instances), instance.ID, instance.Repo, instance.PRNumber, len(instance.Comments))

		prepared, prepErr := preparer.Prepare(ctx, instance)
		if prepErr != nil {
			fmt.Fprintf(os.Stderr, "[eval]   prepare failed: %v\n", prepErr)
			runs = append(runs, failedEvalRun(instance, eval.StatusPrepareFail, prepErr))
			continue
		}
		if opts.memory == "on" {
			if installErr := installMemoryStore(prepared.Dir, opts.memoryStore); installErr != nil {
				fmt.Fprintf(os.Stderr, "[eval]   memory store install failed: %v\n", installErr)
				runs = append(runs, failedEvalRun(instance, eval.StatusPrepareFail, installErr))
				_ = prepared.Close()
				continue
			}
		}
		run, runErr := runner.Run(ctx, prepared.Dir, instance)
		closeErr := prepared.Close()
		if runErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			fmt.Fprintf(os.Stderr, "[eval]   review failed: %v\n", runErr)
			run.Status = eval.StatusFailed
			run.Error = runErr.Error()
		}
		if closeErr != nil {
			fmt.Fprintf(os.Stderr, "[eval]   warning: close checkout: %v\n", closeErr)
		}
		if run.Status == eval.StatusOK {
			fmt.Fprintf(os.Stderr, "[eval]   ok: %d comments, %d tokens\n", run.Comments, run.TotalTokens)
		} else {
			fmt.Fprintf(os.Stderr, "[eval]   %s: %s\n", run.Status, run.Error)
		}
		runs = append(runs, run)
	}

	report := eval.BuildReport(dataset, eval.ReportConfig{
		Model:           opts.model,
		Provider:        opts.provider,
		Effort:          effortLabel(opts.effort),
		Memory:          opts.memory,
		Filter:          !opts.noFilter,
		Concurrency:     opts.concurrency,
		TimeoutMinutes:  opts.timeoutMinutes,
		MaxTools:        opts.maxTools,
		MaxTokensBudget: opts.maxTokensBudget,
	}, runs)

	if err := writeEvalReport(opts.outputPath, report); err != nil {
		return err
	}
	okCount := 0
	for _, run := range runs {
		if run.Status == eval.StatusOK {
			okCount++
		}
	}
	destination := opts.outputPath
	if destination == "-" {
		destination = "stdout"
	}
	fmt.Fprintf(os.Stderr, "[eval] wrote %s: %d runs, %d ok, %d failed\n",
		destination, len(runs), okCount, len(runs)-okCount)
	if okCount != len(runs) {
		return fmt.Errorf("%d of %d review(s) failed", len(runs)-okCount, len(runs))
	}
	return nil
}

func failedEvalRun(instance eval.Instance, status string, err error) eval.ReviewRun {
	return eval.ReviewRun{
		InstanceID:        instance.ID,
		Repo:              instance.Repo,
		PRNumber:          instance.PRNumber,
		Language:          instance.Language,
		BaseCommit:        instance.BaseCommit,
		HeadCommit:        instance.HeadCommit,
		Status:            status,
		ExitCode:          -1,
		ReferenceComments: len(instance.Comments),
		Error:             err.Error(),
	}
}

func resolveEvalReviewBin(configured string) (string, error) {
	bin := strings.TrimSpace(configured)
	if bin == "" {
		executable, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("resolve current executable: %w", err)
		}
		bin = executable
	}
	info, err := os.Stat(bin)
	if err != nil {
		return "", fmt.Errorf("review binary %s: %w", bin, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("review binary %s is a directory", bin)
	}
	return bin, nil
}

func writeEvalReport(path string, report eval.Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("encode eval report: %w", err)
	}
	data = append(data, '\n')
	if path == "" || path == "-" {
		if _, err := os.Stdout.Write(data); err != nil {
			return fmt.Errorf("write eval report: %w", err)
		}
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write eval report: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("install eval report %s: %w", path, err)
	}
	return nil
}

func effortLabel(effort string) string {
	if strings.TrimSpace(effort) == "" {
		return "default"
	}
	return effort
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// installMemoryStore copies a curated memory.json into the prepared checkout
// so the child review's --memory on finds it at
// <checkout>/.opencodereview/memory.json. Eval checkouts are scratch trees:
// without this install, cross-PR suppressions could never take effect during
// an evaluation run.
func installMemoryStore(checkoutDir, storePath string) error {
	data, err := os.ReadFile(storePath)
	if err != nil {
		return fmt.Errorf("read memory store %s: %w", storePath, err)
	}
	destDir := filepath.Join(checkoutDir, ".opencodereview")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return fmt.Errorf("create checkout memory dir: %w", err)
	}
	dest := filepath.Join(destDir, "memory.json")
	if err := os.WriteFile(dest, data, 0o600); err != nil {
		return fmt.Errorf("write checkout memory store: %w", err)
	}
	return nil
}

var evalInstancesCmd = &cobra.Command{
	Use:   "instances",
	Short: "List dataset instance IDs usable with --instance",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if strings.TrimSpace(evalRescoreOpts.dataset) == "" {
			return fmt.Errorf("--dataset is required")
		}
		dataset, err := eval.Load(evalRescoreOpts.dataset, eval.LoadOptions{
			PositiveOnly: !evalOpts.allLabels,
			Repos:        evalOpts.repos,
		})
		if err != nil {
			return err
		}
		for _, inst := range dataset.Instances {
			fmt.Printf("%s  refs=%-3d lang=%s\n", inst.ID, len(inst.Comments), inst.Language)
		}
		fmt.Fprintf(os.Stderr, "%d instance(s)\n", len(dataset.Instances))
		return nil
	},
}
