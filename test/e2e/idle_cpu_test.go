package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// readProcCPUTicks returns utime + stime in Linux clock ticks (USER_HZ, typically 100 Hz)
// from /proc/<pid>/stat.
func readProcCPUTicks(pid int) (uint64, error) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	s := string(raw)
	closeIdx := strings.LastIndexByte(s, ')')
	if closeIdx < 0 || closeIdx+2 >= len(s) {
		return 0, fmt.Errorf("unexpected /proc/%d/stat format", pid)
	}
	fields := strings.Fields(s[closeIdx+2:])
	// After ") ", fields[0] is state (field 3), so utime (14) = fields[11], stime (15) = fields[12].
	if len(fields) < 13 {
		return 0, fmt.Errorf("too few fields in /proc/%d/stat: %d", pid, len(fields))
	}
	utime, err1 := strconv.ParseUint(fields[11], 10, 64)
	stime, err2 := strconv.ParseUint(fields[12], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, fmt.Errorf("parse cpu ticks: %v %v", err1, err2)
	}
	return utime + stime, nil
}

// TestE2EZeroIdleCPU verifies that filelens stays completely idle (0% CPU)
// once a file is rendered and no user input arrives.
func TestE2EZeroIdleCPU(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("idle CPU /proc check runs on Linux")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "idle.txt")
	if err := os.WriteFile(path, []byte("hello idle check\nline 2\nline 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := startPTY(t, "--no-color", path)
	s.waitFor("hello idle check", 2*time.Second)

	// Allow initial render and fsnotify setup to settle.
	time.Sleep(150 * time.Millisecond)

	pid := s.cmd.Process.Pid
	t0, err := readProcCPUTicks(pid)
	if err != nil {
		t.Fatalf("read initial CPU ticks: %v", err)
	}

	// Remain completely idle for 1 second with zero input.
	time.Sleep(1 * time.Second)

	t1, err := readProcCPUTicks(pid)
	if err != nil {
		t.Fatalf("read final CPU ticks: %v", err)
	}

	delta := t1 - t0
	t.Logf("idle CPU delta over 1s: %d ticks (~%d ms)", delta, delta*10)
	if delta > 1 {
		t.Errorf("expected <= 1 CPU tick while idle for 1s, got %d ticks (~%d ms)", delta, delta*10)
	}

	s.send("q")
	s.waitExit(2 * time.Second)
}
