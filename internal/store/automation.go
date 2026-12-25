package store

import (
	"database/sql"
	"errors"
	"strconv"
	"time"
)

const cronJobCols = `
	id, name, description, schedule, type, payload_json, enabled, notify_on_fail,
	last_run_at, last_status, last_duration_ms, last_output, next_run_at, created_at, updated_at
`

func (s *Store) CreateCronJob(j *CronJob) error {
	now := time.Now().UTC()
	if j.CreatedAt.IsZero() {
		j.CreatedAt = now
	}
	j.UpdatedAt = now
	if j.PayloadJSON == "" {
		j.PayloadJSON = "{}"
	}
	_, err := s.db.Exec(`
		INSERT INTO cron_jobs (
			id, name, description, schedule, type, payload_json, enabled, notify_on_fail,
			last_run_at, last_status, last_duration_ms, last_output, next_run_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, j.ID, j.Name, j.Description, j.Schedule, string(j.Type), j.PayloadJSON, boolToInt(j.Enabled), boolToInt(j.NotifyOnFail),
		j.LastRunAt, j.LastStatus, j.LastDurationMs, j.LastOutput, j.NextRunAt, j.CreatedAt, j.UpdatedAt)
	return err
}

func (s *Store) UpdateCronJob(j *CronJob) error {
	j.UpdatedAt = time.Now().UTC()
	if j.PayloadJSON == "" {
		j.PayloadJSON = "{}"
	}
	res, err := s.db.Exec(`
		UPDATE cron_jobs
		SET description=?, schedule=?, type=?, payload_json=?, enabled=?, notify_on_fail=?,
		    last_run_at=?, last_status=?, last_duration_ms=?, last_output=?, next_run_at=?, updated_at=?
		WHERE id=?
	`, j.Description, j.Schedule, string(j.Type), j.PayloadJSON, boolToInt(j.Enabled), boolToInt(j.NotifyOnFail),
		j.LastRunAt, j.LastStatus, j.LastDurationMs, j.LastOutput, j.NextRunAt, j.UpdatedAt, j.ID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteCronJob(id string) error {
	res, err := s.db.Exec(`DELETE FROM cron_jobs WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetCronJobByName(name string) (*CronJob, error) {
	row := s.db.QueryRow(`SELECT `+cronJobCols+` FROM cron_jobs WHERE name=?`, name)
	return scanCronJob(row)
}

func (s *Store) ListCronJobs() ([]CronJob, error) {
	rows, err := s.db.Query(`SELECT ` + cronJobCols + ` FROM cron_jobs ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CronJob, 0)
	for rows.Next() {
		j, err := scanCronJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, rows.Err()
}

func scanCronJob(sc scanner) (*CronJob, error) {
	var j CronJob
	var typ string
	var enabled, notify int
	var lastRun, nextRun sql.NullTime
	err := sc.Scan(
		&j.ID, &j.Name, &j.Description, &j.Schedule, &typ, &j.PayloadJSON, &enabled, &notify,
		&lastRun, &j.LastStatus, &j.LastDurationMs, &j.LastOutput, &nextRun, &j.CreatedAt, &j.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	j.Type = CronJobType(typ)
	j.Enabled = enabled == 1
	j.NotifyOnFail = notify == 1
	if lastRun.Valid {
		t := lastRun.Time
		j.LastRunAt = &t
	}
	if nextRun.Valid {
		t := nextRun.Time
		j.NextRunAt = &t
	}
	return &j, nil
}

func (s *Store) AppendCronRun(r *CronRun) error {
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	res, err := s.db.Exec(`
		INSERT INTO cron_runs (job_id, job_name, trigger_source, status, duration_ms, output, error, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, r.JobID, r.JobName, r.Trigger, r.Status, r.DurationMs, r.Output, r.Error, r.CreatedAt)
	if err != nil {
		return err
	}
	r.ID, _ = res.LastInsertId()
	// Keep table compact (retain latest 500 runs)
	_, _ = s.db.Exec(`DELETE FROM cron_runs WHERE id NOT IN (SELECT id FROM cron_runs ORDER BY id DESC LIMIT 500)`)
	return nil
}

func (s *Store) ListCronRuns(jobID string, limit int) ([]CronRun, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	if jobID != "" {
		rows, err = s.db.Query(`
			SELECT id, job_id, job_name, trigger_source, status, duration_ms, output, error, created_at
			FROM cron_runs WHERE job_id=? ORDER BY id DESC LIMIT ?
		`, jobID, limit)
	} else {
		rows, err = s.db.Query(`
			SELECT id, job_id, job_name, trigger_source, status, duration_ms, output, error, created_at
			FROM cron_runs ORDER BY id DESC LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CronRun, 0)
	for rows.Next() {
		var r CronRun
		if err := rows.Scan(&r.ID, &r.JobID, &r.JobName, &r.Trigger, &r.Status, &r.DurationMs, &r.Output, &r.Error, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ===== Backups =====

func (s *Store) CreateBackupRecord(b *BackupRecord) error {
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO backup_records (id, name, target_type, target_ref, filename, local_path, size_bytes, remote_synced, remote_key, status, error, actor, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, b.ID, b.Name, string(b.TargetType), b.TargetRef, b.Filename, b.LocalPath, b.SizeBytes, boolToInt(b.RemoteSynced), b.RemoteKey, b.Status, b.Error, b.Actor, b.CreatedAt)
	return err
}

func (s *Store) GetBackupRecord(id string) (*BackupRecord, error) {
	var b BackupRecord
	var typ string
	var synced int
	err := s.db.QueryRow(`
		SELECT id, name, target_type, target_ref, filename, local_path, size_bytes, remote_synced, remote_key, status, error, actor, created_at
		FROM backup_records WHERE id=?
	`, id).Scan(&b.ID, &b.Name, &typ, &b.TargetRef, &b.Filename, &b.LocalPath, &b.SizeBytes, &synced, &b.RemoteKey, &b.Status, &b.Error, &b.Actor, &b.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	b.TargetType = BackupTargetType(typ)
	b.RemoteSynced = synced == 1
	return &b, nil
}

func (s *Store) DeleteBackupRecord(id string) error {
	res, err := s.db.Exec(`DELETE FROM backup_records WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListBackupRecords(limit int) ([]BackupRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT id, name, target_type, target_ref, filename, local_path, size_bytes, remote_synced, remote_key, status, error, actor, created_at
		FROM backup_records ORDER BY created_at DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BackupRecord, 0)
	for rows.Next() {
		var b BackupRecord
		var typ string
		var synced int
		if err := rows.Scan(&b.ID, &b.Name, &typ, &b.TargetRef, &b.Filename, &b.LocalPath, &b.SizeBytes, &synced, &b.RemoteKey, &b.Status, &b.Error, &b.Actor, &b.CreatedAt); err != nil {
			return nil, err
		}
		b.TargetType = BackupTargetType(typ)
		b.RemoteSynced = synced == 1
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) GetBackupConfig() BackupConfig {
	cfg := BackupConfig{
		S3Region:  "auto",
		S3Prefix:  "dockpilot-backups",
		KeepCount: 7,
	}
	if v, ok := s.GetSetting("backup_s3_endpoint"); ok {
		cfg.S3Endpoint = v
	}
	if v, ok := s.GetSetting("backup_s3_bucket"); ok {
		cfg.S3Bucket = v
	}
	if v, ok := s.GetSetting("backup_s3_region"); ok && v != "" {
		cfg.S3Region = v
	}
	if v, ok := s.GetSetting("backup_s3_access_key"); ok {
		cfg.S3AccessKey = v
	}
	if v, ok := s.GetSetting("backup_s3_secret_key"); ok {
		cfg.S3SecretKey = v
	}
	if v, ok := s.GetSetting("backup_s3_prefix"); ok {
		cfg.S3Prefix = v
	}
	if v, ok := s.GetSetting("backup_s3_path_style"); ok {
		cfg.S3PathStyle = v == "true" || v == "1"
	}
	if v, ok := s.GetSetting("backup_keep_count"); ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.KeepCount = n
		}
	}
	return cfg
}

func (s *Store) SaveBackupConfig(cfg BackupConfig) error {
	if cfg.KeepCount <= 0 {
		cfg.KeepCount = 7
	}
	pathStyle := "false"
	if cfg.S3PathStyle {
		pathStyle = "true"
	}
	pairs := map[string]string{
		"backup_s3_endpoint":   cfg.S3Endpoint,
		"backup_s3_bucket":     cfg.S3Bucket,
		"backup_s3_region":     cfg.S3Region,
		"backup_s3_access_key": cfg.S3AccessKey,
		"backup_s3_secret_key": cfg.S3SecretKey,
		"backup_s3_prefix":     cfg.S3Prefix,
		"backup_s3_path_style": pathStyle,
		"backup_keep_count":    strconv.Itoa(cfg.KeepCount),
	}
	for k, v := range pairs {
		if err := s.SetSetting(k, v); err != nil {
			return err
		}
	}
	return nil
}
