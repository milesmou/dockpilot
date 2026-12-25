package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1) // SQLite optimal single writer pool
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate sqlite: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS apps (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	mode TEXT NOT NULL DEFAULT 'image',
	image TEXT NOT NULL DEFAULT '',
	pull_policy TEXT NOT NULL DEFAULT 'if-not-present',
	compose_yaml TEXT NOT NULL DEFAULT '',
	service_name TEXT NOT NULL DEFAULT '',
	internal_port INTEGER NOT NULL DEFAULT 8000,
	domain TEXT NOT NULL DEFAULT '',
	health_path TEXT NOT NULL DEFAULT '/health',
	webhook_token TEXT NOT NULL DEFAULT '',
	env_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL DEFAULT 'stopped',
	current_revision INTEGER NOT NULL DEFAULT 0,
	prev_revision INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS revisions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	app_id TEXT NOT NULL,
	version INTEGER NOT NULL,
	mode TEXT NOT NULL,
	image TEXT NOT NULL DEFAULT '',
	compose_yaml TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT '',
	actor TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	FOREIGN KEY (app_id) REFERENCES apps(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_revisions_app_version ON revisions(app_id, version DESC);

CREATE TABLE IF NOT EXISTS approvals (
	id TEXT PRIMARY KEY,
	action TEXT NOT NULL,
	target_app TEXT NOT NULL,
	payload_json TEXT NOT NULL DEFAULT '{}',
	reason TEXT NOT NULL DEFAULT '',
	requested_by TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	decision_by TEXT NOT NULL DEFAULT '',
	result_message TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	decided_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_approvals_status ON approvals(status, created_at DESC);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	actor_type TEXT NOT NULL,
	actor_id TEXT NOT NULL,
	action TEXT NOT NULL,
	target TEXT NOT NULL DEFAULT '',
	risk_level TEXT NOT NULL DEFAULT 'L0',
	params_json TEXT NOT NULL DEFAULT '{}',
	status TEXT NOT NULL,
	summary TEXT NOT NULL DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_created ON audit_logs(created_at DESC);

CREATE TABLE IF NOT EXISTS alert_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	dedup_key TEXT NOT NULL,
	severity TEXT NOT NULL,
	category TEXT NOT NULL,
	target TEXT NOT NULL,
	title TEXT NOT NULL,
	message TEXT NOT NULL,
	delivered INTEGER NOT NULL DEFAULT 0,
	delivery_err TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_alert_events_created ON alert_events(created_at DESC);

CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sites (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	type TEXT NOT NULL DEFAULT 'proxy',
	domain TEXT NOT NULL,
	aliases_json TEXT NOT NULL DEFAULT '[]',
	path_prefix TEXT NOT NULL DEFAULT '/',
	strip_prefix INTEGER NOT NULL DEFAULT 0,
	app_name TEXT NOT NULL DEFAULT '',
	upstream TEXT NOT NULL DEFAULT '',
	health_path TEXT NOT NULL DEFAULT '',
	root_dir TEXT NOT NULL DEFAULT '',
	redirect_url TEXT NOT NULL DEFAULT '',
	redirect_code INTEGER NOT NULL DEFAULT 301,
	auto_https INTEGER NOT NULL DEFAULT 1,
	enable_gzip INTEGER NOT NULL DEFAULT 1,
	spa_fallback INTEGER NOT NULL DEFAULT 1,
	cors_enabled INTEGER NOT NULL DEFAULT 0,
	max_body_mb INTEGER NOT NULL DEFAULT 0,
	basic_auth_user TEXT NOT NULL DEFAULT '',
	basic_auth_hash TEXT NOT NULL DEFAULT '',
	custom_headers_json TEXT NOT NULL DEFAULT '{}',
	extra_caddy TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sites_domain ON sites(domain);
CREATE INDEX IF NOT EXISTS idx_sites_app_name ON sites(app_name);

CREATE TABLE IF NOT EXISTS cron_jobs (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	schedule TEXT NOT NULL,
	type TEXT NOT NULL,
	payload_json TEXT NOT NULL DEFAULT '{}',
	enabled INTEGER NOT NULL DEFAULT 1,
	notify_on_fail INTEGER NOT NULL DEFAULT 1,
	last_run_at DATETIME,
	last_status TEXT NOT NULL DEFAULT '',
	last_duration_ms INTEGER NOT NULL DEFAULT 0,
	last_output TEXT NOT NULL DEFAULT '',
	next_run_at DATETIME,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS cron_runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	job_id TEXT NOT NULL,
	job_name TEXT NOT NULL,
	trigger_source TEXT NOT NULL DEFAULT 'schedule',
	status TEXT NOT NULL,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	output TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cron_runs_job ON cron_runs(job_id, id DESC);

CREATE TABLE IF NOT EXISTS backup_records (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	target_type TEXT NOT NULL,
	target_ref TEXT NOT NULL DEFAULT '',
	filename TEXT NOT NULL,
	local_path TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	remote_synced INTEGER NOT NULL DEFAULT 0,
	remote_key TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	error TEXT NOT NULL DEFAULT '',
	actor TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_backup_records_created ON backup_records(created_at DESC);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Idempotent column migrations for existing databases
	_, _ = s.db.Exec(`ALTER TABLE apps ADD COLUMN pull_policy TEXT NOT NULL DEFAULT 'if-not-present'`)
	_, _ = s.db.Exec(`ALTER TABLE apps ADD COLUMN webhook_token TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE sites ADD COLUMN path_prefix TEXT NOT NULL DEFAULT '/'`)
	_, _ = s.db.Exec(`ALTER TABLE sites ADD COLUMN strip_prefix INTEGER NOT NULL DEFAULT 0`)
	return nil
}

// SnapshotTo creates a consistent hot backup copy of the SQLite database using VACUUM INTO.
func (s *Store) SnapshotTo(destPath string) error {
	_ = os.Remove(destPath)
	_, err := s.db.Exec(`VACUUM INTO ?`, destPath)
	return err
}
