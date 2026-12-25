export type PullPolicy = 'if-not-present' | 'never' | 'always';

export interface AppItem {
  id: string;
  name: string;
  description: string;
  mode: 'image' | 'compose';
  image?: string;
  pull_policy: PullPolicy;
  compose_yaml?: string;
  service_name: string;
  internal_port: number;
  domain: string;
  health_path: string;
  env?: Record<string, string>;
  status: string;
  current_revision: number;
  prev_revision: number;
  created_at: string;
  updated_at: string;
}

export interface HostMetrics {
  hostname: string;
  os: string;
  arch: string;
  num_cpu: number;
  load_1m: number;
  mem_total_mb: number;
  mem_used_mb: number;
  mem_used_pct: number;
  disk_total_gb: number;
  disk_used_gb: number;
  disk_used_pct: number;
  runtime_mode: string;
  collected_at: string;
}

export interface TLSCertStatus {
  domain: string;
  valid: boolean;
  issuer?: string;
  not_after?: string;
  days_remaining: number;
  error?: string;
}

export interface OverviewResp {
  host: HostMetrics;
  app_count: number;
  site_count: number;
  container_count: number;
  tls_certificates: TLSCertStatus[];
  pending_approvals: number;
  mcp_endpoint: string;
}

export type SiteType = 'proxy' | 'static' | 'redirect';

export interface SiteItem {
  id: string;
  name: string;
  description: string;
  type: SiteType;
  domain: string;
  aliases?: string[];
  path_prefix: string;
  strip_prefix: boolean;
  app_name?: string;
  upstream?: string;
  health_path?: string;
  root_dir?: string;
  redirect_url?: string;
  redirect_code?: number;
  auto_https: boolean;
  enable_gzip: boolean;
  spa_fallback: boolean;
  cors_enabled: boolean;
  max_body_mb: number;
  basic_auth_user?: string;
  basic_auth_hash?: string;
  custom_headers?: Record<string, string>;
  extra_caddy?: string;
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

export interface SiteListEntry {
  site: SiteItem;
  tls: TLSCertStatus;
  caddy_config: string;
  shared_domain_count?: number;
}

export interface SiteDetailResp {
  site: SiteItem;
  caddy_config: string;
  tls: TLSCertStatus;
  recent_errors?: Array<{
    timestamp: string;
    method: string;
    uri: string;
    status: number;
    duration_ms: number;
  }>;
  static_files?: string[];
}

export interface LocalImageItem {
  id: string;
  repo_tags: string[];
  size_mb: number;
  created_at: string;
  in_use_by?: string[];
}

export interface PruneResult {
  images_deleted: number;
  space_reclaimed_mb: number;
}

export type CronJobType = 'http' | 'docker_exec' | 'prune_images' | 'backup';

export interface CronJobItem {
  id: string;
  name: string;
  description: string;
  schedule: string;
  type: CronJobType;
  payload_json: string;
  enabled: boolean;
  notify_on_fail: boolean;
  last_run_at?: string;
  last_status?: string;
  last_duration_ms: number;
  last_output?: string;
  next_run_at?: string;
  created_at: string;
}

export interface CronRunItem {
  id: number;
  job_id: string;
  job_name: string;
  trigger: string;
  status: string;
  duration_ms: number;
  output: string;
  error?: string;
  created_at: string;
}

export type BackupTargetType = 'system' | 'postgres' | 'mysql' | 'redis' | 'dir';

export interface BackupRecordItem {
  id: string;
  name: string;
  target_type: BackupTargetType;
  target_ref: string;
  filename: string;
  size_bytes: number;
  remote_synced: boolean;
  remote_key?: string;
  status: string;
  error?: string;
  actor: string;
  created_at: string;
}

export interface BackupConfig {
  s3_endpoint: string;
  s3_bucket: string;
  s3_region: string;
  s3_access_key: string;
  s3_secret_key: string;
  s3_prefix: string;
  s3_path_style: boolean;
  keep_count: number;
}

export interface DiagnosisReport {
  app_name: string;
  mode: string;
  domain: string;
  current_revision: number;
  runtime_state: {
    status: string;
    primary_ip?: string;
    oom_killed: boolean;
    last_exit_code: number;
    restart_count: number;
  };
  internal_health: {
    ok: boolean;
    status_code?: number;
    latency_ms: number;
    target_url: string;
    error?: string;
  };
  tls_status: TLSCertStatus;
  caddy_recent_errors?: Array<{
    timestamp: string;
    method: string;
    uri: string;
    status: number;
    duration_ms: number;
  }>;
  recent_error_logs?: string[];
  root_cause_hints: string[];
  diagnosed_at: string;
}

export interface ApprovalItem {
  id: string;
  action: string;
  target_app: string;
  reason: string;
  requested_by: string;
  status: string;
  decision_by?: string;
  result_message?: string;
  created_at: string;
  decided_at?: string;
}

export interface AlertEventItem {
  id: number;
  severity: string;
  category: string;
  target: string;
  title: string;
  message: string;
  delivered: boolean;
  delivery_err?: string;
  created_at: string;
}

export interface AuditLogItem {
  id: number;
  actor_type: string;
  actor_id: string;
  action: string;
  target: string;
  risk_level: string;
  status: string;
  summary: string;
  duration_ms: number;
  created_at: string;
}

export interface AlertSettings {
  feishu_webhook: string;
  feishu_secret: string;
  base_domain: string;
  disk_threshold: number;
  mem_threshold: number;
  tls_warn_days: number;
  cooldown_minutes: number;
  image_mirrors: string[];
  ghcr_mirror: string;
}

export class ApiClient {
  constructor(private token: string) {}

  async request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const res = await fetch(path, {
      ...init,
      headers: {
        'Content-Type': 'application/json',
        Authorization: `Bearer ${this.token}`,
        ...(init.headers || {}),
      },
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.error || `HTTP ${res.status}`);
    }
    return data as T;
  }

  async uploadFile<T>(path: string, file: File): Promise<T> {
    const form = new FormData();
    form.append('file', file);
    const res = await fetch(path, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${this.token}`,
      },
      body: form,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.error || `HTTP ${res.status}`);
    }
    return data as T;
  }
}
