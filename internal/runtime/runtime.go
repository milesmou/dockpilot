package runtime

import (
	"context"
	"time"

	"dockpilot/internal/store"
)

type ContainerSummary struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	AppName      string    `json:"app_name"`
	Image        string    `json:"image"`
	State        string    `json:"state"` // running | exited | restarting | created | missing
	StatusText   string    `json:"status_text"`
	ExitCode     int       `json:"exit_code"`
	OOMKilled    bool      `json:"oom_killed"`
	RestartCount int       `json:"restart_count"`
	IPAddress    string    `json:"ip_address,omitempty"`
	StartedAt    time.Time `json:"started_at,omitempty"`
}

type AppRuntimeState struct {
	Status       string             `json:"status"` // running | stopped | degraded | missing
	Containers   []ContainerSummary `json:"containers"`
	PrimaryIP    string             `json:"primary_ip,omitempty"`
	OOMKilled    bool               `json:"oom_killed"`
	LastExitCode int                `json:"last_exit_code"`
	RestartCount int                `json:"restart_count"`
}

type HealthProbeResult struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code,omitempty"`
	LatencyMs  int64  `json:"latency_ms"`
	TargetURL  string `json:"target_url"`
	Error      string `json:"error,omitempty"`
}

type ImageSummary struct {
	ID        string    `json:"id"`
	RepoTags  []string  `json:"repo_tags"`
	SizeMB    float64   `json:"size_mb"`
	CreatedAt time.Time `json:"created_at"`
	InUseBy   []string  `json:"in_use_by,omitempty"`
}

type PruneResult struct {
	ImagesDeleted  int     `json:"images_deleted"`
	SpaceReclaimed float64 `json:"space_reclaimed_mb"`
}

type ContainerRuntime interface {
	Mode() string
	EnsureNetwork(ctx context.Context, name string) error
	DeployImage(ctx context.Context, app *store.App) error
	DeployCompose(ctx context.Context, app *store.App, appDir string) error
	RestartApp(ctx context.Context, app *store.App, appDir string) error
	StopAndRemoveApp(ctx context.Context, app *store.App, appDir string) error
	InspectApp(ctx context.Context, app *store.App) (*AppRuntimeState, error)
	GetLogs(ctx context.Context, app *store.App, tail int) (string, error)
	ProbeHealth(ctx context.Context, app *store.App) HealthProbeResult
	ExecInContainer(ctx context.Context, containerName string, cmd []string) (string, error)
	ListManagedContainers(ctx context.Context) ([]ContainerSummary, error)
	ImageExists(ctx context.Context, image string) (bool, error)
	ListLocalImages(ctx context.Context) ([]ImageSummary, error)
	LoadImageTar(ctx context.Context, tarData []byte) ([]string, error)
	RemoveImage(ctx context.Context, imageRef string, force bool) error
	PruneImages(ctx context.Context) (PruneResult, error)
}
