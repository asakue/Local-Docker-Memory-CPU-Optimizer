package docker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"dockertrim/internal/logger"

	"github.com/docker/docker/client"
)

type containerMeta struct {
	startedAt      time.Time
	hasCustomLimit bool
	memoryLimit    uint64
}

type cpuSample struct {
	totalUsage     uint64
	systemCPUUsage uint64
	onlineCPUs     uint32
	sampledAt      time.Time
}

// DockerService wraps the Docker client with high-level operations and caching.
type DockerService struct {
	cli            *client.Client
	mu             sync.RWMutex
	metaCache      map[string]containerMeta
	cpuCache       map[string]cpuSample
	daemonMemTotal uint64
}

func newDockerService(cli *client.Client) *DockerService {
	svc := &DockerService{
		cli:       cli,
		metaCache: make(map[string]containerMeta),
		cpuCache:  make(map[string]cpuSample),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if info, err := cli.Info(ctx); err == nil && info.MemTotal > 0 {
		svc.daemonMemTotal = uint64(info.MemTotal)
		logger.Info("Docker daemon MemTotal: %d bytes", info.MemTotal)
	}

	return svc
}

// ShortID safely returns up to the first 12 characters of a Docker ID.
func ShortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// NewDockerService creates and initializes a connected Docker client,
// automatically detecting Windows Docker Desktop pipes and Unix/rootless sockets.
func NewDockerService() (*DockerService, error) {
	// If DOCKER_HOST is explicitly provided, try it first
	if envHost := os.Getenv("DOCKER_HOST"); envHost != "" {
		logger.Info("Attempting connection via DOCKER_HOST: %s", envHost)
		cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
		if err != nil {
			logger.Warn("Failed to create client from DOCKER_HOST %s: %v", envHost, err)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, pingErr := cli.Ping(ctx)
			cancel()
			if pingErr == nil {
				logger.Info("Connected successfully via DOCKER_HOST")
				return newDockerService(cli), nil
			}
			logger.Warn("DOCKER_HOST %s ping failed: %v", envHost, pingErr)
			_ = cli.Close()
		}
	}

	// Build candidate endpoints depending on OS
	candidates := defaultHostCandidates()

	var lastErr error
	for _, host := range candidates {
		logger.Info("Checking Docker endpoint candidate: %s", host)
		cli, err := client.NewClientWithOpts(
			client.WithHost(host),
			client.WithAPIVersionNegotiation(),
		)
		if err != nil {
			lastErr = err
			continue
		}

		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_, pingErr := cli.Ping(ctx)
		cancel()

		if pingErr == nil {
			logger.Info("Successfully connected and pinged Docker at %s", host)
			return newDockerService(cli), nil
		}
		logger.Warn("Candidate %s ping failed: %v", host, pingErr)
		lastErr = pingErr
		_ = cli.Close()
	}

	// Final fallback to standard FromEnv client
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("failed to create Docker client: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	_, pingErr := cli.Ping(ctx)
	cancel()
	if pingErr != nil {
		_ = cli.Close()
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, pingErr
	}

	return newDockerService(cli), nil
}

func defaultHostCandidates() []string {
	if runtime.GOOS == "windows" {
		return []string{
			"npipe:////./pipe/dockerDesktopLinuxEngine",
			"npipe:////./pipe/docker_engine",
			"npipe:////./pipe/dockerDesktopEngine",
			"tcp://localhost:2375",
		}
	}

	candidates := []string{"unix:///var/run/docker.sock"}

	if xdg := os.Getenv("XDG_RUNTIME_DIR"); xdg != "" {
		candidates = append(candidates, "unix://"+filepath.Join(xdg, "docker.sock"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			"unix://"+filepath.Join(home, ".docker", "desktop", "docker.sock"),
			"unix://"+filepath.Join(home, ".docker", "run", "docker.sock"),
		)
	}

	return candidates
}

// DaemonMemTotal returns the memory limit reported by the Docker daemon (e.g. WSL2 VM RAM),
// or 0 if unavailable.
func (s *DockerService) DaemonMemTotal() uint64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.daemonMemTotal
}

// InvalidateContainer evicts cached metadata and CPU samples for a container.
func (s *DockerService) InvalidateContainer(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.metaCache, id)
	delete(s.cpuCache, id)
	s.mu.Unlock()
}

// Ping checks if Docker daemon is responsive.
func (s *DockerService) Ping(ctx context.Context) error {
	if s == nil || s.cli == nil {
		return fmt.Errorf("docker client is nil")
	}
	_, err := s.cli.Ping(ctx)
	return err
}

// Close closes the underlying client.
func (s *DockerService) Close() error {
	if s != nil && s.cli != nil {
		return s.cli.Close()
	}
	return nil
}
