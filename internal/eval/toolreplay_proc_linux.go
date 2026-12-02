// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

//go:build linux

package eval

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const gitChildSampleInterval = 2 * time.Millisecond

func startGitChildSampler() *gitChildSampler {
	if _, err := os.Stat("/proc/self/task"); err != nil {
		return &gitChildSampler{}
	}
	sampler := &gitChildSampler{
		supported: true,
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
	go func() {
		defer close(sampler.done)
		ticker := time.NewTicker(gitChildSampleInterval)
		defer ticker.Stop()
		for {
			if count := countGitChildren(); count > 0 {
				for {
					old := sampler.max.Load()
					if int64(count) <= old || sampler.max.CompareAndSwap(old, int64(count)) {
						break
					}
				}
			}
			select {
			case <-sampler.stop:
				return
			case <-ticker.C:
			}
		}
	}()
	return sampler
}

// countGitChildren counts direct children named "git" across every Go thread.
// The review path only starts git through exec.Command, so direct children are
// the relevant population; git's own helpers are subprocesses of git.
func countGitChildren() int {
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		return 0
	}
	seen := map[string]bool{}
	count := 0
	for _, task := range tasks {
		data, err := os.ReadFile(filepath.Join("/proc/self/task", task.Name(), "children"))
		if err != nil {
			continue
		}
		for _, pid := range strings.Fields(string(data)) {
			if seen[pid] {
				continue
			}
			seen[pid] = true
			comm, err := os.ReadFile(filepath.Join("/proc", pid, "comm"))
			if err == nil && strings.TrimSpace(string(comm)) == "git" {
				count++
			}
		}
	}
	return count
}
