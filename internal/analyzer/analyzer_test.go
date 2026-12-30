package analyzer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAnalyzeIdle(t *testing.T) {
	now := time.Now()
	cfg := IdleConfig{
		CPUThresholdPercent: 0.1,
		MinDuration:         2 * time.Hour,
	}

	tests := []struct {
		name     string
		c        ContainerMetrics
		wantIdle bool
	}{
		{
			name: "running but active CPU",
			c: ContainerMetrics{
				Status:     "running",
				StartedAt:  now.Add(-3 * time.Hour),
				CPUPercent: 2.5,
				NetRxBytes: 100,
			},
			wantIdle: false,
		},
		{
			name: "running, 0% CPU, 3 hours old, 0 net rx",
			c: ContainerMetrics{
				Status:     "running",
				StartedAt:  now.Add(-3 * time.Hour),
				CPUPercent: 0.0,
				NetRxBytes: 0,
			},
			wantIdle: true,
		},
		{
			name: "running, 0% CPU, but just started 10 minutes ago",
			c: ContainerMetrics{
				Status:     "running",
				StartedAt:  now.Add(-10 * time.Minute),
				CPUPercent: 0.0,
				NetRxBytes: 0,
			},
			wantIdle: false,
		},
		{
			name: "exited container",
			c: ContainerMetrics{
				Status:     "exited",
				StartedAt:  now.Add(-5 * time.Hour),
				CPUPercent: 0.0,
			},
			wantIdle: false,
		},
		{
			name: "idle by stats, but exempted via IgnoredProjects",
			c: ContainerMetrics{
				Project:    "infra-keepalive",
				Status:     "running",
				StartedAt:  now.Add(-5 * time.Hour),
				CPUPercent: 0.0,
				NetRxBytes: 0,
			},
			wantIdle: false,
		},
	}

	cfg.IgnoredProjects = []string{"infra-keepalive"}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			AnalyzeIdle(&tt.c, cfg, now)
			if tt.c.IsIdle != tt.wantIdle {
				t.Errorf("AnalyzeIdle() = %v, want %v", tt.c.IsIdle, tt.wantIdle)
			}
		})
	}
}

func TestAnalyzeMemory(t *testing.T) {
	hostRAM := uint64(16 * 1024 * 1024 * 1024) // 16 GB
	oomCfg := DefaultOOMConfig()

	// Container with explicit 1GB limit using 950MB -> critical
	c1 := ContainerMetrics{
		MemoryUsage:    950 * 1024 * 1024,
		MemoryLimit:    1024 * 1024 * 1024,
		HasCustomLimit: true,
	}
	AnalyzeMemory(&c1, hostRAM, oomCfg)
	if !c1.IsOOMCritical {
		t.Errorf("expected c1 to have critical OOM alert, got percent %f", c1.MemoryPercent)
	}

	// Container with explicit 1GB limit using 850MB -> warning
	c2 := ContainerMetrics{
		MemoryUsage:    850 * 1024 * 1024,
		MemoryLimit:    1024 * 1024 * 1024,
		HasCustomLimit: true,
	}
	AnalyzeMemory(&c2, hostRAM, oomCfg)
	if !c2.IsOOMWarning || c2.IsOOMCritical {
		t.Errorf("expected c2 to have OOM warning, got percent %f", c2.MemoryPercent)
	}

	// Container with no custom limit, using 6GB out of 16GB (37.5%) -> host RAM alert
	c3 := ContainerMetrics{
		MemoryUsage:    6 * 1024 * 1024 * 1024,
		MemoryLimit:    hostRAM,
		HasCustomLimit: false,
	}
	AnalyzeMemory(&c3, hostRAM, oomCfg)
	if !c3.IsHostRAMAlert {
		t.Errorf("expected c3 to trigger host RAM alert, got percent %f", c3.MemoryPercent)
	}
}

func TestReclaimableRiskAndSummary(t *testing.T) {
	items := []ReclaimableItem{
		{ID: "c1", Category: "Build Cache", Size: 1000},
		{ID: "i1", Category: "Dangling Images", Size: 2000},
		{ID: "u1", Category: "Unused Images", Size: 3000},
		{ID: "v1", Category: "Unused Volumes", Size: 4000},
	}

	summary := CalculateDiskSummary(items, 15000)

	if summary.SafeReclaimable != 3000 {
		t.Errorf("expected SafeReclaimable 3000, got %d", summary.SafeReclaimable)
	}
	if summary.CautionReclaim != 3000 {
		t.Errorf("expected CautionReclaim 3000, got %d", summary.CautionReclaim)
	}
	if summary.DangerReclaim != 4000 {
		t.Errorf("expected DangerReclaim 4000, got %d", summary.DangerReclaim)
	}

	// Check safe items default selected
	for _, item := range summary.Items {
		if item.Risk == RiskSafe && !item.Selected {
			t.Errorf("expected safe item %s to be selected by default", item.ID)
		}
		if item.Risk != RiskSafe && item.Selected {
			t.Errorf("expected non-safe item %s to NOT be selected by default", item.ID)
		}
	}
}

func TestCalculateDiskSummaryClampsNegativeValues(t *testing.T) {
	items := []ReclaimableItem{
		{ID: "neg", Category: "Build Cache", Size: -500},
	}
	summary := CalculateDiskSummary(items, -1000)
	if summary.TotalDockerSpace != 0 {
		t.Errorf("expected TotalDockerSpace 0, got %d", summary.TotalDockerSpace)
	}
	if summary.SafeReclaimable != 0 || summary.Items[0].Size != 0 {
		t.Errorf("expected negative item size clamped to 0, got %+v", summary)
	}
}

func TestLoadAppConfigFromPath(t *testing.T) {
	tmp := t.TempDir()
	validPath := filepath.Join(tmp, ".dockertrim.json")
	if err := os.WriteFile(validPath, []byte(`{"idle_hours": 4.5, "ignored_projects": ["db"]}`), 0644); err != nil {
		t.Fatalf("write valid config: %v", err)
	}

	cfg, err := LoadAppConfigFromPath(validPath)
	if err != nil {
		t.Fatalf("LoadAppConfigFromPath valid failed: %v", err)
	}
	if cfg.IdleHours != 4.5 || cfg.IdleCPU != 0.1 || len(cfg.IgnoredProjects) != 1 || cfg.IgnoredProjects[0] != "db" {
		t.Errorf("unexpected parsed config: %+v", cfg)
	}

	invalidPath := filepath.Join(tmp, "bad.json")
	if err := os.WriteFile(invalidPath, []byte(`{bad json`), 0644); err != nil {
		t.Fatalf("write invalid config: %v", err)
	}
	if _, err := LoadAppConfigFromPath(invalidPath); err == nil {
		t.Errorf("expected error for malformed JSON config")
	}
}

func TestMemoryTrackerLeakDetectionAndSparkline(t *testing.T) {
	tracker := NewMemoryTracker()
	base := time.Now().Add(-30 * time.Second)

	// Simulate sustained memory leak: +10 MiB every 5 seconds (~120 MB/min)
	for i := 0; i < 6; i++ {
		tracker.Record("leaker", uint64(100+i*10)*1024*1024, base.Add(time.Duration(i*5)*time.Second))
	}
	cLeak := ContainerMetrics{ID: "leaker", Status: "running"}
	tracker.AnalyzeLeak(&cLeak)
	if !cLeak.IsMemoryLeak || cLeak.MemoryLeakMBPerMin < 100 {
		t.Errorf("expected memory leak detected (~120 MB/m), got leak=%v rate=%f", cLeak.IsMemoryLeak, cLeak.MemoryLeakMBPerMin)
	}
	if len(cLeak.MemoryHistory) != 6 {
		t.Errorf("expected 6 history samples, got %d", len(cLeak.MemoryHistory))
	}

	// Simulate stable / oscillating GC memory -> must NOT trigger leak
	stableSamples := []uint64{100, 115, 102, 118, 101, 103}
	for i, mb := range stableSamples {
		tracker.Record("stable", mb*1024*1024, base.Add(time.Duration(i*5)*time.Second))
	}
	cStable := ContainerMetrics{ID: "stable", Status: "running"}
	tracker.AnalyzeLeak(&cStable)
	if cStable.IsMemoryLeak {
		t.Errorf("expected stable container NOT to trigger memory leak, got rate=%f", cStable.MemoryLeakMBPerMin)
	}

	// Verify sparkline
	sp := Sparkline([]uint64{10, 20, 30, 40, 50}, 5)
	if len([]rune(sp)) != 5 {
		t.Errorf("expected 5-bar sparkline, got %q", sp)
	}
}

func TestAnalyzeIdleWithNetDelta(t *testing.T) {
	now := time.Now()
	cfg := DefaultIdleConfig()

	// Container received startup traffic hours ago (NetRxBytes > 0), currently 0.05% CPU and 0 new traffic -> IDLE!
	cIdle := ContainerMetrics{
		Status:      "running",
		StartedAt:   now.Add(-4 * time.Hour),
		CPUPercent:  0.05,
		NetRxBytes:  50000,
		NetRxDelta:  0,
		HasNetDelta: true,
	}
	AnalyzeIdle(&cIdle, cfg, now)
	if !cIdle.IsIdle {
		t.Errorf("expected container with low CPU and 0 NetRxDelta to be marked Idle")
	}

	// Same container but receiving active traffic -> NOT idle
	cActive := cIdle
	cActive.NetRxDelta = 1024
	AnalyzeIdle(&cActive, cfg, now)
	if cActive.IsIdle {
		t.Errorf("expected container with active NetRxDelta to NOT be marked Idle")
	}
}

func TestEffectiveMemoryPoolAndAddIgnoredContainer(t *testing.T) {
	pool, isVM := EffectiveMemoryPool(32<<30, 8<<30)
	if pool != 8<<30 || !isVM {
		t.Errorf("expected VM pool 8GB (isVM=true), got pool=%d isVM=%v", pool, isVM)
	}
	pool2, isVM2 := EffectiveMemoryPool(16<<30, 16<<30)
	if pool2 != 16<<30 || isVM2 {
		t.Errorf("expected host pool 16GB (isVM=false), got pool=%d isVM=%v", pool2, isVM2)
	}

	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, ".dockertrim.json")
	cfg, savedPath, err := AddIgnoredContainer(cfgPath, "my-redis")
	if err != nil || savedPath != cfgPath || len(cfg.IgnoredContainers) != 1 {
		t.Fatalf("AddIgnoredContainer failed: cfg=%+v path=%s err=%v", cfg, savedPath, err)
	}
	// Adding again should be idempotent
	cfg2, _, err := AddIgnoredContainer(cfgPath, "MY-REDIS")
	if err != nil || len(cfg2.IgnoredContainers) != 1 {
		t.Errorf("expected idempotent ignore add, got %+v err=%v", cfg2.IgnoredContainers, err)
	}
}
