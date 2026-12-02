// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

//go:build !linux

package eval

func startGitChildSampler() *gitChildSampler {
	return &gitChildSampler{}
}
