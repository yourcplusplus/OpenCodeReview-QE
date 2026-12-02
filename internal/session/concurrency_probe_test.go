// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package session

import (
	"fmt"
	"os"
	"sync"
	"testing"
)

// TestConcurrentAddToolResultProbe is a phase-0 runtime probe. It is skipped
// by default so `go test ./...` stays green; run it explicitly with
// OCR_RUNTIME_PROBE=1 (ideally with -race when cgo is available) to expose the
// unsynchronised append on TaskRecord.ToolResults.
//
// The probe is intentionally not a product test: it documents the concurrency
// hazard a parallel read-only tool executor would hit if it called
// executeToolCall concurrently without splitting execution from recording.
func TestConcurrentAddToolResultProbe(t *testing.T) {
	if os.Getenv("OCR_RUNTIME_PROBE") != "1" {
		t.Skip("set OCR_RUNTIME_PROBE=1 to run the runtime concurrency probe")
	}
	const goroutines = 500
	tr := &TaskRecord{}
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func(i int) {
			defer wg.Done()
			tr.AddToolResult("file_read", fmt.Sprintf(`{"i":%d}`, i), "ok")
		}(i)
	}
	wg.Wait()

	if got := len(tr.ToolResults); got != goroutines {
		t.Fatalf("lost tool results: got %d, want %d (TaskRecord.AddToolResult is not synchronised)", got, goroutines)
	}
}
