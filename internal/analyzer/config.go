package analyzer

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	if _, err := os.Stat(".dockertrim.json"); err == nil {
		cfg, parseErr := LoadAppConfigFromPath(".dockertrim.json")
		return cfg, ".dockertrim.json", parseErr
	}

	if home, err := os.UserHomeDir(); err == nil {
		homePath := filepath.Join(home, ".dockertrim.json")
		if _, err := os.Stat(homePath); err == nil {
			cfg, parseErr := LoadAppConfigFromPath(homePath)
			return cfg, homePath, parseErr
		}
	}

	return DefaultAppConfig(), "", nil
}

// DefaultSaveConfigPath returns the preferred path to persist .dockertrim.json
// (existing source path if set, otherwise ~/.dockertrim.json).
func DefaultSaveConfigPath(existingPath string) string {
	if existingPath != "" {
		return existingPath
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".dockertrim.json")
	}
	return ".dockertrim.json"
}

// SaveAppConfig writes cfg as formatted JSON to path atomically via a temp file.
func SaveAppConfig(cfg AppConfig, path string) error {
	if path == "" {
		path = DefaultSaveConfigPath("")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// AddIgnoredContainer appends containerName to IgnoredContainers if not already present
// and saves the updated configuration to targetPath.
func AddIgnoredContainer(targetPath, containerName string) (AppConfig, string, error) {
	path := DefaultSaveConfigPath(targetPath)
	cfg, err := LoadAppConfigFromPath(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return cfg, path, err
		}
		cfg = DefaultAppConfig()
	}

	for _, existing := range cfg.IgnoredContainers {
		if strings.EqualFold(existing, containerName) {
			return cfg, path, nil
		}
	}
	cfg.IgnoredContainers = append(cfg.IgnoredContainers, containerName)
	if err := SaveAppConfig(cfg, path); err != nil {
		return cfg, path, err
	}
	return cfg, path, nil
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
