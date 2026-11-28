// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"github.com/alibaba/open-code-review/internal/memory"
	"github.com/alibaba/open-code-review/internal/postprocess"
)

// defaultPostProcessors returns the chain used when memory is off: empty.
// It is kept as an explicit function so call sites read as "the default is
// nothing", matching the W1 contract that an empty chain is byte-identical
// to no post-processing.
func defaultPostProcessors() []postprocess.PostProcessor {
	return nil
}

// memoryPostProcessor builds the cross-PR suppression filter for a run. The
// store lives next to the project rule file; a load failure disables memory
// for the run (reported by the caller) instead of failing the review.
func memoryPostProcessor(repoDir string) (postprocess.PostProcessor, error) {
	store, err := memory.Open(memory.DefaultStorePath(repoDir))
	if err != nil {
		return nil, err
	}
	return memory.NewFilter(store, repoDir), nil
}
