// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package gate

import (
	"errors"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/model"
)

func TestParseThreshold(t *testing.T) {
	tests := []struct {
		raw     string
		want    Severity
		enabled bool
		wantErr bool
	}{
		{"", SeverityNone, false, false},
		{"low", SeverityLow, true, false},
		{" MEDIUM ", SeverityMedium, true, false},
		{"high", SeverityHigh, true, false},
		{"critical", SeverityCritical, true, false},
		{"blocker", SeverityNone, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, enabled, err := ParseThreshold(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want || enabled != tt.enabled {
				t.Fatalf("ParseThreshold(%q) = %v, %v; want %v, %v", tt.raw, got, enabled, tt.want, tt.enabled)
			}
		})
	}
}

func TestSeverityRank(t *testing.T) {
	for raw, want := range map[string]Severity{
		"":         SeverityNone,
		"unknown":  SeverityNone,
		"low":      SeverityLow,
		"medium":   SeverityMedium,
		"high":     SeverityHigh,
		"critical": SeverityCritical,
		"CRITICAL": SeverityCritical,
	} {
		if got := SeverityRank(raw); got != want {
			t.Errorf("SeverityRank(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestCheckThresholds(t *testing.T) {
	comments := []model.LlmComment{
		{Path: "a.go", StartLine: 1, Severity: "low"},
		{Path: "b.go", StartLine: 2, Severity: "medium"},
		{Path: "c.go", StartLine: 3, Severity: "high"},
		{Path: "d.go", StartLine: 4, Severity: "critical"},
	}
	tests := []struct {
		threshold string
		wantCount int
	}{
		{"", 0},
		{"critical", 1},
		{"high", 2},
		{"medium", 3},
		{"low", 4},
	}
	for _, tt := range tests {
		t.Run(tt.threshold, func(t *testing.T) {
			err := Check(tt.threshold, comments)
			if tt.wantCount == 0 {
				if err != nil {
					t.Fatalf("unexpected gate error: %v", err)
				}
				return
			}
			var gateErr *Error
			if !errors.As(err, &gateErr) {
				t.Fatalf("error = %v, want *gate.Error", err)
			}
			if gateErr.Count != tt.wantCount {
				t.Fatalf("count = %d, want %d", gateErr.Count, tt.wantCount)
			}
			if gateErr.ExitCode() != ExitCode || ExitCode != 3 {
				t.Fatalf("exit code = %d, want 3", gateErr.ExitCode())
			}
			if !strings.Contains(err.Error(), "at or above") {
				t.Fatalf("error text = %q", err.Error())
			}
		})
	}
}

func TestCheckIgnoresUnknownSeverity(t *testing.T) {
	comments := []model.LlmComment{{Path: "a.go", StartLine: 1, Severity: ""}}
	if err := Check("low", comments); err != nil {
		t.Fatalf("unknown severity must not trigger: %v", err)
	}
}

func TestCheckInvalidThreshold(t *testing.T) {
	err := Check("blocker", nil)
	if err == nil || !strings.Contains(err.Error(), "--fail-on") {
		t.Fatalf("error = %v", err)
	}
}
