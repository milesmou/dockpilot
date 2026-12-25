package store

import (
	"regexp"
	"strings"
	"time"
)

type DeployMode string

const (
	ModeImage   DeployMode = "image"
	ModeCompose DeployMode = "compose"
)

type PullPolicy string

const (
	PullIfNotPresent PullPolicy = "if-not-present" // Use local image if present; pull otherwise (default)
	PullNever        PullPolicy = "never"          // Strictly use local image only; never contact remote registry
	PullAlways       PullPolicy = "always"         // Always pull from remote registry
)

func NormalizePullPolicy(p PullPolicy) PullPolicy {
	switch strings.ToLower(strings.TrimSpace(string(p))) {
	case string(PullNever):
		return PullNever
	case string(PullAlways):
		return PullAlways
	default:
		return PullIfNotPresent
	}
}

type SiteType string

const (
	SiteTypeProxy    SiteType = "proxy"
	SiteTypeStatic   SiteType = "static"
	SiteTypeRedirect SiteType = "redirect"
)

type Site struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	Type          SiteType          `json:"type"` // proxy | static | redirect
	Domain        string            `json:"domain"`
	Aliases       []string          `json:"aliases,omitempty"`
	PathPrefix    string            `json:"path_prefix"`              // e.g. "/" (default), "/api/orders", "/docs"
	StripPrefix   bool              `json:"strip_prefix"`             // strip path_prefix before forwarding/serving
	AppName       string            `json:"app_name,omitempty"`       // linked DockPilot Docker app (optional for proxy)
	Upstream      string            `json:"upstream,omitempty"`       // e.g. orders:8080 or http://127.0.0.1:9000
	HealthPath    string            `json:"health_path,omitempty"`    // proxy upstream health check uri
	RootDir       string            `json:"root_dir,omitempty"`       // relative path under www dir (for static)
	RedirectURL   string            `json:"redirect_url,omitempty"`   // target URL (for redirect)
	RedirectCode  int               `json:"redirect_code,omitempty"`  // 301 or 302
	AutoHTTPS     bool              `json:"auto_https"`               // default true
	EnableGzip    bool              `json:"enable_gzip"`              // zstd + gzip
	SPAFallback   bool              `json:"spa_fallback"`             // static try_files {path} /index.html
	CORSEnabled   bool              `json:"cors_enabled"`             // add permissive CORS headers
	MaxBodyMB     int               `json:"max_body_mb"`              // request_body max_size (0 = unlimited)
	BasicAuthUser string            `json:"basic_auth_user,omitempty"`
	BasicAuthHash string            `json:"basic_auth_hash,omitempty"` // bcrypt hash (masked to agent/UI)
	CustomHeaders map[string]string `json:"custom_headers,omitempty"`
	ExtraCaddy    string            `json:"extra_caddy,omitempty"`
	Enabled       bool              `json:"enabled"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

func (s Site) MaskedCopy() Site {
	cp := s
	if cp.BasicAuthHash != "" {
		cp.BasicAuthHash = "***"
	}
	return cp
}

func (s Site) AllDomains() []string {
	out := make([]string, 0, 1+len(s.Aliases))
	if strings.TrimSpace(s.Domain) != "" {
		out = append(out, strings.TrimSpace(s.Domain))
	}
	for _, a := range s.Aliases {
		a = strings.TrimSpace(a)
		if a != "" && !strings.EqualFold(a, s.Domain) {
			out = append(out, a)
		}
	}
	return out
}

// NormalizePathPrefix returns "/" for root or a clean "/prefix" with no trailing slash.
func NormalizePathPrefix(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/"
	}
	return p
}

type App struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Description     string            `json:"description"`
	Mode            DeployMode        `json:"mode"`
	Image           string            `json:"image,omitempty"`
	PullPolicy      PullPolicy        `json:"pull_policy"`
	ComposeYAML     string            `json:"compose_yaml,omitempty"`
	ServiceName     string            `json:"service_name"` // Target upstream container/service for Caddy
	InternalPort    int               `json:"internal_port"`
	Domain          string            `json:"domain"`
	HealthPath      string            `json:"health_path"`
	WebhookToken    string            `json:"webhook_token,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
	Status          string            `json:"status"` // running | stopped | unhealthy | deploying | error
	CurrentRevision int               `json:"current_revision"`
	PrevRevision    int               `json:"prev_revision"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

// MaskedCopy returns a shallow clone with sensitive env values replaced by "***".
func (a App) MaskedCopy() App {
	cp := a
	if cp.WebhookToken != "" {
		cp.WebhookToken = maskValue(cp.WebhookToken)
	}
	if len(a.Env) > 0 {
		cp.Env = make(map[string]string, len(a.Env))
		for k, v := range a.Env {
			if IsSensitiveKey(k) {
				cp.Env[k] = maskValue(v)
			} else {
				cp.Env[k] = v
			}
		}
	}
	return cp
}

type Revision struct {
	ID          int64      `json:"id"`
	AppID       string     `json:"app_id"`
	Version     int        `json:"version"`
	Mode        DeployMode `json:"mode"`
	Image       string     `json:"image,omitempty"`
	ComposeYAML string     `json:"compose_yaml,omitempty"`
	Status      string     `json:"status"` // deploying | active | failed | rolled_back
	Message     string     `json:"message"`
	Actor       string     `json:"actor"`
	CreatedAt   time.Time  `json:"created_at"`
}

type Approval struct {
	ID            string     `json:"id"`
	Action        string     `json:"action"` // e.g., delete_app
	TargetApp     string     `json:"target_app"`
	PayloadJSON   string     `json:"payload_json"`
	Reason        string     `json:"reason"`
	RequestedBy   string     `json:"requested_by"`
	Status        string     `json:"status"` // pending | approved | rejected | executed | failed
	DecisionBy    string     `json:"decision_by,omitempty"`
	ResultMessage string     `json:"result_message,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	DecidedAt     *time.Time `json:"decided_at,omitempty"`
}

type AuditLog struct {
	ID         int64     `json:"id"`
	ActorType  string    `json:"actor_type"` // admin | agent | system
	ActorID    string    `json:"actor_id"`
	Action     string    `json:"action"`
	Target     string    `json:"target"`
	RiskLevel  string    `json:"risk_level"` // L0 | L1 | L2
	ParamsJSON string    `json:"params_json"`
	Status     string    `json:"status"` // ok | pending_approval | error
	Summary    string    `json:"summary"`
	DurationMs int64     `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
}

type AlertEvent struct {
	ID         int64     `json:"id"`
	DedupKey   string    `json:"dedup_key"`
	Severity   string    `json:"severity"` // critical | warning | info | resolved
	Category   string    `json:"category"` // health | crash | host | tls | approval | deploy
	Target     string    `json:"target"`
	Title      string    `json:"title"`
	Message    string    `json:"message"`
	Delivered  bool      `json:"delivered"`
	DeliveryErr string   `json:"delivery_err,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type AlertSettings struct {
	FeishuWebhook   string   `json:"feishu_webhook"`
	FeishuSecret    string   `json:"feishu_secret"`
	BaseDomain      string   `json:"base_domain"`
	DiskThreshold   float64  `json:"disk_threshold"`
	MemThreshold    float64  `json:"mem_threshold"`
	TLSWarnDays     int      `json:"tls_warn_days"`
	CooldownMinutes int      `json:"cooldown_minutes"`
	ImageMirrors    []string `json:"image_mirrors"`
	GHCRMirror      string   `json:"ghcr_mirror"`
}

type CronJobType string

const (
	CronTypeHTTP        CronJobType = "http"
	CronTypeDockerExec  CronJobType = "docker_exec"
	CronTypePruneImages CronJobType = "prune_images"
	CronTypeBackup      CronJobType = "backup"
)

type CronJob struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	Description    string      `json:"description"`
	Schedule       string      `json:"schedule"` // 5-field cron or @hourly/@daily/@weekly/@every 10m
	Type           CronJobType `json:"type"`
	PayloadJSON    string      `json:"payload_json"`
	Enabled        bool        `json:"enabled"`
	NotifyOnFail   bool        `json:"notify_on_fail"`
	LastRunAt      *time.Time  `json:"last_run_at,omitempty"`
	LastStatus     string      `json:"last_status,omitempty"` // ok | error | running
	LastDurationMs int64       `json:"last_duration_ms"`
	LastOutput     string      `json:"last_output,omitempty"`
	NextRunAt      *time.Time  `json:"next_run_at,omitempty"`
	CreatedAt      time.Time   `json:"created_at"`
	UpdatedAt      time.Time   `json:"updated_at"`
}

type CronRun struct {
	ID         int64     `json:"id"`
	JobID      string    `json:"job_id"`
	JobName    string    `json:"job_name"`
	Trigger    string    `json:"trigger"` // schedule | manual | agent
	Status     string    `json:"status"`  // ok | error
	DurationMs int64     `json:"duration_ms"`
	Output     string    `json:"output"`
	Error      string    `json:"error,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type BackupTargetType string

const (
	BackupTypeSystem   BackupTargetType = "system"
	BackupTypePostgres BackupTargetType = "postgres"
	BackupTypeMySQL    BackupTargetType = "mysql"
	BackupTypeRedis    BackupTargetType = "redis"
	BackupTypeDir      BackupTargetType = "dir"
)

type BackupRecord struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	TargetType   BackupTargetType `json:"target_type"`
	TargetRef    string           `json:"target_ref"`
	Filename     string           `json:"filename"`
	LocalPath    string           `json:"local_path"`
	SizeBytes    int64            `json:"size_bytes"`
	RemoteSynced bool             `json:"remote_synced"`
	RemoteKey    string           `json:"remote_key,omitempty"`
	Status       string           `json:"status"` // ok | error
	Error        string           `json:"error,omitempty"`
	Actor        string           `json:"actor"`
	CreatedAt    time.Time        `json:"created_at"`
}

type BackupConfig struct {
	S3Endpoint  string `json:"s3_endpoint"`
	S3Bucket    string `json:"s3_bucket"`
	S3Region    string `json:"s3_region"`
	S3AccessKey string `json:"s3_access_key"`
	S3SecretKey string `json:"s3_secret_key"`
	S3Prefix    string `json:"s3_prefix"`
	S3PathStyle bool   `json:"s3_path_style"`
	KeepCount   int    `json:"keep_count"`
}

var (
	sensitiveKeyRe = regexp.MustCompile(`(?i)(secret|token|key|pass|pwd|auth|dsn|credential|private|cert|cookie|jwt)`)
	inlineSecretRe = regexp.MustCompile(`(?i)((?:password|passwd|secret|token|api[_-]?key|authorization|bearer)[\s:=]+)([^\s"',;]+)`)
)

func IsSensitiveKey(k string) bool {
	return sensitiveKeyRe.MatchString(k)
}

func maskValue(v string) string {
	if v == "" {
		return ""
	}
	if len(v) <= 4 {
		return "***"
	}
	return v[:2] + "***" + v[len(v)-2:]
}

// RedactText strips known secret values and common inline credential patterns from log output.
func RedactText(input string, env map[string]string) string {
	out := input
	for k, v := range env {
		if v == "" || len(v) < 4 {
			continue
		}
		if IsSensitiveKey(k) {
			out = strings.ReplaceAll(out, v, "[REDACTED:"+k+"]")
		}
	}
	out = inlineSecretRe.ReplaceAllString(out, "${1}[REDACTED]")
	return out
}
