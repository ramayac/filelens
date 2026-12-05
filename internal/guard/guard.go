// Package guard provides runtime resource limits and stall diagnostics
// (soft heap cap via runtime/debug, transformer size caps, and --debug stall watchdogs).
package guard

import (
	"fmt"
	"os"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultMemLimitBytes is the default soft Go heap target (512 MiB).
	DefaultMemLimitBytes int64 = 512 * 1024 * 1024

	// MaxTransformBytes caps full-buffer transformers (JSON pretty, CSV table, etc.).
	MaxTransformBytes int64 = 16 * 1024 * 1024
)

// ApplyMemoryLimit configures Go's soft heap limit from FILELENS_MEM_LIMIT (in MiB)
// or DefaultMemLimitBytes when unset. A value of "0" disables the limit.
func ApplyMemoryLimit(getenv func(string) string) int64 {
	limit := DefaultMemLimitBytes
	if getenv != nil {
		if raw := strings.TrimSpace(getenv("FILELENS_MEM_LIMIT")); raw != "" {
			if mib, err := strconv.ParseInt(raw, 10, 64); err == nil && mib >= 0 {
				if mib == 0 {
					return 0
				}
				limit = mib * 1024 * 1024
			}
		}
	}
	debug.SetMemoryLimit(limit)
	return limit
}

// WatchOperation starts a stall watchdog when debugEnabled is true.
// If stop() is not called before threshold, it logs CPU/heap metrics and
// active goroutine stacks to stderr.
func WatchOperation(debugEnabled bool, op string, threshold time.Duration) (stop func()) {
	if !debugEnabled || threshold <= 0 {
		return func() {}
	}
	done := make(chan struct{})
	var once sync.Once
	go func() {
		timer := time.NewTimer(threshold)
		defer timer.Stop()
		select {
		case <-done:
			return
		case <-timer.C:
			cpuSec, heapBytes := sampleRuntimeMetrics()
			fmt.Fprintf(os.Stderr, "[filelens watchdog] %q exceeded %v (cpu=%.2fs heap=%d MiB)\n",
				op, threshold, cpuSec, heapBytes/(1024*1024))
			if p := pprof.Lookup("goroutine"); p != nil {
				_ = p.WriteTo(os.Stderr, 1)
			}
		}
	}()
	return func() {
		once.Do(func() { close(done) })
	}
}

func sampleRuntimeMetrics() (cpuSec float64, heapBytes uint64) {
	samples := []metrics.Sample{
		{Name: "/cpu/classes/user:cpu-seconds"},
		{Name: "/memory/classes/heap/objects:bytes"},
	}
	metrics.Read(samples)
	if samples[0].Value.Kind() == metrics.KindFloat64 {
		cpuSec = samples[0].Value.Float64()
	}
	if samples[1].Value.Kind() == metrics.KindUint64 {
		heapBytes = samples[1].Value.Uint64()
	}
	return cpuSec, heapBytes
}
