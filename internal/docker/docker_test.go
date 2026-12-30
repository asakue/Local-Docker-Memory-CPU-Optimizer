package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dockertrim/internal/analyzer"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/go-connections/nat"
)

type fakeDockerClient struct {
	infoMemTotal      int64
	containers        []types.Container
	inspectFn         func(id string) (types.ContainerJSON, error)
	statsFn           func(id string) (string, error)
	oneShotFn         func(id string) (string, error)
	logsRaw           []byte
	diskUsage         types.DiskUsage
	volumesPruneCalls atomic.Int32
	volumesFailAll    bool
	buildPruneCalls   atomic.Int32
	buildFailAll      bool
	inspectCalls      atomic.Int32
	statsCalls        atomic.Int32
	oneShotCalls      atomic.Int32
	startedIDs        []string
	pausedIDs         []string
	unpausedIDs       []string
}

func (f *fakeDockerClient) Ping(ctx context.Context) (types.Ping, error) { return types.Ping{}, nil }
func (f *fakeDockerClient) Info(ctx context.Context) (system.Info, error) {
	return system.Info{MemTotal: f.infoMemTotal}, nil
}
func (f *fakeDockerClient) Close() error { return nil }
func (f *fakeDockerClient) ContainerList(ctx context.Context, options container.ListOptions) ([]types.Container, error) {
	return f.containers, nil
}
func (f *fakeDockerClient) ContainerInspect(ctx context.Context, containerID string) (types.ContainerJSON, error) {
	f.inspectCalls.Add(1)
	if f.inspectFn != nil {
		return f.inspectFn(containerID)
	}
	return types.ContainerJSON{}, errors.New("not found")
}
func (f *fakeDockerClient) ContainerStats(ctx context.Context, containerID string, stream bool) (container.StatsResponseReader, error) {
	f.statsCalls.Add(1)
	body, err := f.statsFn(containerID)
	if err != nil {
		return container.StatsResponseReader{}, err
	}
	return container.StatsResponseReader{Body: io.NopCloser(strings.NewReader(body))}, nil
}
func (f *fakeDockerClient) ContainerStatsOneShot(ctx context.Context, containerID string) (container.StatsResponseReader, error) {
	f.oneShotCalls.Add(1)
	if f.oneShotFn == nil {
		return container.StatsResponseReader{}, errors.New("oneshot unsupported")
	}
	body, err := f.oneShotFn(containerID)
	if err != nil {
		return container.StatsResponseReader{}, err
	}
	return container.StatsResponseReader{Body: io.NopCloser(strings.NewReader(body))}, nil
}
func (f *fakeDockerClient) ContainerStart(ctx context.Context, containerID string, options container.StartOptions) error {
	f.startedIDs = append(f.startedIDs, containerID)
	return nil
}
func (f *fakeDockerClient) ContainerStop(ctx context.Context, containerID string, options container.StopOptions) error {
	return nil
}
func (f *fakeDockerClient) ContainerPause(ctx context.Context, containerID string) error {
	f.pausedIDs = append(f.pausedIDs, containerID)
	return nil
}
func (f *fakeDockerClient) ContainerUnpause(ctx context.Context, containerID string) error {
	f.unpausedIDs = append(f.unpausedIDs, containerID)
	return nil
}
func (f *fakeDockerClient) ContainerRestart(ctx context.Context, containerID string, options container.StopOptions) error {
	return nil
}
func (f *fakeDockerClient) ContainerRemove(ctx context.Context, containerID string, options container.RemoveOptions) error {
	return nil
}
func (f *fakeDockerClient) ContainerLogs(ctx context.Context, containerID string, options container.LogsOptions) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(f.logsRaw)), nil
}
func (f *fakeDockerClient) DiskUsage(ctx context.Context, options types.DiskUsageOptions) (types.DiskUsage, error) {
	return f.diskUsage, nil
}
func (f *fakeDockerClient) BuildCachePrune(ctx context.Context, opts types.BuildCachePruneOptions) (*types.BuildCachePruneReport, error) {
	f.buildPruneCalls.Add(1)
	if f.buildFailAll && opts.All {
		return nil, errors.New("all unsupported")
	}
	return &types.BuildCachePruneReport{SpaceReclaimed: 1024, CachesDeleted: []string{"c1"}}, nil
}
func (f *fakeDockerClient) ImagesPrune(ctx context.Context, pruneFilters filters.Args) (image.PruneReport, error) {
	return image.PruneReport{SpaceReclaimed: 2048, ImagesDeleted: []image.DeleteResponse{{Deleted: "img1"}}}, nil
}
func (f *fakeDockerClient) ContainersPrune(ctx context.Context, pruneFilters filters.Args) (container.PruneReport, error) {
	return container.PruneReport{SpaceReclaimed: 512, ContainersDeleted: []string{"ctr1"}}, nil
}
func (f *fakeDockerClient) VolumesPrune(ctx context.Context, pruneFilters filters.Args) (volume.PruneReport, error) {
	f.volumesPruneCalls.Add(1)
	if f.volumesFailAll && pruneFilters.Contains("all") {
		return volume.PruneReport{}, errors.New("invalid filter 'all'")
	}
	return volume.PruneReport{SpaceReclaimed: 4096, VolumesDeleted: []string{"vol1"}}, nil
}

func TestParseRawStatsOneShotWithPrev(t *testing.T) {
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
	if cpu < 39.9 || cpu > 40.1 {
		t.Errorf("expected CPU ~40.0%%, got %f", cpu)
	}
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
		LayersSize: 5000,
		BuildCache: []*types.BuildCache{
			{Size: 1000, InUse: false},
			{Size: 500, InUse: true},
		},
		Images: []*image.Summary{
			{RepoTags: []string{"<none>:<none>"}, Size: 3000, SharedSize: 2000, Containers: 0},
			{RepoTags: []string{"nginx:latest"}, Size: 4000, SharedSize: 2000, Containers: 0},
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

	if summary.TotalDockerSpace != 9500 {
		t.Errorf("TotalDockerSpace = %d, want 9500", summary.TotalDockerSpace)
	}
	if summary.SafeReclaimable != 2700 {
		t.Errorf("SafeReclaimable = %d, want 2700", summary.SafeReclaimable)
	}
	if summary.CautionReclaim != 2000 {
		t.Errorf("CautionReclaim = %d, want 2000", summary.CautionReclaim)
	}
	if summary.DangerReclaim != 2000 {
		t.Errorf("DangerReclaim = %d, want 2000", summary.DangerReclaim)
	}
}

func TestDockerServiceStatsCachingOneShotAndPausedRAM(t *testing.T) {
	started := time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339Nano)
	fake := &fakeDockerClient{
		infoMemTotal: 8 * 1024 * 1024 * 1024, // simulate 8 GB WSL2 VM on 32 GB host
		inspectFn: func(id string) (types.ContainerJSON, error) {
			memLimit := int64(0)
			if id == "limited" {
				memLimit = 512 * 1024 * 1024
			}
			return types.ContainerJSON{
				ContainerJSONBase: &types.ContainerJSONBase{
					ID:         id,
					State:      &types.ContainerState{Running: true, StartedAt: started},
					HostConfig: &container.HostConfig{Resources: container.Resources{Memory: memLimit}},
				},
			}, nil
		},
		statsFn: func(id string) (string, error) {
			return `{"cpu_stats":{"cpu_usage":{"total_usage":200000000},"system_cpu_usage":2000000000,"online_cpus":2},"precpu_stats":{"cpu_usage":{"total_usage":100000000},"system_cpu_usage":1000000000,"online_cpus":2},"memory_stats":{"usage":400000000,"limit":8589934592}}`, nil
		},
		oneShotFn: func(id string) (string, error) {
			return `{"cpu_stats":{"cpu_usage":{"total_usage":300000000},"system_cpu_usage":3000000000,"online_cpus":2},"memory_stats":{"usage":420000000,"limit":8589934592}}`, nil
		},
	}

	svc := newDockerService(fake)
	if svc.DaemonMemTotal() != 8*1024*1024*1024 {
		t.Fatalf("expected daemonMemTotal 8GB, got %d", svc.DaemonMemTotal())
	}

	hostRAM := uint64(32 * 1024 * 1024 * 1024)
	ctrs := []analyzer.ContainerMetrics{
		{ID: "unlimited", Name: "web", Status: "running"},
		{ID: "limited", Name: "db", Status: "running"},
		{ID: "paused1", Name: "worker", Status: "paused"},
		{ID: "stopped1", Name: "old", Status: "exited"},
	}

	// First enrichment: calls ContainerInspect once per running/paused container & ContainerStats(stream=false)
	ctrs = svc.EnrichContainerMetrics(context.Background(), ctrs, hostRAM)
	if ctrs[0].HasCustomLimit {
		t.Errorf("unlimited container on 8GB VM / 32GB host must NOT have HasCustomLimit=true")
	}
	if !ctrs[1].HasCustomLimit || ctrs[1].MemoryLimit != 512*1024*1024 {
		t.Errorf("limited container expected custom limit 512MB, got custom=%v limit=%d", ctrs[1].HasCustomLimit, ctrs[1].MemoryLimit)
	}
	if ctrs[2].MemoryUsage != 400000000 || ctrs[2].CPUPercent != 0 {
		t.Errorf("paused container should retain RAM (400MB) with 0%% CPU, got ram=%d cpu=%f", ctrs[2].MemoryUsage, ctrs[2].CPUPercent)
	}
	if fake.inspectCalls.Load() != 3 {
		t.Errorf("expected 3 inspect calls on first tick, got %d", fake.inspectCalls.Load())
	}
	if fake.statsCalls.Load() != 3 || fake.oneShotCalls.Load() != 0 {
		t.Errorf("expected 3 stream=false calls and 0 oneshot on first tick, got stats=%d oneshot=%d", fake.statsCalls.Load(), fake.oneShotCalls.Load())
	}

	// Second enrichment: uses metaCache (0 new inspects!) and ContainerStatsOneShot!
	ctrs = svc.EnrichContainerMetrics(context.Background(), ctrs, hostRAM)
	if fake.inspectCalls.Load() != 3 {
		t.Errorf("expected cached metadata on second tick (still 3 inspect calls), got %d", fake.inspectCalls.Load())
	}
	if fake.oneShotCalls.Load() != 3 {
		t.Errorf("expected 3 ContainerStatsOneShot calls on second tick, got %d", fake.oneShotCalls.Load())
	}
	if ctrs[0].CPUPercent < 19.9 || ctrs[0].CPUPercent > 20.1 {
		t.Errorf("expected ~20%% CPU delta from oneshot cache, got %f", ctrs[0].CPUPercent)
	}
}

func TestDockerServicePauseToggleAndInspectNilConfig(t *testing.T) {
	fake := &fakeDockerClient{
		inspectFn: func(id string) (types.ContainerJSON, error) {
			switch id {
			case "running1":
				return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: id, State: &types.ContainerState{Running: true}}}, nil
			case "paused1":
				return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: id, State: &types.ContainerState{Running: true, Paused: true}}}, nil
			case "exited1":
				return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: id, State: &types.ContainerState{Running: false, Status: "exited"}}}, nil
			case "nilcfg":
				return types.ContainerJSON{
					ContainerJSONBase: &types.ContainerJSONBase{ID: "short", Name: "/app", Image: "alpine:3"},
					NetworkSettings: &types.NetworkSettings{
						NetworkSettingsBase: types.NetworkSettingsBase{
							Ports: nat.PortMap{"80/tcp": {{HostIP: "", HostPort: "8080"}}},
						},
						Networks: map[string]*network.EndpointSettings{
							"bridge": {IPAddress: "172.17.0.2"},
						},
					},
					Config: nil,
				}, nil
			}
			return types.ContainerJSON{}, errors.New("not found")
		},
	}

	svc := newDockerService(fake)
	ctx := context.Background()

	if err := svc.PauseContainer(ctx, "running1"); err != nil {
		t.Fatalf("PauseContainer running failed: %v", err)
	}
	if len(fake.pausedIDs) != 1 || fake.pausedIDs[0] != "running1" {
		t.Errorf("expected ContainerPause called for running1, got %v", fake.pausedIDs)
	}

	if err := svc.PauseContainer(ctx, "paused1"); err != nil {
		t.Fatalf("PauseContainer paused failed: %v", err)
	}
	if len(fake.unpausedIDs) != 1 || fake.unpausedIDs[0] != "paused1" {
		t.Errorf("expected ContainerUnpause called for paused1, got %v", fake.unpausedIDs)
	}

	if err := svc.PauseContainer(ctx, "exited1"); err == nil {
		t.Errorf("expected clear error pausing an exited container")
	}

	details, err := svc.InspectContainerDetails(ctx, "nilcfg")
	if err != nil {
		t.Fatalf("InspectContainerDetails nil config failed: %v", err)
	}
	if details.Image != "alpine:3" || details.IPAddress != "172.17.0.2" || len(details.Ports) != 1 {
		t.Errorf("unexpected inspect details: %+v", details)
	}
}

func TestDockerServicePruneFallbacks(t *testing.T) {
	fake := &fakeDockerClient{
		volumesFailAll: true,
		buildFailAll:   true,
	}
	svc := newDockerService(fake)
	ctx := context.Background()

	rep, err := svc.PruneCategory(ctx, "unused_volumes")
	if err != nil || rep.SpaceReclaimed != 4096 || fake.volumesPruneCalls.Load() != 2 {
		t.Errorf("expected unused_volumes fallback success (2 calls, 4096 bytes), got rep=%+v err=%v calls=%d", rep, err, fake.volumesPruneCalls.Load())
	}

	rep2, err := svc.PruneCategory(ctx, "build_cache")
	if err != nil || rep2.SpaceReclaimed != 1024 || fake.buildPruneCalls.Load() != 2 {
		t.Errorf("expected build_cache fallback success (2 calls, 1024 bytes), got rep=%+v err=%v calls=%d", rep2, err, fake.buildPruneCalls.Load())
	}

	if _, err := svc.PruneCategory(ctx, "does_not_exist"); err == nil {
		t.Errorf("expected error for unknown prune category")
	}

	// StartContainer and PruneSafe
	if err := svc.StartContainer(ctx, "stopped1"); err != nil {
		t.Fatalf("StartContainer failed: %v", err)
	}
	if len(fake.startedIDs) != 1 || fake.startedIDs[0] != "stopped1" {
		t.Errorf("expected ContainerStart called for stopped1, got %v", fake.startedIDs)
	}

	safeReports, safeTotal := svc.PruneSafe(ctx)
	if len(safeReports) != 3 || safeTotal != 1024+2048+512 {
		t.Errorf("unexpected PruneSafe result: reports=%d total=%d", len(safeReports), safeTotal)
	}
}
