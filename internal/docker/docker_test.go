package docker

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/volume"
)

func TestParseRawStatsOneShotWithPrev(t *testing.T) {
	// ContainerStatsOneShot returns empty precpu_stats
	rawJSON := `{
		"cpu_stats": {
			"cpu_usage": {
				"total_usage": 400000000
			},
			"system_cpu_usage": 4000000000,
			"online_cpus": 4
		},
		"memory_stats": {
			"usage": 600000000,
			"limit": 2147483648,
			"stats": {
				"inactive_file": 100000000
			}
		},
		"networks": {
			"eth0": { "rx_bytes": 500, "tx_bytes": 700 }
		}
	}`

	prev := &cpuSample{
		totalUsage:     200000000,
		systemCPUUsage: 2000000000,
		onlineCPUs:     4,
		sampledAt:      time.Now().Add(-2 * time.Second),
	}

	cpu, mem, _, _, rx, tx, sample, err := parseRawStatsWithPrev(strings.NewReader(rawJSON), 16*1024*1024*1024, prev)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// cpuDelta = 2e8, systemDelta = 2e9, onlineCPUs = 4 -> (2e8/2e9)*4*100 = 40.0%
	if cpu < 39.9 || cpu > 40.1 {
		t.Errorf("expected CPU ~40.0%%, got %f", cpu)
	}
	// mem = 600MB - 100MB inactive_file = 500MB
	if mem != 500000000 {
		t.Errorf("expected mem 500000000, got %d", mem)
	}
	if rx != 500 || tx != 700 {
		t.Errorf("unexpected net io: rx=%d tx=%d", rx, tx)
	}
	if sample.totalUsage != 400000000 || sample.systemCPUUsage != 4000000000 {
		t.Errorf("unexpected returned sample: %+v", sample)
	}
}

func TestShortID(t *testing.T) {
	if got := ShortID("abcdef1234567890"); got != "abcdef123456" {
		t.Errorf("ShortID long = %q, want abcdef123456", got)
	}
	if got := ShortID("abc"); got != "abc" {
		t.Errorf("ShortID short = %q, want abc", got)
	}
	if got := ShortID(""); got != "" {
		t.Errorf("ShortID empty = %q, want empty", got)
	}
}

func TestDecodeLogStreamMultiplexedAndTTY(t *testing.T) {
	// 1. Multiplexed Docker stream (stdout + stderr)
	var buf bytes.Buffer
	writeFrame := func(stream byte, msg string) {
		hdr := make([]byte, 8)
		hdr[0] = stream
		binary.BigEndian.PutUint32(hdr[4:], uint32(len(msg)))
		buf.Write(hdr)
		buf.WriteString(msg)
	}
	writeFrame(1, "hello stdout\n")
	writeFrame(2, "error stderr\n")

	out := decodeLogStream(buf.Bytes())
	if !strings.Contains(out, "hello stdout") || !strings.Contains(out, "error stderr") {
		t.Errorf("expected multiplexed stdout and stderr, got: %q", out)
	}

	// 2. Raw TTY stream (must NOT lose leading 8 bytes!)
	ttyLog := "2026-12-29 raw tty first line\nsecond line\n"
	ttyOut := decodeLogStream([]byte(ttyLog))
	if ttyOut != ttyLog {
		t.Errorf("TTY log corrupted:\ngot:  %q\nwant: %q", ttyOut, ttyLog)
	}
}

func TestRedactEnvVars(t *testing.T) {
	input := []string{
		"PORT=8080",
		"DB_PASSWORD=supersecret",
		"API_TOKEN=tok_12345",
		"DATABASE_DSN=postgres://user:pass@host/db",
		"APP_ENV=production",
	}

	got := redactEnvVars(input)
	joined := strings.Join(got, "\n")

	if strings.Contains(joined, "supersecret") || strings.Contains(joined, "tok_12345") || strings.Contains(joined, "user:pass") {
		t.Errorf("sensitive value leaked in redacted env:\n%s", joined)
	}
	if !strings.Contains(joined, "PORT=8080") || !strings.Contains(joined, "APP_ENV=production") {
		t.Errorf("non-sensitive env vars lost:\n%s", joined)
	}
	if !strings.Contains(joined, "DB_PASSWORD=********") || !strings.Contains(joined, "API_TOKEN=********") {
		t.Errorf("expected masked entries:\n%s", joined)
	}
}

func TestBuildDiskAuditSummaryDeduplicationAndNegatives(t *testing.T) {
	du := types.DiskUsage{
		LayersSize: 5000, // deduplicated layers size
		BuildCache: []*types.BuildCache{
			{Size: 1000, InUse: false},
			{Size: 500, InUse: true},
		},
		Images: []*image.Summary{
			{RepoTags: []string{"<none>:<none>"}, Size: 3000, SharedSize: 2000, Containers: 0}, // unique 1000
			{RepoTags: []string{"nginx:latest"}, Size: 4000, SharedSize: 2000, Containers: 0},  // unique 2000
		},
		Containers: []*types.Container{
			{State: "running", SizeRw: 300},
			{State: "exited", SizeRw: 700},
		},
		Volumes: []*volume.Volume{
			{UsageData: &volume.UsageData{Size: 2000, RefCount: 0}},
			{UsageData: &volume.UsageData{Size: -1, RefCount: -1}},
		},
	}

	summary := buildDiskAuditSummary(du)

	// totalSpace = BuildCache(1500) + LayersSize(5000) + Containers(1000) + Volumes(2000) = 9500
	if summary.TotalDockerSpace != 9500 {
		t.Errorf("TotalDockerSpace = %d, want 9500", summary.TotalDockerSpace)
	}
	// SafeReclaimable = BuildCache unused(1000) + Dangling unique(1000) + Stopped container(700) = 2700
	if summary.SafeReclaimable != 2700 {
		t.Errorf("SafeReclaimable = %d, want 2700", summary.SafeReclaimable)
	}
	// CautionReclaim = Unused image unique(2000)
	if summary.CautionReclaim != 2000 {
		t.Errorf("CautionReclaim = %d, want 2000", summary.CautionReclaim)
	}
	// DangerReclaim = Unused volume(2000)
	if summary.DangerReclaim != 2000 {
		t.Errorf("DangerReclaim = %d, want 2000", summary.DangerReclaim)
	}
}
