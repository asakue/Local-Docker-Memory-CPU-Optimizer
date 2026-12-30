package analyzer

import (
	"math"
	"strings"
	"sync"
	"time"
)

const (
	defaultMaxMemorySamples = 20
	leakMinSamples          = 5
	leakMinElapsed          = 8 * time.Second
	leakMinTotalGrowthBytes = 2 * 1024 * 1024 // 2 MiB net growth to avoid GC noise
	leakMinRateMBPerMin     = 1.0             // >= 1.0 MB/min sustained growth
	leakMinMonotonicRatio   = 0.75
)

type memoryPoint struct {
	at    time.Time
	bytes uint64
}

// MemoryTracker keeps a bounded sliding window of RAM samples per container
// to detect sustained memory leaks and render sparklines.
type MemoryTracker struct {
	mu         sync.Mutex
	maxSamples int
	series     map[string][]memoryPoint
}

// NewMemoryTracker creates a new MemoryTracker with a default 20-sample window.
func NewMemoryTracker() *MemoryTracker {
	return &MemoryTracker{
		maxSamples: defaultMaxMemorySamples,
		series:     make(map[string][]memoryPoint),
	}
}

// Record appends a memory measurement for containerID.
func (t *MemoryTracker) Record(containerID string, memBytes uint64, now time.Time) {
	if t == nil || containerID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	pts := append(t.series[containerID], memoryPoint{at: now, bytes: memBytes})
	if len(pts) > t.maxSamples {
		pts = pts[len(pts)-t.maxSamples:]
	}
	t.series[containerID] = pts
}

// Prune removes tracked series for containers no longer present.
func (t *MemoryTracker) Prune(activeIDs map[string]struct{}) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for id := range t.series {
		if _, ok := activeIDs[id]; !ok {
			delete(t.series, id)
		}
	}
}

// History returns a copy of recent memory usage values for containerID.
func (t *MemoryTracker) History(containerID string) []uint64 {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	pts := t.series[containerID]
	if len(pts) == 0 {
		return nil
	}
	out := make([]uint64, len(pts))
	for i, p := range pts {
		out[i] = p.bytes
	}
	return out
}

// AnalyzeLeak populates MemoryHistory, IsMemoryLeak, and MemoryLeakMBPerMin on c.
func (t *MemoryTracker) AnalyzeLeak(c *ContainerMetrics) {
	if t == nil || c == nil {
		return
	}
	if c.Status != "running" {
		c.IsMemoryLeak = false
		c.MemoryLeakMBPerMin = 0
		return
	}

	t.mu.Lock()
	pts := append([]memoryPoint(nil), t.series[c.ID]...)
	t.mu.Unlock()

	if len(pts) > 0 {
		hist := make([]uint64, len(pts))
		for i, p := range pts {
			hist[i] = p.bytes
		}
		c.MemoryHistory = hist
	}

	c.IsMemoryLeak = false
	c.MemoryLeakMBPerMin = 0

	if len(pts) < leakMinSamples {
		return
	}

	first := pts[0]
	last := pts[len(pts)-1]
	elapsed := last.at.Sub(first.at)
	if elapsed < leakMinElapsed {
		return
	}
	if last.bytes <= first.bytes {
		return
	}

	netGrowth := last.bytes - first.bytes
	if netGrowth < leakMinTotalGrowthBytes {
		return
	}

	nonDecreasing := 0
	strictlyIncreasing := 0
	intervals := len(pts) - 1
	for i := 1; i < len(pts); i++ {
		if pts[i].bytes >= pts[i-1].bytes {
			nonDecreasing++
		}
		if pts[i].bytes > pts[i-1].bytes {
			strictlyIncreasing++
		}
	}

	ratio := float64(nonDecreasing) / float64(intervals)
	if ratio < leakMinMonotonicRatio || strictlyIncreasing < 3 {
		return
	}

	mbGrowth := float64(netGrowth) / (1024.0 * 1024.0)
	minutes := elapsed.Minutes()
	if minutes <= 0 {
		return
	}
	rate := mbGrowth / minutes
	if rate < leakMinRateMBPerMin {
		return
	}

	c.IsMemoryLeak = true
	c.MemoryLeakMBPerMin = math.Round(rate*10) / 10
}

// Sparkline renders a compact Unicode bar chart (▁▂▃▄▅▆▇█) for the most recent values.
func Sparkline(values []uint64, maxBars int) string {
	if len(values) < 2 || maxBars <= 0 {
		return ""
	}
	if len(values) > maxBars {
		values = values[len(values)-maxBars:]
	}

	minVal, maxVal := values[0], values[0]
	for _, v := range values[1:] {
		if v < minVal {
			minVal = v
		}
		if v > maxVal {
			maxVal = v
		}
	}

	blocks := []rune("▁▂▃▄▅▆▇█")
	var b strings.Builder
	b.Grow(len(values) * 3)

	if maxVal == minVal {
		for range values {
			b.WriteRune(blocks[1])
		}
		return b.String()
	}

	span := float64(maxVal - minVal)
	for _, v := range values {
		norm := float64(v-minVal) / span
		idx := int(math.Round(norm * float64(len(blocks)-1)))
		if idx < 0 {
			idx = 0
		}
		if idx >= len(blocks) {
			idx = len(blocks) - 1
		}
		b.WriteRune(blocks[idx])
	}
	return b.String()
}
