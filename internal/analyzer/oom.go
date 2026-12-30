package analyzer

// OOMConfig defines thresholds for memory alerts.
type OOMConfig struct {
	WarningThresholdPercent  float64 // default 80.0%
	CriticalThresholdPercent float64 // default 90.0%
	HostRAMAlertPercent      float64 // default 30.0%
}

// DefaultOOMConfig returns the default thresholds.
func DefaultOOMConfig() OOMConfig {
	return OOMConfig{
		WarningThresholdPercent:  80.0,
		CriticalThresholdPercent: 90.0,
		HostRAMAlertPercent:      30.0,
	}
}

// EffectiveMemoryPool returns the memory pool Docker containers actually contend for
// (Docker VM RAM on Windows/macOS Docker Desktop when smaller than host RAM) and whether
// Docker is constrained by a smaller VM pool.
func EffectiveMemoryPool(hostTotalRAM, daemonMemTotal uint64) (pool uint64, isVM bool) {
	if daemonMemTotal > 0 && (hostTotalRAM == 0 || daemonMemTotal < hostTotalRAM*95/100) {
		return daemonMemTotal, hostTotalRAM > 0
	}
	return hostTotalRAM, false
}

// AnalyzeMemory checks container memory consumption against container limits and effective host/VM RAM.
func AnalyzeMemory(c *ContainerMetrics, effectiveRAM uint64, cfg OOMConfig) {
	c.IsOOMWarning = false
	c.IsOOMCritical = false
	c.IsHostRAMAlert = false

	if c.MemoryUsage == 0 {
		c.MemoryPercent = 0
		return
	}

	hasExplicitLimit := c.HasCustomLimit && c.MemoryLimit > 0 && (effectiveRAM == 0 || c.MemoryLimit < effectiveRAM)

	if hasExplicitLimit {
		c.MemoryPercent = (float64(c.MemoryUsage) / float64(c.MemoryLimit)) * 100.0
		if c.MemoryPercent >= cfg.CriticalThresholdPercent {
			c.IsOOMCritical = true
			c.IsOOMWarning = true
		} else if c.MemoryPercent >= cfg.WarningThresholdPercent {
			c.IsOOMWarning = true
		}
	} else {
		if effectiveRAM > 0 {
			c.MemoryPercent = (float64(c.MemoryUsage) / float64(effectiveRAM)) * 100.0
			if c.MemoryPercent >= cfg.HostRAMAlertPercent {
				c.IsHostRAMAlert = true
			}
		} else {
			c.MemoryPercent = 0
		}
	}
}
