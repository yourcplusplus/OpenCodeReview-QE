// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

// Package gate turns a severity threshold into a CI-blocking exit status. It
// deliberately operates on the post-processed comment list: a finding that a
// post-processor suppressed must not fail the build.
package gate

import (
	"fmt"
	"strings"

	"github.com/alibaba/open-code-review/internal/model"
)

// ExitCode is the process status used when the gate blocks a change. It is
// distinct from 1 so CI can tell a policy failure from a broken review run.
const ExitCode = 3

// Severity is the ordered review severity used by the gate.
type Severity int

const (
	SeverityNone Severity = iota
	SeverityLow
	SeverityMedium
	SeverityHigh
	SeverityCritical
)

func (s Severity) String() string {
	switch s {
	case SeverityLow:
		return "low"
	case SeverityMedium:
		return "medium"
	case SeverityHigh:
		return "high"
	case SeverityCritical:
		return "critical"
	default:
		return "none"
	}
}

// ParseThreshold validates a --fail-on value. An empty value means the gate is
// disabled. The bool reports whether the gate is enabled.
func ParseThreshold(raw string) (Severity, bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return SeverityNone, false, nil
	case "low":
		return SeverityLow, true, nil
	case "medium":
		return SeverityMedium, true, nil
	case "high":
		return SeverityHigh, true, nil
	case "critical":
		return SeverityCritical, true, nil
	default:
		return SeverityNone, false, fmt.Errorf("must be one of critical, high, medium, or low")
	}
}

// SeverityRank maps a finding severity to the gate's ordered scale. Unknown or
// missing severities rank below low and therefore never trigger the gate.
func SeverityRank(raw string) Severity {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "low":
		return SeverityLow
	case "medium":
		return SeverityMedium
	case "high":
		return SeverityHigh
	case "critical":
		return SeverityCritical
	default:
		return SeverityNone
	}
}

// Finding is the audit record embedded in a gate error.
type Finding struct {
	Path     string
	Line     int
	Severity string
}

// Error is returned when at least one comment meets the threshold. ExitCode is
// 3, which main maps to the process status.
type Error struct {
	Threshold string
	Count     int
	Findings  []Finding
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("gate: %d finding(s) at or above %q severity", e.Count, e.Threshold)
}

// ExitCode implements the process-status interface used by main.
func (e *Error) ExitCode() int { return ExitCode }

// Check returns a gate error when comments contains a finding at or above the
// threshold. An empty threshold disables the gate. Invalid thresholds are
// validation errors; the review command validates them before running.
func Check(threshold string, comments []model.LlmComment) error {
	severity, enabled, err := ParseThreshold(threshold)
	if err != nil {
		return fmt.Errorf("--fail-on: %w", err)
	}
	if !enabled {
		return nil
	}

	findings := make([]Finding, 0)
	for _, comment := range comments {
		if SeverityRank(comment.Severity) < severity {
			continue
		}
		findings = append(findings, Finding{
			Path:     comment.Path,
			Line:     comment.StartLine,
			Severity: comment.Severity,
		})
	}
	if len(findings) == 0 {
		return nil
	}
	return &Error{
		Threshold: severity.String(),
		Count:     len(findings),
		Findings:  findings,
	}
}
