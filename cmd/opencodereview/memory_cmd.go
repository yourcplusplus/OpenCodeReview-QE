// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alibaba/open-code-review/internal/memory"
	"github.com/spf13/cobra"
)

type memoryOptions struct {
	repo     string
	content  string
	category string
	path     string
	reason   string
	ttl      time.Duration
	global   bool
}

var memoryOpts memoryOptions

var memoryCmd = &cobra.Command{
	Use:   "memory",
	Short: "Manage the cross-PR false-positive suppression store",
	Long: `OpenCodeReview - Memory

Manage the suppression store backing 'ocr review --memory on'. Entries are
keyed by a content fingerprint (normalized text + category, no line numbers),
so a suppression keeps working even when the finding moves between PRs.

The store lives at <repo>/.opencodereview/memory.json and expires entries
after a TTL (default 90 days) so stale judgements do not accumulate forever.`,
	Example: `  # Suppress a known false positive for this repository
  ocr memory add --content "possible nil dereference on empty map" \
    --category bug --reason "confirmed false positive, map is pre-populated"

  # List live suppressions
  ocr memory list

  # Remove one by key (prefix match supported)
  ocr memory remove ab12cd`,
	Args:              cobra.NoArgs,
	SilenceUsage:      true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error { return nil },
}

var memoryListCmd = &cobra.Command{
	Use:   "list",
	Short: "List suppression entries",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runMemoryList()
	},
}

var memoryAddCmd = &cobra.Command{
	Use:   "add",
	Short: "Add a suppression entry from comment content",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runMemoryAdd()
	},
}

var memoryRemoveCmd = &cobra.Command{
	Use:   "remove <key-or-prefix>",
	Short: "Remove suppression entries matching a key (or its prefix)",
	Args:  exactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runMemoryRemove(args[0])
	},
}

func init() {
	memoryCmd.PersistentFlags().StringVar(&memoryOpts.repo, "repo", "", "repository the store belongs to (default: current dir)")
	memoryCmd.AddCommand(memoryListCmd)
	memoryCmd.AddCommand(memoryAddCmd)
	memoryCmd.AddCommand(memoryRemoveCmd)

	memoryAddCmd.Flags().StringVar(&memoryOpts.content, "content", "", "review comment content to fingerprint (required)")
	memoryAddCmd.Flags().StringVar(&memoryOpts.category, "category", "", "comment category (bug/security/performance/maintainability/test/style/documentation/other)")
	memoryAddCmd.Flags().StringVar(&memoryOpts.path, "path", "", "file path the finding appeared on (recorded in the reason only)")
	memoryAddCmd.Flags().StringVar(&memoryOpts.reason, "reason", "", "why this is suppressed (shown in list output)")
	memoryAddCmd.Flags().DurationVar(&memoryOpts.ttl, "ttl", memory.DefaultTTL, "how long the entry stays active (0 = permanent)")
	memoryAddCmd.Flags().BoolVar(&memoryOpts.global, "global", false, "apply the entry to every repository instead of only --repo (use with care)")
	rootCmd.AddCommand(memoryCmd)
}

func memoryStorePath() (string, string, error) {
	repo := strings.TrimSpace(memoryOpts.repo)
	if repo == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", "", fmt.Errorf("resolve working directory: %w", err)
		}
		repo = wd
	}
	abs, err := filepath.Abs(repo)
	if err != nil {
		return "", "", fmt.Errorf("resolve repo path: %w", err)
	}
	if info, statErr := os.Stat(abs); statErr != nil || !info.IsDir() {
		return "", "", fmt.Errorf("%s is not a directory", abs)
	}
	return abs, memory.DefaultStorePath(abs), nil
}

func runMemoryList() error {
	_, path, err := memoryStorePath()
	if err != nil {
		return err
	}
	store, err := memory.Open(path)
	if err != nil {
		return err
	}
	now := time.Now()
	entries := store.List()
	live := 0
	for _, entry := range entries {
		state := "live"
		if entry.Expired(now) {
			state = "expired"
		} else {
			live++
		}
		fmt.Printf("%s  %-8s hits=%d  scope=%s  expires=%s\n", entry.Key[:12], state, entry.Hits, scopeLabel(entry.Scope), expiryLabel(entry.ExpiresAt))
		if entry.Reason != "" {
			fmt.Printf("    reason: %s\n", entry.Reason)
		}
		if entry.Category != "" {
			fmt.Printf("    category: %s\n", entry.Category)
		}
	}
	fmt.Printf("%d entr(y|ies), %d live, store: %s\n", len(entries), live, path)
	return nil
}

func runMemoryAdd() error {
	if strings.TrimSpace(memoryOpts.content) == "" {
		return fmt.Errorf("--content is required (the review comment text to suppress)")
	}
	scope, path, err := memoryStorePath()
	if err != nil {
		return err
	}
	store, err := memory.Open(path)
	if err != nil {
		return err
	}

	reason := strings.TrimSpace(memoryOpts.reason)
	if memoryOpts.path != "" {
		if reason != "" {
			reason = fmt.Sprintf("%s (path: %s)", reason, memoryOpts.path)
		} else {
			reason = fmt.Sprintf("path: %s", memoryOpts.path)
		}
	}

	entry := memory.Entry{
		Key:      memory.KeyIssueFingerprint(memoryOpts.category, memoryOpts.content),
		Category: strings.ToLower(strings.TrimSpace(memoryOpts.category)),
		Reason:   reason,
	}
	if !memoryOpts.global {
		entry.Scope = scope
	}
	if memoryOpts.ttl > 0 {
		entry.ExpiresAt = time.Now().Add(memoryOpts.ttl)
	}
	if err := store.Add(entry); err != nil {
		return err
	}
	if err := store.Save(); err != nil {
		return err
	}
	fmt.Printf("suppressed key %s (category=%s, expires=%s)\n", entry.Key[:12], entry.Category, expiryLabel(entry.ExpiresAt))
	fmt.Printf("store: %s\n", path)
	return nil
}

func runMemoryRemove(pattern string) error {
	_, path, err := memoryStorePath()
	if err != nil {
		return err
	}
	store, err := memory.Open(path)
	if err != nil {
		return err
	}
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return fmt.Errorf("key pattern is empty")
	}

	var keys []string
	for _, entry := range store.List() {
		if strings.HasPrefix(entry.Key, pattern) {
			keys = append(keys, entry.Key)
		}
	}
	if len(keys) == 0 {
		return fmt.Errorf("no entries match %q", pattern)
	}
	removed := store.Remove(keys...)
	if removed > 0 {
		if err := store.Save(); err != nil {
			return err
		}
	}
	fmt.Printf("removed %d entr(y|ies)\n", removed)
	return nil
}

func scopeLabel(scope string) string {
	if scope == "" {
		return "global"
	}
	return filepath.Base(scope)
}

func expiryLabel(expires time.Time) string {
	if expires.IsZero() {
		return "never"
	}
	return expires.Format("2006-01-02")
}
