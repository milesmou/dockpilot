package runtime

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"dockpilot/internal/store"
)

type DockerRuntime struct {
	client         *DockerClient
	network        string
	mirrorProvider MirrorConfigProvider
}

func NewDockerRuntime(dockerHost, network string) *DockerRuntime {
	return &DockerRuntime{
		client:         NewDockerClient(dockerHost),
		network:        network,
		mirrorProvider: DefaultChinaMirrors,
	}
}

func (r *DockerRuntime) SetMirrorProvider(p MirrorConfigProvider) {
	if p != nil {
		r.mirrorProvider = p
	}
}

func (r *DockerRuntime) pullWithMirrors(ctx context.Context, image string) error {
	mCfg := DefaultChinaMirrors()
	if r.mirrorProvider != nil {
		mCfg = r.mirrorProvider()
	}
	candidates := BuildPullCandidates(image, mCfg)
	var errs []string
	for _, cand := range candidates {
		if err := r.client.PullImage(ctx, cand); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", cand, err))
			continue
		}
		if cand != image {
			if err := r.client.TagImage(ctx, cand, image); err != nil {
				errs = append(errs, fmt.Sprintf("retag %s -> %s: %v", cand, image, err))
				continue
			}
			// Remove temporary mirror tag alias while keeping the image layers under original tag
			_ = r.client.RemoveImage(ctx, cand, false)
		}
		return nil
	}
	return fmt.Errorf("pull image %q failed across all sources (%s)", image, strings.Join(errs, "; "))
}

func (r *DockerRuntime) Mode() string { return "docker" }

func (r *DockerRuntime) Ping(ctx context.Context) error {
	return r.client.Ping(ctx)
}

func (r *DockerRuntime) EnsureNetwork(ctx context.Context, name string) error {
	return r.client.EnsureNetwork(ctx, name)
}

func containerNameForImageApp(appName string) string {
	return "dp-" + appName
}

func composeProjectName(appName string) string {
	return "dp-" + appName
}

func (r *DockerRuntime) DeployImage(ctx context.Context, app *store.App) error {
	if err := r.EnsureNetwork(ctx, r.network); err != nil {
		return err
	}
	policy := store.NormalizePullPolicy(app.PullPolicy)
	switch policy {
	case store.PullAlways:
		if err := r.pullWithMirrors(ctx, app.Image); err != nil {
			return err
		}
	case store.PullNever:
		exists, err := r.client.ImageExists(ctx, app.Image)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("local image %q not found on host (pull_policy=never); load a .tar archive or build it locally first", app.Image)
		}
	default: // PullIfNotPresent
		exists, err := r.client.ImageExists(ctx, app.Image)
		if err != nil {
			return err
		}
		if !exists {
			if err := r.pullWithMirrors(ctx, app.Image); err != nil {
				return err
			}
		}
	}
	cName := containerNameForImageApp(app.Name)
	_ = r.client.RemoveContainer(ctx, cName, true)

	envList := make([]string, 0, len(app.Env))
	for k, v := range app.Env {
		envList = append(envList, k+"="+v)
	}
	sort.Strings(envList)

	aliases := []string{app.Name}
	if app.ServiceName != "" && app.ServiceName != app.Name {
		aliases = append(aliases, app.ServiceName)
	}

	_, err := r.client.CreateAndStartContainer(ctx, CreateContainerOpts{
		Name:    cName,
		Image:   app.Image,
		Env:     envList,
		Network: r.network,
		Aliases: aliases,
		Labels: map[string]string{
			"dockpilot.managed": "true",
			"dockpilot.app":     app.Name,
			"dockpilot.mode":    string(store.ModeImage),
		},
	})
	return err
}

func (r *DockerRuntime) DeployCompose(ctx context.Context, app *store.App, appDir string) error {
	if err := r.EnsureNetwork(ctx, r.network); err != nil {
		return err
	}
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return err
	}
	if err := writeEnvFile(filepath.Join(appDir, ".env"), app.Env); err != nil {
		return err
	}
	// Parse and inject dockpilot metadata & shared network override cleanly.
	composePath := filepath.Join(appDir, "compose.yaml")
	if err := os.WriteFile(composePath, []byte(app.ComposeYAML), 0o644); err != nil {
		return err
	}
	overrideYAML, err := buildComposeOverride(app, r.network)
	if err != nil {
		return err
	}
	overridePath := filepath.Join(appDir, "compose.dockpilot.yaml")
	if err := os.WriteFile(overridePath, []byte(overrideYAML), 0o644); err != nil {
		return err
	}

	// Validate merged compose config first
	if out, err := runCompose(ctx, appDir, composeProjectName(app.Name), composePath, overridePath, "config", "-q"); err != nil {
		return fmt.Errorf("compose config invalid: %w (%s)", err, out)
	}
	// Pre-pull compose service images via China mirrors when pull_policy allows remote pulls
	policy := store.NormalizePullPolicy(app.PullPolicy)
	if policy != store.PullNever {
		for _, img := range extractComposeImages(app.ComposeYAML) {
			if policy == store.PullIfNotPresent {
				if exists, err := r.client.ImageExists(ctx, img); err == nil && exists {
					continue
				}
			}
			// Best-effort accelerated pull; compose up remains fallback if compose uses env interpolation
			_ = r.pullWithMirrors(ctx, img)
		}
	}

	// Pull & start according to pull_policy
	composePull := "missing"
	switch policy {
	case store.PullNever:
		composePull = "never"
	case store.PullAlways:
		composePull = "missing" // Already pre-pulled via China mirrors above
	}
	if out, err := runCompose(ctx, appDir, composeProjectName(app.Name), composePath, overridePath, "up", "-d", "--remove-orphans", "--pull", composePull); err != nil {
		return fmt.Errorf("compose up failed: %w (%s)", err, out)
	}
	return nil
}

func extractComposeImages(composeYAML string) []string {
	var parsed struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(composeYAML), &parsed); err != nil {
		return nil
	}
	var imgs []string
	seen := make(map[string]bool)
	for _, svc := range parsed.Services {
		img := strings.TrimSpace(svc.Image)
		if img == "" || strings.Contains(img, "${") || seen[img] {
			continue
		}
		seen[img] = true
		imgs = append(imgs, img)
	}
	return imgs
}

func (r *DockerRuntime) RestartApp(ctx context.Context, app *store.App, appDir string) error {
	if app.Mode == store.ModeCompose {
		composePath := filepath.Join(appDir, "compose.yaml")
		overridePath := filepath.Join(appDir, "compose.dockpilot.yaml")
		out, err := runCompose(ctx, appDir, composeProjectName(app.Name), composePath, overridePath, "restart")
		if err != nil {
			return fmt.Errorf("compose restart failed: %w (%s)", err, out)
		}
		return nil
	}
	return r.client.RestartContainer(ctx, containerNameForImageApp(app.Name))
}

func (r *DockerRuntime) StopAndRemoveApp(ctx context.Context, app *store.App, appDir string) error {
	if app.Mode == store.ModeCompose {
		composePath := filepath.Join(appDir, "compose.yaml")
		overridePath := filepath.Join(appDir, "compose.dockpilot.yaml")
		if _, err := os.Stat(composePath); err == nil {
			_, err := runCompose(ctx, appDir, composeProjectName(app.Name), composePath, overridePath, "down", "--remove-orphans")
			return err
		}
		return nil
	}
	return r.client.RemoveContainer(ctx, containerNameForImageApp(app.Name), true)
}

func (r *DockerRuntime) InspectApp(ctx context.Context, app *store.App) (*AppRuntimeState, error) {
	containers, err := r.client.ListContainersByLabel(ctx, "dockpilot.app="+app.Name, r.network)
	if err != nil {
		return nil, err
	}
	state := &AppRuntimeState{
		Status:     "missing",
		Containers: containers,
	}
	if len(containers) == 0 {
		return state, nil
	}

	runningCount := 0
	for _, c := range containers {
		if c.State == "running" {
			runningCount++
		}
		if c.OOMKilled {
			state.OOMKilled = true
		}
		if c.ExitCode != 0 {
			state.LastExitCode = c.ExitCode
		}
		state.RestartCount += c.RestartCount
		if state.PrimaryIP == "" && c.IPAddress != "" {
			state.PrimaryIP = c.IPAddress
		}
		// Prefer IP of the target service container for compose stacks
		if app.ServiceName != "" && strings.Contains(c.Name, app.ServiceName) && c.IPAddress != "" {
			state.PrimaryIP = c.IPAddress
		}
	}
	switch {
	case runningCount == len(containers):
		state.Status = "running"
	case runningCount == 0:
		state.Status = "stopped"
	default:
		state.Status = "degraded"
	}
	return state, nil
}

func (r *DockerRuntime) GetLogs(ctx context.Context, app *store.App, tail int) (string, error) {
	if app.Mode == store.ModeImage {
		return r.client.ContainerLogs(ctx, containerNameForImageApp(app.Name), tail)
	}
	containers, err := r.client.ListContainersByLabel(ctx, "dockpilot.app="+app.Name, r.network)
	if err != nil {
		return "", err
	}
	if len(containers) == 0 {
		return "", fmt.Errorf("no containers found for app %s", app.Name)
	}
	var b strings.Builder
	for _, c := range containers {
		logs, err := r.client.ContainerLogs(ctx, c.ID, tail)
		if err != nil {
			b.WriteString(fmt.Sprintf("=== %s (log error: %v) ===\n", c.Name, err))
			continue
		}
		b.WriteString(fmt.Sprintf("=== %s ===\n%s\n", c.Name, strings.TrimSpace(logs)))
	}
	return b.String(), nil
}

func (r *DockerRuntime) ProbeHealth(ctx context.Context, app *store.App) HealthProbeResult {
	healthPath := app.HealthPath
	if healthPath == "" {
		healthPath = "/health"
	}
	if !strings.HasPrefix(healthPath, "/") {
		healthPath = "/" + healthPath
	}

	insp, err := r.InspectApp(ctx, app)
	if err != nil {
		return HealthProbeResult{OK: false, Error: err.Error()}
	}
	if insp.PrimaryIP == "" {
		return HealthProbeResult{OK: false, Error: "container has no IP on " + r.network}
	}

	target := fmt.Sprintf("http://%s:%d%s", insp.PrimaryIP, app.InternalPort, healthPath)
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return HealthProbeResult{OK: false, TargetURL: target, Error: err.Error()}
	}
	hc := &http.Client{Timeout: 3 * time.Second}
	resp, err := hc.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return HealthProbeResult{OK: false, LatencyMs: latency, TargetURL: target, Error: err.Error()}
	}
	_ = resp.Body.Close()
	ok := resp.StatusCode >= 200 && resp.StatusCode < 400
	res := HealthProbeResult{
		OK:         ok,
		StatusCode: resp.StatusCode,
		LatencyMs:  latency,
		TargetURL:  target,
	}
	if !ok {
		res.Error = fmt.Sprintf("unexpected HTTP status %d", resp.StatusCode)
	}
	return res
}

func (r *DockerRuntime) ExecInContainer(ctx context.Context, containerName string, cmd []string) (string, error) {
	return r.client.Exec(ctx, containerName, cmd)
}

func (r *DockerRuntime) ListManagedContainers(ctx context.Context) ([]ContainerSummary, error) {
	return r.client.ListContainersByLabel(ctx, "dockpilot.managed=true", r.network)
}

func (r *DockerRuntime) ImageExists(ctx context.Context, image string) (bool, error) {
	return r.client.ImageExists(ctx, image)
}

func (r *DockerRuntime) ListLocalImages(ctx context.Context) ([]ImageSummary, error) {
	return r.client.ListImages(ctx)
}

func (r *DockerRuntime) LoadImageTar(ctx context.Context, tarData []byte) ([]string, error) {
	return r.client.LoadImage(ctx, bytes.NewReader(tarData))
}

func (r *DockerRuntime) RemoveImage(ctx context.Context, imageRef string, force bool) error {
	return r.client.RemoveImage(ctx, imageRef, force)
}

func (r *DockerRuntime) PruneImages(ctx context.Context) (PruneResult, error) {
	return r.client.PruneImages(ctx)
}

func writeEnvFile(path string, env map[string]string) error {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(env[k])
		b.WriteString("\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

func buildComposeOverride(app *store.App, network string) (string, error) {
	var parsed struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(app.ComposeYAML), &parsed); err != nil {
		return "", fmt.Errorf("parse compose yaml: %w", err)
	}
	if len(parsed.Services) == 0 {
		return "", fmt.Errorf("compose yaml must declare at least one service")
	}
	targetSvc := app.ServiceName
	if targetSvc == "" {
		// Pick first alphabetically if omitted
		names := make([]string, 0, len(parsed.Services))
		for k := range parsed.Services {
			names = append(names, k)
		}
		sort.Strings(names)
		targetSvc = names[0]
	}
	if _, ok := parsed.Services[targetSvc]; !ok {
		return "", fmt.Errorf("service_name %q not found in compose.yaml services", targetSvc)
	}

	svcOverrides := make(map[string]any, len(parsed.Services))
	for svcName := range parsed.Services {
		entry := map[string]any{
			"labels": map[string]string{
				"dockpilot.managed": "true",
				"dockpilot.app":     app.Name,
				"dockpilot.mode":    string(store.ModeCompose),
				"dockpilot.service": svcName,
			},
		}
		if svcName == targetSvc {
			entry["networks"] = map[string]any{
				"default": map[string]any{},
				network: map[string]any{
					"aliases": []string{app.Name, targetSvc},
				},
			}
		}
		svcOverrides[svcName] = entry
	}

	override := map[string]any{
		"services": svcOverrides,
		"networks": map[string]any{
			network: map[string]any{
				"external": true,
			},
		},
	}
	out, err := yaml.Marshal(override)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func runCompose(ctx context.Context, dir, project, baseFile, overrideFile string, args ...string) (string, error) {
	fullArgs := []string{"compose", "-p", project, "-f", baseFile}
	if _, err := os.Stat(overrideFile); err == nil {
		fullArgs = append(fullArgs, "-f", overrideFile)
	}
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, "docker", fullArgs...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}
