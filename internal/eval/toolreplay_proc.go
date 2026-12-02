// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package eval

import "sync/atomic"

// gitChildSampler samples direct git subprocesses while an envelope replay is
// running. It is best-effort: unsupported platforms report supported=false
// rather than failing the replay.
type gitChildSampler struct {
	supported bool
	max       atomic.Int64
	stop      chan struct{}
	done      chan struct{}
}

// Stop ends sampling and returns the observed peak plus whether sampling was
// supported on this platform.
func (s *gitChildSampler) Stop() (int, bool) {
	if s == nil || !s.supported {
		return 0, false
	}
	close(s.stop)
	<-s.done
	return int(s.max.Load()), true
}
