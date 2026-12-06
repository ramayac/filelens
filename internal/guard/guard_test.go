package guard

import (
	"runtime/debug"
	"testing"
	"time"
)

func TestApplyMemoryLimit(t *testing.T) {
	// Restore original memory limit after test.
	prev := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(prev)

	if got := ApplyMemoryLimit(func(string) string { return "" }); got != DefaultMemLimitBytes {
		t.Fatalf("expected default %d, got %d", DefaultMemLimitBytes, got)
	}
	if got := ApplyMemoryLimit(func(string) string { return "256" }); got != 256*1024*1024 {
		t.Fatalf("expected 256 MiB, got %d", got)
	}
	if got := ApplyMemoryLimit(func(string) string { return "0" }); got != 0 {
		t.Fatalf("expected 0 (disabled), got %d", got)
	}
	if got := ApplyMemoryLimit(func(string) string { return "invalid" }); got != DefaultMemLimitBytes {
		t.Fatalf("expected default fallback on invalid env, got %d", got)
	}
}

func TestWatchOperationStopsCleanly(t *testing.T) {
	stopNoop := WatchOperation(false, "noop", time.Millisecond)
	stopNoop()

	stopFast := WatchOperation(true, "fast-op", 200*time.Millisecond)
	stopFast()
	stopFast() // idempotent

	// Fire watchdog briefly to exercise runtime/metrics + stack trace path
	stopSlow := WatchOperation(true, "slow-op", 5*time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	stopSlow()
}
