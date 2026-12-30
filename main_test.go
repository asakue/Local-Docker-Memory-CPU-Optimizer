package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunArgsVersionAndHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runArgs([]string{"--version"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "dockertrim ") {
		t.Fatalf("expected version exit 0, got code=%d out=%q err=%q", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = runArgs([]string{"--help"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 || !strings.Contains(stderr.String(), "--prune-safe") {
		t.Fatalf("expected help exit 0 with --prune-safe, got code=%d err=%q", code, stderr.String())
	}
}

func TestRunArgsValidationAndDemoModes(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "test.log")

	// Reject negative --idle-hours
	var stdout, stderr bytes.Buffer
	code := runArgs([]string{"--log-file", logPath, "--idle-hours", "-2"}, strings.NewReader(""), &stdout, &stderr)
	if code != 2 {
		t.Errorf("expected exit code 2 for negative --idle-hours, got %d", code)
	}

	// Reject negative --idle-cpu
	stdout.Reset()
	stderr.Reset()
	code = runArgs([]string{"--log-file", logPath, "--idle-cpu", "-0.5"}, strings.NewReader(""), &stdout, &stderr)
	if code != 2 {
		t.Errorf("expected exit code 2 for negative --idle-cpu, got %d", code)
	}

	// Demo --summary with --no-color
	stdout.Reset()
	stderr.Reset()
	code = runArgs([]string{"--log-file", logPath, "--demo", "--summary", "--no-color"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "DOCKERTRIM") || !strings.Contains(stdout.String(), "LEAK") {
		t.Errorf("unexpected demo summary: code=%d out=%q err=%q", code, stdout.String(), stderr.String())
	}

	// Demo --json
	stdout.Reset()
	stderr.Reset()
	code = runArgs([]string{"--log-file", logPath, "--demo", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("demo --json failed: code=%d err=%q", code, stderr.String())
	}
	var report map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("demo --json invalid JSON: %v", err)
	}
	if report["leak_alert_count"].(float64) < 1 {
		t.Errorf("expected leak_alert_count >= 1 in demo json, got %v", report["leak_alert_count"])
	}

	// Demo --prune-safe --dry-run --json
	stdout.Reset()
	stderr.Reset()
	code = runArgs([]string{"--log-file", logPath, "--demo", "--prune-safe", "--dry-run", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("demo --dry-run --json failed: code=%d err=%q", code, stderr.String())
	}
	var pruneOut cliPruneOutput
	if err := json.Unmarshal(stdout.Bytes(), &pruneOut); err != nil {
		t.Fatalf("invalid prune json: %v", err)
	}
	if !pruneOut.DryRun || pruneOut.TotalReclaimedBytes == 0 || len(pruneOut.Reports) != 3 {
		t.Errorf("unexpected dry-run prune output: %+v", pruneOut)
	}

	// Explicit --config file
	cfgFile := filepath.Join(tmp, "custom.json")
	if err := os.WriteFile(cfgFile, []byte(`{"idle_hours": 1.0, "ignored_containers": ["ecommerce-redis-1"]}`), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	code = runArgs([]string{"--log-file", logPath, "--config", cfgFile, "--demo", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("demo with --config failed: code=%d err=%q", code, stderr.String())
	}
}
