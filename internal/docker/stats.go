package docker

import (
	"context"
	"encoding/json"
	"io"
	"sync"
	"time"

	"dockertrim/internal/analyzer"
	"dockertrim/internal/logger"
)

const (
	maxStatsWorkers = 8
	cpuSampleMaxAge = 30 * time.Second
)

// RawDockerStats mirrors the relevant fields from Docker stats JSON response.
type RawDockerStats struct {
	Read    time.Time `json:"read"`
	PreRead time.Time `json:"preread"`

	CPUStats struct {
		CPUUsage struct {
			TotalUsage  uint64   `json:"total_usage"`
			PercpuUsage []uint64 `json:"percpu_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs     uint32 `json:"online_cpus"`
	} `json:"cpu_stats"`

	PreCPUStats struct {
		CPUUsage struct {
			TotalUsage  uint64   `json:"total_usage"`
			PercpuUsage []uint64 `json:"percpu_usage"`
		} `json:"cpu_usage"`
		SystemCPUUsage uint64 `json:"system_cpu_usage"`
		OnlineCPUs     uint32 `json:"online_cpus"`
	} `json:"precpu_stats"`

	MemoryStats struct {
		Usage uint64 `json:"usage"`
		Limit uint64 `json:"limit"`
		Stats struct {
			Cache        uint64 `json:"cache"`         // cgroups v1
			InactiveFile uint64 `json:"inactive_file"` // cgroups v2
		} `json:"stats"`
	} `json:"memory_stats"`

	Networks map[string]struct {
		RxBytes uint64 `json:"rx_bytes"`
		TxBytes uint64 `json:"tx_bytes"`
	} `json:"networks"`
}

// ParseRawStats parses the JSON stream from ContainerStats into CPU%, RAM, and Net I/O.
func ParseRawStats(r io.Reader, hostTotalRAM uint64) (cpuPercent float64, memUsage uint64, memLimit uint64, hasCustomLimit bool, netRx uint64, netTx uint64, err error) {
	cpuPercent, memUsage, memLimit, hasCustomLimit, netRx, netTx, _, err = parseRawStatsWithPrev(r, hostTotalRAM, nil)
	return
}

func parseRawStatsWithPrev(r io.Reader, hostTotalRAM uint64, prev *cpuSample) (cpuPercent float64, memUsage uint64, memLimit uint64, hasCustomLimit bool, netRx uint64, netTx uint64, sample cpuSample, err error) {
	var stats RawDockerStats
	if err = json.NewDecoder(r).Decode(&stats); err != nil {
		return 0, 0, 0, false, 0, 0, cpuSample{}, err
	}

	// 1. Calculate CPU Percent
	prevTotal := stats.PreCPUStats.CPUUsage.TotalUsage
	prevSystem := stats.PreCPUStats.SystemCPUUsage
	if prevSystem == 0 && prev != nil && prev.systemCPUUsage > 0 {
		prevTotal = prev.totalUsage
		prevSystem = prev.systemCPUUsage
	}

	cpuDelta := float64(stats.CPUStats.CPUUsage.TotalUsage) - float64(prevTotal)
	systemDelta := float64(stats.CPUStats.SystemCPUUsage) - float64(prevSystem)
	numCPUs := float64(stats.CPUStats.OnlineCPUs)
	if numCPUs == 0 {
		numCPUs = float64(len(stats.CPUStats.CPUUsage.PercpuUsage))
		if numCPUs == 0 && prev != nil && prev.onlineCPUs > 0 {
			numCPUs = float64(prev.onlineCPUs)
		}
		if numCPUs == 0 {
			numCPUs = 1
		}
	}

	if systemDelta > 0.0 && cpuDelta > 0.0 {
		cpuPercent = (cpuDelta / systemDelta) * numCPUs * 100.0
	}

	sample = cpuSample{
		totalUsage:     stats.CPUStats.CPUUsage.TotalUsage,
		systemCPUUsage: stats.CPUStats.SystemCPUUsage,
		onlineCPUs:     uint32(numCPUs),
		sampledAt:      time.Now(),
	}

	// 2. Calculate Memory Usage (Working Set: Usage minus cached/inactive_file)
	memUsage = stats.MemoryStats.Usage
	if stats.MemoryStats.Stats.InactiveFile > 0 && stats.MemoryStats.Stats.InactiveFile < memUsage {
		memUsage -= stats.MemoryStats.Stats.InactiveFile
	} else if stats.MemoryStats.Stats.Cache > 0 && stats.MemoryStats.Stats.Cache < memUsage {
		memUsage -= stats.MemoryStats.Stats.Cache
	}

	memLimit = stats.MemoryStats.Limit
	// Heuristic fallback when inspect metadata isn't available
	if hostTotalRAM > 0 && memLimit > 0 && memLimit < hostTotalRAM {
		hasCustomLimit = true
	}

	// 3. Network I/O
	for _, net := range stats.Networks {
		netRx += net.RxBytes
		netTx += net.TxBytes
	}

	return cpuPercent, memUsage, memLimit, hasCustomLimit, netRx, netTx, sample, nil
}

func (s *DockerService) getContainerMeta(ctx context.Context, containerID string) (containerMeta, bool) {
	s.mu.RLock()
	meta, ok := s.metaCache[containerID]
	s.mu.RUnlock()
	if ok {
		return meta, true
	}

	inspect, err := s.cli.ContainerInspect(ctx, containerID)
	if err != nil {
		return containerMeta{}, false
	}

	var result containerMeta
	if inspect.State != nil {
		result.startedAt, _ = time.Parse(time.RFC3339Nano, inspect.State.StartedAt)
	}
	if inspect.HostConfig != nil && inspect.HostConfig.Memory > 0 {
		result.hasCustomLimit = true
		result.memoryLimit = uint64(inspect.HostConfig.Memory)
	}

	s.mu.Lock()
	s.metaCache[containerID] = result
	s.mu.Unlock()

	return result, true
}

// FetchContainerStats fetches live metrics for a single container, leveraging
// cached metadata and ContainerStatsOneShot when a recent CPU sample is available.
func (s *DockerService) FetchContainerStats(ctx context.Context, containerID string, hostTotalRAM uint64) (cpuPercent float64, memUsage uint64, memLimit uint64, hasCustomLimit bool, netRx uint64, netTx uint64, startedAt time.Time, err error) {
	meta, hasMeta := s.getContainerMeta(ctx, containerID)
	if hasMeta {
		startedAt = meta.startedAt
	}

	var prevPtr *cpuSample
	s.mu.RLock()
	if prev, ok := s.cpuCache[containerID]; ok && time.Since(prev.sampledAt) <= cpuSampleMaxAge {
		prevCopy := prev
		prevPtr = &prevCopy
	}
	daemonMem := s.daemonMemTotal
	s.mu.RUnlock()

	// Use fast ContainerStatsOneShot (~5ms) when we already have a previous CPU sample;
	// otherwise fall back to stream=false (~1s) for an immediately accurate first CPU reading.
	var body io.ReadCloser
	if prevPtr != nil {
		resp, oneShotErr := s.cli.ContainerStatsOneShot(ctx, containerID)
		if oneShotErr == nil {
			body = resp.Body
		} else {
			logger.Warn("ContainerStatsOneShot failed for %s, falling back to ContainerStats: %v", ShortID(containerID), oneShotErr)
			prevPtr = nil
		}
	}

	if body == nil {
		resp, statsErr := s.cli.ContainerStats(ctx, containerID, false)
		if statsErr != nil {
			return 0, 0, 0, false, 0, 0, startedAt, statsErr
		}
		body = resp.Body
	}
	defer body.Close()

	effectiveHostRAM := hostTotalRAM
	if daemonMem > 0 && (effectiveHostRAM == 0 || daemonMem < effectiveHostRAM) {
		effectiveHostRAM = daemonMem
	}

	cpu, mem, limit, customLimit, rx, tx, sample, err := parseRawStatsWithPrev(body, effectiveHostRAM, prevPtr)
	if err != nil {
		return 0, 0, 0, false, 0, 0, startedAt, err
	}

	if sample.systemCPUUsage > 0 {
		s.mu.Lock()
		s.cpuCache[containerID] = sample
		s.mu.Unlock()
	}

	// Authoritative memory limit from ContainerInspect avoids false positives on Docker Desktop VMs
	if hasMeta {
		customLimit = meta.hasCustomLimit
		if meta.hasCustomLimit && meta.memoryLimit > 0 {
			limit = meta.memoryLimit
		}
	}

	return cpu, mem, limit, customLimit, rx, tx, startedAt, nil
}

// EnrichContainerMetrics updates metrics for all running and paused containers using a bounded worker pool.
func (s *DockerService) EnrichContainerMetrics(ctx context.Context, containers []analyzer.ContainerMetrics, hostTotalRAM uint64) []analyzer.ContainerMetrics {
	if s == nil || s.cli == nil {
		return containers
	}

	// Prune stale cache entries for containers that stopped or were removed
	activeIDs := make(map[string]struct{}, len(containers))
	for _, c := range containers {
		if c.Status == "running" || c.Status == "paused" {
			activeIDs[c.ID] = struct{}{}
		}
	}
	s.mu.Lock()
	for id := range s.metaCache {
		if _, ok := activeIDs[id]; !ok {
			delete(s.metaCache, id)
		}
	}
	for id := range s.cpuCache {
		if _, ok := activeIDs[id]; !ok {
			delete(s.cpuCache, id)
		}
	}
	for id := range s.netCache {
		if _, ok := activeIDs[id]; !ok {
			delete(s.netCache, id)
		}
	}
	s.mu.Unlock()

	sem := make(chan struct{}, maxStatsWorkers)
	var wg sync.WaitGroup

	for i := range containers {
		if containers[i].Status != "running" && containers[i].Status != "paused" {
			continue
		}

		wg.Add(1)
		go func(idx int, id, status string) {
			defer wg.Done()

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			ctxTimeout, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()

			cpu, mem, limit, customLimit, rx, tx, startedAt, err := s.FetchContainerStats(ctxTimeout, id, hostTotalRAM)
			if err != nil {
				logger.Warn("Failed to fetch stats for container %s: %v", ShortID(id), err)
				return
			}

			if status == "paused" {
				cpu = 0
			}

			// Compute per-tick network I/O deltas for accurate idle detection
			var rxDelta, txDelta uint64
			hasNetDelta := false
			s.mu.Lock()
			if prevNet, ok := s.netCache[id]; ok {
				hasNetDelta = true
				if rx >= prevNet.rxBytes {
					rxDelta = rx - prevNet.rxBytes
				}
				if tx >= prevNet.txBytes {
					txDelta = tx - prevNet.txBytes
				}
			}
			s.netCache[id] = netSample{rxBytes: rx, txBytes: tx}
			s.mu.Unlock()

			containers[idx].CPUPercent = cpu
			containers[idx].MemoryUsage = mem
			containers[idx].MemoryLimit = limit
			containers[idx].HasCustomLimit = customLimit
			containers[idx].NetRxBytes = rx
			containers[idx].NetTxBytes = tx
			containers[idx].NetRxDelta = rxDelta
			containers[idx].NetTxDelta = txDelta
			containers[idx].HasNetDelta = hasNetDelta
			if !startedAt.IsZero() {
				containers[idx].StartedAt = startedAt
			}
		}(i, containers[i].ID, containers[i].Status)
	}

	wg.Wait()
	return containers
}
