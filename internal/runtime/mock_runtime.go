package runtime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"dockpilot/internal/store"
)

type mockEntry struct {
	summary   ContainerSummary
	logs      []string
	unhealthy bool
}

// MockRuntime simulates Docker containers in memory for local dev/testing on Windows/macOS
// while still writing real compose/.env/Caddyfile artifacts to disk.
type MockRuntime struct {
	mu         sync.RWMutex
	containers map[string]*mockEntry
	images     map[string]ImageSummary // keyed by tag
	nextIP     int
	nextImgID  int
}

func NewMockRuntime() *MockRuntime {
	now := time.Now().UTC()
	return &MockRuntime{
		containers: make(map[string]*mockEntry),
		images: map[string]ImageSummary{
			"local-demo-api:v1.0.0": {
				ID:        "a1b2c3d4e501",
				RepoTags:  []string{"local-demo-api:v1.0.0"},
				SizeMB:    42.5,
				CreatedAt: now.Add(-2 * time.Hour),
			},
			"redis:7-alpine": {
				ID:        "a1b2c3d4e502",
				RepoTags:  []string{"redis:7-alpine"},
				SizeMB:    31.8,
				CreatedAt: now.Add(-24 * time.Hour),
			},
		},
		nextIP:    10,
		nextImgID: 3,
	}
}

func (m *MockRuntime) Mode() string { return "mock" }

func (m *MockRuntime) EnsureNetwork(_ context.Context, _ string) error { return nil }

func (m *MockRuntime) DeployImage(_ context.Context, app *store.App) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	policy := store.NormalizePullPolicy(app.PullPolicy)
	if policy == store.PullNever {
		if _, ok := m.images[app.Image]; !ok {
			return fmt.Errorf("local image %q not found on host (pull_policy=never); load a .tar archive or build it locally first", app.Image)
		}
	} else {
		// Record pulled image in mock local image cache
		if _, ok := m.images[app.Image]; !ok {
			m.nextImgID++
			m.images[app.Image] = ImageSummary{
				ID:        fmt.Sprintf("mockimg%05d", m.nextImgID),
				RepoTags:  []string{app.Image},
				SizeMB:    64.0,
				CreatedAt: time.Now().UTC(),
			}
		}
	}

	now := time.Now().UTC()
	lowerImg := strings.ToLower(app.Image)
	oom := strings.Contains(lowerImg, "oom")
	crash := strings.Contains(lowerImg, "crash")
	unhealthy := strings.Contains(lowerImg, "unhealthy") || strings.Contains(lowerImg, "bad")

	state := "running"
	exitCode := 0
	if oom {
		state = "exited"
		exitCode = 137
	} else if crash {
		state = "exited"
		exitCode = 1
	}

	m.nextIP++
	logs := []string{
		fmt.Sprintf("%s INFO starting %s image=%s port=%d", now.Format(time.RFC3339), app.Name, app.Image, app.InternalPort),
		fmt.Sprintf("%s INFO health endpoint registered at %s", now.Format(time.RFC3339), app.HealthPath),
	}
	if oom {
		logs = append(logs, fmt.Sprintf("%s FATAL runtime: out of memory (exit code 137)", now.Format(time.RFC3339)))
	} else if crash {
		logs = append(logs, fmt.Sprintf("%s ERROR panic: failed to connect database: dial tcp 10.0.0.5:5432: connection refused", now.Format(time.RFC3339)))
	} else if unhealthy {
		logs = append(logs, fmt.Sprintf("%s WARN readiness probe failing: upstream dependency not ready (HTTP 503)", now.Format(time.RFC3339)))
	} else {
		logs = append(logs, fmt.Sprintf("%s INFO listening on 0.0.0.0:%d ready to serve API requests", now.Format(time.RFC3339), app.InternalPort))
	}

	m.containers[app.Name] = &mockEntry{
		summary: ContainerSummary{
			ID:         fmt.Sprintf("mock%08d", m.nextIP),
			Name:       "dp-" + app.Name,
			AppName:    app.Name,
			Image:      app.Image,
			State:      state,
			StatusText: fmt.Sprintf("Up 1s (mock:%s)", state),
			ExitCode:   exitCode,
			OOMKilled:  oom,
			IPAddress:  fmt.Sprintf("172.28.0.%d", m.nextIP),
			StartedAt:  now,
		},
		logs:      logs,
		unhealthy: unhealthy || oom || crash,
	}
	return nil
}

func (m *MockRuntime) DeployCompose(_ context.Context, app *store.App, appDir string) error {
	var parsed struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(app.ComposeYAML), &parsed); err != nil {
		return fmt.Errorf("invalid compose yaml: %w", err)
	}
	if len(parsed.Services) == 0 {
		return fmt.Errorf("compose yaml must contain at least one service")
	}
	if app.ServiceName != "" {
		if _, ok := parsed.Services[app.ServiceName]; !ok {
			return fmt.Errorf("service_name %q not found in compose.yaml", app.ServiceName)
		}
	}
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(app.ComposeYAML), 0o644); err != nil {
		return err
	}
	if err := writeEnvFile(filepath.Join(appDir, ".env"), app.Env); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	m.nextIP++
	unhealthy := strings.Contains(strings.ToLower(app.ComposeYAML), "unhealthy")
	m.containers[app.Name] = &mockEntry{
		summary: ContainerSummary{
			ID:         fmt.Sprintf("mockc%07d", m.nextIP),
			Name:       fmt.Sprintf("dp-%s-%s-1", app.Name, app.ServiceName),
			AppName:    app.Name,
			Image:      fmt.Sprintf("compose:%d-services", len(parsed.Services)),
			State:      "running",
			StatusText: fmt.Sprintf("Up 1s (compose %d services)", len(parsed.Services)),
			IPAddress:  fmt.Sprintf("172.28.0.%d", m.nextIP),
			StartedAt:  now,
		},
		logs: []string{
			fmt.Sprintf("%s INFO compose stack %s started (%d services)", now.Format(time.RFC3339), app.Name, len(parsed.Services)),
			fmt.Sprintf("%s INFO primary service %s listening on :%d", now.Format(time.RFC3339), app.ServiceName, app.InternalPort),
		},
		unhealthy: unhealthy,
	}
	return nil
}

func (m *MockRuntime) RestartApp(_ context.Context, app *store.App, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.containers[app.Name]
	if !ok {
		return fmt.Errorf("container for %s not found", app.Name)
	}
	entry.summary.RestartCount++
	entry.summary.StartedAt = time.Now().UTC()
	entry.logs = append(entry.logs, fmt.Sprintf("%s INFO container restarted", time.Now().UTC().Format(time.RFC3339)))
	return nil
}

func (m *MockRuntime) StopAndRemoveApp(_ context.Context, app *store.App, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.containers, app.Name)
	return nil
}

func (m *MockRuntime) InspectApp(_ context.Context, app *store.App) (*AppRuntimeState, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entry, ok := m.containers[app.Name]
	if !ok {
		return &AppRuntimeState{Status: "missing"}, nil
	}
	st := "running"
	if entry.summary.State != "running" {
		st = "stopped"
	}
	return &AppRuntimeState{
		Status:       st,
		Containers:   []ContainerSummary{entry.summary},
		PrimaryIP:    entry.summary.IPAddress,
		OOMKilled:    entry.summary.OOMKilled,
		LastExitCode: entry.summary.ExitCode,
		RestartCount: entry.summary.RestartCount,
	}, nil
}

func (m *MockRuntime) GetLogs(_ context.Context, app *store.App, tail int) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entry, ok := m.containers[app.Name]
	if !ok {
		return "", fmt.Errorf("no container logs for %s", app.Name)
	}
	lines := entry.logs
	if tail > 0 && len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	return strings.Join(lines, "\n"), nil
}

func (m *MockRuntime) ProbeHealth(_ context.Context, app *store.App) HealthProbeResult {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entry, ok := m.containers[app.Name]
	if !ok {
		return HealthProbeResult{OK: false, Error: "container missing"}
	}
	target := fmt.Sprintf("http://%s:%d%s", entry.summary.IPAddress, app.InternalPort, app.HealthPath)
	if entry.summary.State != "running" {
		return HealthProbeResult{OK: false, TargetURL: target, Error: fmt.Sprintf("container exited (code=%d oom=%t)", entry.summary.ExitCode, entry.summary.OOMKilled)}
	}
	if entry.unhealthy {
		return HealthProbeResult{OK: false, StatusCode: 503, LatencyMs: 12, TargetURL: target, Error: "unexpected HTTP status 503"}
	}
	return HealthProbeResult{OK: true, StatusCode: 200, LatencyMs: 4, TargetURL: target}
}

func (m *MockRuntime) ExecInContainer(_ context.Context, containerName string, cmd []string) (string, error) {
	return fmt.Sprintf("[mock exec %s] ok: %s", containerName, strings.Join(cmd, " ")), nil
}

func (m *MockRuntime) ListManagedContainers(_ context.Context) ([]ContainerSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := make([]ContainerSummary, 0, len(m.containers))
	for _, e := range m.containers {
		list = append(list, e.summary)
	}
	return list, nil
}

func (m *MockRuntime) ImageExists(_ context.Context, image string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.images[image]
	return ok, nil
}

func (m *MockRuntime) ListLocalImages(_ context.Context) ([]ImageSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := make([]ImageSummary, 0, len(m.images))
	for _, img := range m.images {
		list = append(list, img)
	}
	return list, nil
}

func (m *MockRuntime) LoadImageTar(_ context.Context, tarData []byte) ([]string, error) {
	tags, err := extractDockerSaveTags(tarData)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	sizeMB := float64(len(tarData)) / (1024 * 1024)
	if sizeMB < 0.1 {
		sizeMB = 18.4
	}
	for _, tag := range tags {
		m.nextImgID++
		m.images[tag] = ImageSummary{
			ID:        fmt.Sprintf("loaded%06d", m.nextImgID),
			RepoTags:  []string{tag},
			SizeMB:    sizeMB,
			CreatedAt: now,
		}
	}
	return tags, nil
}

func (m *MockRuntime) RemoveImage(_ context.Context, imageRef string, _ bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.images {
		if k == imageRef || v.ID == imageRef {
			delete(m.images, k)
		}
	}
	return nil
}

func (m *MockRuntime) PruneImages(_ context.Context) (PruneResult, error) {
	return PruneResult{ImagesDeleted: 0, SpaceReclaimed: 0}, nil
}

// extractDockerSaveTags inspects a .tar or .tar.gz Docker save archive for manifest.json RepoTags.
func extractDockerSaveTags(data []byte) ([]string, error) {
	var r io.Reader = bytes.NewReader(data)
	// Detect gzip magic bytes 1f 8b
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return nil, fmt.Errorf("invalid gzip image archive: %w", err)
		}
		defer gz.Close()
		r = gz
	}
	tr := tar.NewReader(r)
	var tags []string
	validTar := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid tar image archive: %w", err)
		}
		validTar = true
		if filepath.Base(hdr.Name) == "manifest.json" {
			b, err := io.ReadAll(io.LimitReader(tr, 1<<20))
			if err == nil {
				var manifests []struct {
					RepoTags []string `json:"RepoTags"`
				}
				if json.Unmarshal(b, &manifests) == nil {
					for _, mf := range manifests {
						tags = append(tags, mf.RepoTags...)
					}
				}
			}
		}
	}
	if !validTar {
		return nil, fmt.Errorf("archive is not a valid docker save tar")
	}
	if len(tags) == 0 {
		tags = []string{"imported-local:latest"}
	}
	return tags, nil
}

// InjectLog appends a simulated log line (helpful in tests or demo scenarios).
func (m *MockRuntime) InjectLog(appName, line string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.containers[appName]; ok {
		e.logs = append(e.logs, line)
	}
}

// SetUnhealthy toggles simulated health failure (helpful for testing alerting).
func (m *MockRuntime) SetUnhealthy(appName string, unhealthy bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.containers[appName]; ok {
		e.unhealthy = unhealthy
	}
}
