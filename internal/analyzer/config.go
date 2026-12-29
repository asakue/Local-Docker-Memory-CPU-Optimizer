package analyzer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// AppConfig represents persistent settings stored in .dockertrim.json.
type AppConfig struct {
	IdleHours         float64  `json:"idle_hours"`
	IdleCPU           float64  `json:"idle_cpu"`
	IgnoredProjects   []string `json:"ignored_projects"`
	IgnoredContainers []string `json:"ignored_containers"`
}

// DefaultAppConfig returns default values.
func DefaultAppConfig() AppConfig {
	return AppConfig{
		IdleHours:         2.0,
		IdleCPU:           0.1,
		IgnoredProjects:   []string{},
		IgnoredContainers: []string{},
	}
}

// LoadAppConfig attempts to load configuration from .dockertrim.json in current directory or user home.
func LoadAppConfig() AppConfig {
	cfg, _, _ := LoadAppConfigWithSource()
	return cfg
}

// LoadAppConfigFromPath loads configuration from a specific JSON file path.
func LoadAppConfigFromPath(path string) (AppConfig, error) {
	cfg := DefaultAppConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultAppConfig(), fmt.Errorf("failed to parse config %s: %w", path, err)
	}
	return cfg, nil
}

// LoadAppConfigWithSource attempts to load .dockertrim.json from current directory or user home,
// returning the parsed config, the resolved source path (empty if defaults were used), and any parse error.
func LoadAppConfigWithSource() (AppConfig, string, error) {
	// 1. Check current directory
	if _, err := os.Stat(".dockertrim.json"); err == nil {
		cfg, parseErr := LoadAppConfigFromPath(".dockertrim.json")
		return cfg, ".dockertrim.json", parseErr
	}

	// 2. Check user home directory
	if home, err := os.UserHomeDir(); err == nil {
		homePath := filepath.Join(home, ".dockertrim.json")
		if _, err := os.Stat(homePath); err == nil {
			cfg, parseErr := LoadAppConfigFromPath(homePath)
			return cfg, homePath, parseErr
		}
	}

	return DefaultAppConfig(), "", nil
}

// ToIdleConfig converts AppConfig into IdleConfig.
func (c AppConfig) ToIdleConfig() IdleConfig {
	hours := c.IdleHours
	if hours <= 0 {
		hours = 2.0
	}
	cpu := c.IdleCPU
	if cpu < 0 {
		cpu = 0.1
	}

	return IdleConfig{
		CPUThresholdPercent: cpu,
		MinDuration:         time.Duration(hours * float64(time.Hour)),
		IgnoredProjects:     c.IgnoredProjects,
		IgnoredContainers:   c.IgnoredContainers,
	}
}
