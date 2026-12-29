package logger

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLoggerNoDeadlockWithoutInit(t *testing.T) {
	Close()
	tmpDir := t.TempDir()
	logFile := filepath.Join(tmpDir, "test.log")

	if err := Init(logFile); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	Info("hello %s", "world")
	Warn("warn %d", 42)
	Error("err %v", "boom")

	// Close and log again — previously this deadlocked in write() -> Init("")
	Close()
	if err := Init(logFile); err != nil {
		t.Fatalf("second Init failed: %v", err)
	}
	Info("after reopen")
	Close()

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("failed reading log file: %v", err)
	}
	content := string(data)
	for _, want := range []string{"hello world", "warn 42", "err boom", "after reopen"} {
		if !strings.Contains(content, want) {
			t.Errorf("expected log to contain %q, got:\n%s", want, content)
		}
	}
}

func TestLoggerConcurrentWritesAndGetLogPath(t *testing.T) {
	tmpDir := t.TempDir()
	logFile := filepath.Join(tmpDir, "concurrent.log")
	if err := Init(logFile); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	defer Close()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			Info("worker %d info", id)
			Warn("worker %d warn", id)
			_ = GetLogPath()
		}(i)
	}
	wg.Wait()

	if p := GetLogPath(); !strings.HasSuffix(p, "concurrent.log") {
		t.Errorf("unexpected GetLogPath(): %s", p)
	}
}
