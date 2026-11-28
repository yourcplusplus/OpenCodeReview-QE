// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"errors"

	"github.com/alibaba/open-code-review/internal/gate"
	"github.com/alibaba/open-code-review/internal/model"
)

// exitCodeForError maps a returned command error to the process exit status.
// Errors that carry their own code (currently gate.Error -> 3) win; every other
// failure keeps the historical status 1.
func exitCodeForError(err error) int {
	if err == nil {
		return 0
	}
	var coded interface{ ExitCode() int }
	if errors.As(err, &coded) {
		if code := coded.ExitCode(); code > 0 {
			return code
		}
	}
	return 1
}

// reviewExitError decides the final review status after output has been
// emitted. An output failure remains an operational failure (1); the gate only
// runs when the review and its output succeeded, and only on the already
// post-processed comments.
func reviewExitError(emitErr error, failOn string, comments []model.LlmComment) error {
	if emitErr != nil {
		return emitErr
	}
	return gate.Check(failOn, comments)
}
