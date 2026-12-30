package docker

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"dockertrim/internal/logger"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/pkg/stdcopy"
)

const maxLogReadBytes = 2 * 1024 * 1024 // 2 MiB cap for container logs

var sensitiveEnvKeywords = []string{
	"SECRET",
	"PASSWORD",
	"PASSWD",
	"TOKEN",
	"KEY",
	"AUTH",
	"CREDENTIAL",
	"PRIVATE",
	"DSN",
	"COOKIE",
	"BEARER",
	"JWT",
	"CERT",
}

// StartContainer starts a stopped container.
func (s *DockerService) StartContainer(ctx context.Context, id string) error {
	if s == nil || s.cli == nil {
		return fmt.Errorf("docker client is nil")
	}
	logger.Info("Starting container: %s", id)
	err := s.cli.ContainerStart(ctx, id, container.StartOptions{})
	if err != nil {
		logger.Error("Failed to start container %s: %v", id, err)
		return err
	}
	s.InvalidateContainer(id)
	logger.Info("Successfully started container: %s", id)
	return nil
}

// StopContainer stops a container gracefully.
func (s *DockerService) StopContainer(ctx context.Context, id string) error {
	if s == nil || s.cli == nil {
		return fmt.Errorf("docker client is nil")
	}
	logger.Info("Stopping container: %s", id)
	err := s.cli.ContainerStop(ctx, id, container.StopOptions{})
	if err != nil {
		logger.Error("Failed to stop container %s: %v", id, err)
		return err
	}
	s.InvalidateContainer(id)
	logger.Info("Successfully stopped container: %s", id)
	return nil
}

// PauseContainer toggles pause/unpause for a container (freeing CPU while preserving memory).
func (s *DockerService) PauseContainer(ctx context.Context, id string) error {
	if s == nil || s.cli == nil {
		return fmt.Errorf("docker client is nil")
	}
	logger.Info("Toggling pause for container: %s", id)
	inspect, err := s.cli.ContainerInspect(ctx, id)
	if err != nil {
		logger.Error("Failed to inspect container %s before pause toggle: %v", id, err)
		return err
	}
	if inspect.State != nil && inspect.State.Paused {
		logger.Info("Container %s is currently paused, unpausing...", id)
		err = s.cli.ContainerUnpause(ctx, id)
	} else if inspect.State != nil && !inspect.State.Running {
		status := inspect.State.Status
		if status == "" {
			status = "not running"
		}
		err = fmt.Errorf("нельзя поставить на паузу остановленный контейнер (статус: %s)", status)
	} else {
		err = s.cli.ContainerPause(ctx, id)
	}
	if err != nil {
		logger.Error("Failed to toggle pause for container %s: %v", id, err)
		return err
	}
	s.InvalidateContainer(id)
	return nil
}

// UnpauseContainer resumes a paused container.
func (s *DockerService) UnpauseContainer(ctx context.Context, id string) error {
	logger.Info("Unpausing container: %s", id)
	err := s.cli.ContainerUnpause(ctx, id)
	if err != nil {
		logger.Error("Failed to unpause container %s: %v", id, err)
		return err
	}
	s.InvalidateContainer(id)
	return nil
}

// RestartContainer restarts a container.
func (s *DockerService) RestartContainer(ctx context.Context, id string) error {
	logger.Info("Restarting container: %s", id)
	err := s.cli.ContainerRestart(ctx, id, container.StopOptions{})
	if err != nil {
		logger.Error("Failed to restart container %s: %v", id, err)
		return err
	}
	s.InvalidateContainer(id)
	return nil
}

// RemoveContainer removes a container forcefully if needed.
func (s *DockerService) RemoveContainer(ctx context.Context, id string) error {
	logger.Info("Removing container: %s", id)
	err := s.cli.ContainerRemove(ctx, id, container.RemoveOptions{Force: true})
	if err != nil {
		logger.Error("Failed to remove container %s: %v", id, err)
		return err
	}
	s.InvalidateContainer(id)
	return nil
}

// FetchContainerLogs fetches the last N lines of stdout and stderr from a container.
func (s *DockerService) FetchContainerLogs(ctx context.Context, id string, tail int) (string, error) {
	if tail <= 0 {
		tail = 100
	}

	opts := container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       strconv.Itoa(tail),
		Timestamps: false,
	}

	reader, err := s.cli.ContainerLogs(ctx, id, opts)
	if err != nil {
		logger.Error("Failed to fetch logs for container %s: %v", id, err)
		return "", err
	}
	defer reader.Close()

	// Buffer raw stream with a safety cap so TTY containers don't lose bytes on stdcopy fallback
	raw, err := io.ReadAll(io.LimitReader(reader, maxLogReadBytes))
	if err != nil {
		logger.Error("Failed to read log stream for container %s: %v", id, err)
		return "", err
	}

	return decodeLogStream(raw), nil
}

func decodeLogStream(raw []byte) string {
	if len(raw) == 0 {
		return "(Нет логов или контейнер не производил вывод в консоль)"
	}

	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, bytes.NewReader(raw)); err == nil {
		output := stdout.String()
		if stderr.Len() > 0 {
			if output != "" {
				output += "\n--- STDERR ---\n"
			}
			output += stderr.String()
		}
		if strings.TrimSpace(output) != "" {
			return output
		}
		return "(Нет логов или контейнер не производил вывод в консоль)"
	}

	// Fallback for TTY containers (non-multiplexed raw stream)
	out := string(raw)
	if strings.TrimSpace(out) == "" {
		return "(Нет логов или контейнер не производил вывод в консоль)"
	}
	return out
}

// ContainerDetails holds detailed inspection information.
type ContainerDetails struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Image        string   `json:"image"`
	IPAddress    string   `json:"ip_address"`
	Ports        []string `json:"ports"`
	Mounts       []string `json:"mounts"`
	Env          []string `json:"env"`
	Command      string   `json:"command"`
	RestartCount int      `json:"restart_count"`
}

// InspectContainerDetails fetches runtime details of a container.
func (s *DockerService) InspectContainerDetails(ctx context.Context, id string) (ContainerDetails, error) {
	inspect, err := s.cli.ContainerInspect(ctx, id)
	if err != nil {
		logger.Error("Failed to inspect container %s: %v", id, err)
		return ContainerDetails{}, err
	}

	name := strings.TrimPrefix(inspect.Name, "/")
	ip := ""
	if inspect.NetworkSettings != nil {
		ip = inspect.NetworkSettings.IPAddress
		if ip == "" && len(inspect.NetworkSettings.Networks) > 0 {
			netNames := make([]string, 0, len(inspect.NetworkSettings.Networks))
			for k := range inspect.NetworkSettings.Networks {
				netNames = append(netNames, k)
			}
			sort.Strings(netNames)
			for _, k := range netNames {
				if n := inspect.NetworkSettings.Networks[k]; n != nil && n.IPAddress != "" {
					ip = n.IPAddress
					break
				}
			}
		}
	}

	var ports []string
	if inspect.NetworkSettings != nil && inspect.NetworkSettings.Ports != nil {
		for p, bindings := range inspect.NetworkSettings.Ports {
			for _, b := range bindings {
				hostIP := b.HostIP
				if hostIP == "" {
					hostIP = "0.0.0.0"
				}
				ports = append(ports, fmt.Sprintf("%s:%s -> %s", hostIP, b.HostPort, p))
			}
		}
		sort.Strings(ports)
	}

	var mounts []string
	for _, m := range inspect.Mounts {
		mounts = append(mounts, fmt.Sprintf("%s (%s -> %s)", m.Type, m.Source, m.Destination))
	}
	sort.Strings(mounts)

	image := inspect.Image
	cmd := ""
	var envFiltered []string
	if inspect.Config != nil {
		if inspect.Config.Image != "" {
			image = inspect.Config.Image
		}
		if len(inspect.Config.Cmd) > 0 {
			cmd = strings.Join(inspect.Config.Cmd, " ")
		}
		envFiltered = redactEnvVars(inspect.Config.Env)
	}

	return ContainerDetails{
		ID:           inspect.ID,
		Name:         name,
		Image:        image,
		IPAddress:    ip,
		Ports:        ports,
		Mounts:       mounts,
		Env:          envFiltered,
		Command:      cmd,
		RestartCount: inspect.RestartCount,
	}, nil
}

func redactEnvVars(env []string) []string {
	if len(env) == 0 {
		return nil
	}
	result := make([]string, 0, len(env))
	for _, e := range env {
		parts := strings.SplitN(e, "=", 2)
		if len(parts) == 2 && isSensitiveEnvKey(parts[0]) {
			result = append(result, parts[0]+"=********")
			continue
		}
		result = append(result, e)
	}
	sort.Strings(result)
	return result
}

func isSensitiveEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, kw := range sensitiveEnvKeywords {
		if strings.Contains(upper, kw) {
			return true
		}
	}
	return false
}

// SafePruneCategories lists the Level-1 safe categories pruned by --prune-safe.
var SafePruneCategories = []string{
	"build_cache",
	"dangling_images",
	"stopped_containers",
}

// PruneReport reports bytes reclaimed from a prune operation.
type PruneReport struct {
	Category       string `json:"category"`
	SpaceReclaimed uint64 `json:"space_reclaimed_bytes"`
	ItemsDeleted   int    `json:"items_deleted"`
	Error          error  `json:"-"`
	ErrorText      string `json:"error,omitempty"`
}

// PruneSafe executes prune only for Level-1 SAFE categories (Build Cache, Dangling Images, Stopped Containers).
func (s *DockerService) PruneSafe(ctx context.Context) ([]PruneReport, uint64) {
	reports := make([]PruneReport, 0, len(SafePruneCategories))
	var total uint64
	for _, cat := range SafePruneCategories {
		rep, err := s.PruneCategory(ctx, cat)
		if err != nil {
			rep.Error = err
			rep.ErrorText = err.Error()
		} else {
			total += rep.SpaceReclaimed
		}
		reports = append(reports, rep)
	}
	return reports, total
}

// PruneCategory executes selective prune with multi-level fallback and robust error logging.
func (s *DockerService) PruneCategory(ctx context.Context, categoryID string) (PruneReport, error) {
	logger.Info("Executing PruneCategory for: %s", categoryID)

	switch categoryID {
	case "build_cache":
		// Strategy 1: BuildCachePrune with All: true (removes all unused build cache)
		report, err := s.cli.BuildCachePrune(ctx, types.BuildCachePruneOptions{All: true})
		if err == nil {
			logger.Info("BuildCachePrune(All=true) succeeded: reclaimed %d bytes, deleted %d caches", report.SpaceReclaimed, len(report.CachesDeleted))
			return PruneReport{
				Category:       "Build Cache",
				SpaceReclaimed: report.SpaceReclaimed,
				ItemsDeleted:   len(report.CachesDeleted),
			}, nil
		}

		logger.Warn("BuildCachePrune(All=true) returned error: %v. Retrying with default options...", err)

		// Strategy 2: Default BuildCachePrune
		reportDefault, errDefault := s.cli.BuildCachePrune(ctx, types.BuildCachePruneOptions{})
		if errDefault == nil {
			logger.Info("BuildCachePrune(default) succeeded: reclaimed %d bytes, deleted %d caches", reportDefault.SpaceReclaimed, len(reportDefault.CachesDeleted))
			return PruneReport{
				Category:       "Build Cache",
				SpaceReclaimed: reportDefault.SpaceReclaimed,
				ItemsDeleted:   len(reportDefault.CachesDeleted),
			}, nil
		}

		logger.Error("Both BuildCachePrune strategies failed: %v", errDefault)
		return PruneReport{Category: "Build Cache", Error: errDefault}, fmt.Errorf("ошибка очистки Build Cache: %w", errDefault)

	case "dangling_images":
		// Strategy 1: dangling=true
		f := filters.NewArgs()
		f.Add("dangling", "true")
		report, err := s.cli.ImagesPrune(ctx, f)
		if err == nil {
			logger.Info("ImagesPrune(dangling=true) succeeded: reclaimed %d bytes, %d images deleted", report.SpaceReclaimed, len(report.ImagesDeleted))
			return PruneReport{
				Category:       "Dangling Images",
				SpaceReclaimed: report.SpaceReclaimed,
				ItemsDeleted:   len(report.ImagesDeleted),
			}, nil
		}

		logger.Warn("ImagesPrune(dangling=true) failed: %v. Retrying with dangling=1...", err)

		// Strategy 2: dangling=1
		f2 := filters.NewArgs()
		f2.Add("dangling", "1")
		report2, err2 := s.cli.ImagesPrune(ctx, f2)
		if err2 == nil {
			logger.Info("ImagesPrune(dangling=1) succeeded: reclaimed %d bytes, %d images deleted", report2.SpaceReclaimed, len(report2.ImagesDeleted))
			return PruneReport{
				Category:       "Dangling Images",
				SpaceReclaimed: report2.SpaceReclaimed,
				ItemsDeleted:   len(report2.ImagesDeleted),
			}, nil
		}

		logger.Error("ImagesPrune for dangling images failed: %v", err2)
		return PruneReport{Category: "Dangling Images", Error: err2}, fmt.Errorf("ошибка очистки безымянных образов: %w", err2)

	case "unused_images":
		// Strategy 1: dangling=false (all unused images)
		f := filters.NewArgs()
		f.Add("dangling", "false")
		report, err := s.cli.ImagesPrune(ctx, f)
		if err == nil {
			logger.Info("ImagesPrune(dangling=false) succeeded: reclaimed %d bytes, %d images deleted", report.SpaceReclaimed, len(report.ImagesDeleted))
			return PruneReport{
				Category:       "Unused Images",
				SpaceReclaimed: report.SpaceReclaimed,
				ItemsDeleted:   len(report.ImagesDeleted),
			}, nil
		}

		logger.Warn("ImagesPrune(dangling=false) failed: %v. Retrying with dangling=0...", err)

		// Strategy 2: dangling=0
		f2 := filters.NewArgs()
		f2.Add("dangling", "0")
		report2, err2 := s.cli.ImagesPrune(ctx, f2)
		if err2 == nil {
			logger.Info("ImagesPrune(dangling=0) succeeded: reclaimed %d bytes, %d images deleted", report2.SpaceReclaimed, len(report2.ImagesDeleted))
			return PruneReport{
				Category:       "Unused Images",
				SpaceReclaimed: report2.SpaceReclaimed,
				ItemsDeleted:   len(report2.ImagesDeleted),
			}, nil
		}

		logger.Error("ImagesPrune for unused images failed: %v", err2)
		return PruneReport{Category: "Unused Images", Error: err2}, fmt.Errorf("ошибка очистки неиспользуемых образов: %w", err2)

	case "stopped_containers":
		report, err := s.cli.ContainersPrune(ctx, filters.NewArgs())
		if err != nil {
			logger.Error("ContainersPrune failed: %v", err)
			return PruneReport{Category: "Stopped Containers", Error: err}, fmt.Errorf("ошибка удаления остановленных контейнеров: %w", err)
		}
		logger.Info("ContainersPrune succeeded: reclaimed %d bytes, %d containers deleted", report.SpaceReclaimed, len(report.ContainersDeleted))
		return PruneReport{
			Category:       "Stopped Containers",
			SpaceReclaimed: report.SpaceReclaimed,
			ItemsDeleted:   len(report.ContainersDeleted),
		}, nil

	case "unused_volumes":
		// Strategy 1: all=true (required on Docker Engine v23+ / API >= 1.42 to prune named unused volumes)
		fAll := filters.NewArgs()
		fAll.Add("all", "true")
		report, err := s.cli.VolumesPrune(ctx, fAll)
		if err == nil {
			logger.Info("VolumesPrune(all=true) succeeded: reclaimed %d bytes, %d volumes deleted", report.SpaceReclaimed, len(report.VolumesDeleted))
			return PruneReport{
				Category:       "Unused Volumes",
				SpaceReclaimed: report.SpaceReclaimed,
				ItemsDeleted:   len(report.VolumesDeleted),
			}, nil
		}

		logger.Warn("VolumesPrune(all=true) failed: %v. Retrying without 'all' filter...", err)

		// Strategy 2: fallback for older Docker daemons (< API 1.42)
		report2, err2 := s.cli.VolumesPrune(ctx, filters.NewArgs())
		if err2 != nil {
			logger.Error("VolumesPrune failed: %v", err2)
			return PruneReport{Category: "Unused Volumes", Error: err2}, fmt.Errorf("ошибка очистки томов: %w", err2)
		}
		logger.Info("VolumesPrune(default) succeeded: reclaimed %d bytes, %d volumes deleted", report2.SpaceReclaimed, len(report2.VolumesDeleted))
		return PruneReport{
			Category:       "Unused Volumes",
			SpaceReclaimed: report2.SpaceReclaimed,
			ItemsDeleted:   len(report2.VolumesDeleted),
		}, nil

	default:
		err := fmt.Errorf("неизвестная категория очистки: %s", categoryID)
		logger.Error("%v", err)
		return PruneReport{}, err
	}
}
