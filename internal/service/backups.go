package service

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dockpilot/internal/backup"
	"dockpilot/internal/store"
)

type RunBackupInput struct {
	Name       string                 `json:"name,omitempty"`
	TargetType store.BackupTargetType `json:"target_type"` // system | postgres | mysql | redis | dir
	Container  string                 `json:"container,omitempty"`
	DBUser     string                 `json:"db_user,omitempty"`
	DBPassword string                 `json:"db_password,omitempty"`
	DBName     string                 `json:"db_name,omitempty"`
	DirPath    string                 `json:"dir_path,omitempty"` // relative to DataDir
	UploadS3   *bool                  `json:"upload_s3,omitempty"`
}

func (o *Orchestrator) GetBackupConfig() store.BackupConfig {
	return o.store.GetBackupConfig()
}

func (o *Orchestrator) SaveBackupConfig(actor Actor, cfg store.BackupConfig) error {
	if err := o.store.SaveBackupConfig(cfg); err != nil {
		return err
	}
	o.audit(actor, "save_backup_config", "backup", "L1", map[string]any{"endpoint": cfg.S3Endpoint, "bucket": cfg.S3Bucket, "keep_count": cfg.KeepCount}, "ok", "saved", 0)
	return nil
}

func (o *Orchestrator) TestBackupS3(ctx context.Context) error {
	cfg := o.store.GetBackupConfig()
	return backup.NewS3Client(cfg).TestConnection(ctx)
}

func (o *Orchestrator) ListBackups(limit int) ([]store.BackupRecord, error) {
	return o.store.ListBackupRecords(limit)
}

func (o *Orchestrator) GetBackupRecord(id string) (*store.BackupRecord, error) {
	return o.store.GetBackupRecord(id)
}

func (o *Orchestrator) DeleteBackup(ctx context.Context, actor Actor, id string) error {
	rec, err := o.store.GetBackupRecord(id)
	if err != nil {
		return err
	}
	if rec.LocalPath != "" {
		_ = os.Remove(rec.LocalPath)
	}
	if rec.RemoteSynced && rec.RemoteKey != "" {
		s3c := backup.NewS3Client(o.store.GetBackupConfig())
		_ = s3c.DeleteObject(ctx, rec.RemoteKey)
	}
	if err := o.store.DeleteBackupRecord(id); err != nil {
		return err
	}
	o.audit(actor, "delete_backup", rec.Filename, "L2", map[string]any{"id": id}, "ok", "deleted", 0)
	return nil
}

func (o *Orchestrator) RunBackup(ctx context.Context, actor Actor, in RunBackupInput) (*store.BackupRecord, error) {
	start := time.Now()
	if in.TargetType == "" {
		in.TargetType = store.BackupTypeSystem
	}
	if err := os.MkdirAll(o.cfg.BackupsDir(), 0o755); err != nil {
		return nil, err
	}

	ts := time.Now().UTC().Format("20060102-150405")
	label := strings.TrimSpace(in.Name)
	if label == "" {
		label = string(in.TargetType)
	}
	safeLabel := sanitizeFileSlug(label)

	var (
		archiveBytes []byte
		filename     string
		targetRef    string
		backupErr    error
	)

	switch in.TargetType {
	case store.BackupTypeSystem:
		filename = fmt.Sprintf("%s-%s.tar.gz", safeLabel, ts)
		targetRef = "dockpilot-control-plane"
		archiveBytes, backupErr = o.buildSystemBackupArchive()

	case store.BackupTypePostgres:
		if strings.TrimSpace(in.Container) == "" {
			return nil, fmt.Errorf("container is required for postgres backup")
		}
		user := in.DBUser
		if user == "" {
			user = "postgres"
		}
		cmd := []string{"pg_dump", "-U", user}
		if in.DBName != "" {
			cmd = append(cmd, in.DBName)
		} else {
			cmd = []string{"pg_dumpall", "-U", user}
		}
		filename = fmt.Sprintf("pg-%s-%s.sql.gz", sanitizeFileSlug(in.Container), ts)
		targetRef = in.Container
		out, err := o.rt.ExecInContainer(ctx, in.Container, cmd)
		if err != nil {
			backupErr = fmt.Errorf("pg_dump failed: %w", err)
		} else {
			archiveBytes, backupErr = gzipBytes([]byte(out))
		}

	case store.BackupTypeMySQL:
		if strings.TrimSpace(in.Container) == "" {
			return nil, fmt.Errorf("container is required for mysql backup")
		}
		user := in.DBUser
		if user == "" {
			user = "root"
		}
		cmd := []string{"mysqldump", "-u" + user}
		if in.DBPassword != "" {
			cmd = append(cmd, "-p"+in.DBPassword)
		}
		if in.DBName != "" {
			cmd = append(cmd, in.DBName)
		} else {
			cmd = append(cmd, "--all-databases")
		}
		filename = fmt.Sprintf("mysql-%s-%s.sql.gz", sanitizeFileSlug(in.Container), ts)
		targetRef = in.Container
		out, err := o.rt.ExecInContainer(ctx, in.Container, cmd)
		if err != nil {
			backupErr = fmt.Errorf("mysqldump failed: %w", err)
		} else {
			archiveBytes, backupErr = gzipBytes([]byte(out))
		}

	case store.BackupTypeRedis:
		if strings.TrimSpace(in.Container) == "" {
			return nil, fmt.Errorf("container is required for redis backup")
		}
		filename = fmt.Sprintf("redis-%s-%s.rdb.gz", sanitizeFileSlug(in.Container), ts)
		targetRef = in.Container
		out, err := o.rt.ExecInContainer(ctx, in.Container, []string{"sh", "-c", "redis-cli SAVE >/dev/null && cat /data/dump.rdb"})
		if err != nil {
			backupErr = fmt.Errorf("redis backup failed: %w", err)
		} else {
			archiveBytes, backupErr = gzipBytes([]byte(out))
		}

	case store.BackupTypeDir:
		rel := strings.TrimSpace(in.DirPath)
		if rel == "" {
			return nil, fmt.Errorf("dir_path (relative to data dir, e.g. www/docs or apps/orders) is required")
		}
		fullDir := filepath.Clean(filepath.Join(o.cfg.DataDir, rel))
		cleanBase := filepath.Clean(o.cfg.DataDir) + string(os.PathSeparator)
		if !strings.HasPrefix(fullDir, cleanBase) {
			return nil, fmt.Errorf("dir_path must stay inside data directory")
		}
		filename = fmt.Sprintf("dir-%s-%s.tar.gz", sanitizeFileSlug(rel), ts)
		targetRef = rel
		archiveBytes, backupErr = tarGzDirectory(fullDir)

	default:
		return nil, fmt.Errorf("unsupported backup target_type %q", in.TargetType)
	}

	rec := &store.BackupRecord{
		ID:         newID("bak"),
		Name:       label,
		TargetType: in.TargetType,
		TargetRef:  targetRef,
		Filename:   filename,
		Status:     "ok",
		Actor:      actor.ID,
	}

	if backupErr != nil {
		rec.Status = "error"
		rec.Error = backupErr.Error()
		_ = o.store.CreateBackupRecord(rec)
		o.notifier.Notify(ctx, "backup-fail:"+label, "critical", "backup", targetRef, fmt.Sprintf("[备份失败] %s", label),
			fmt.Sprintf("**类型**：`%s`\n**目标**：`%s`\n**错误**：`%s`", in.TargetType, targetRef, backupErr.Error()))
		o.audit(actor, "run_backup", label, "L1", map[string]any{"type": in.TargetType, "target": targetRef}, "error", backupErr.Error(), time.Since(start))
		return rec, backupErr
	}

	localPath := filepath.Join(o.cfg.BackupsDir(), filename)
	if err := os.WriteFile(localPath, archiveBytes, 0o600); err != nil {
		return nil, fmt.Errorf("write local backup file: %w", err)
	}
	rec.LocalPath = localPath
	rec.SizeBytes = int64(len(archiveBytes))

	// Upload to S3 / Aliyun OSS / Cloudflare R2 if configured and enabled
	bCfg := o.store.GetBackupConfig()
	wantUpload := true
	if in.UploadS3 != nil {
		wantUpload = *in.UploadS3
	}
	s3c := backup.NewS3Client(bCfg)
	if wantUpload && s3c.Configured() {
		prefix := strings.Trim(strings.TrimSpace(bCfg.S3Prefix), "/")
		remoteKey := filename
		if prefix != "" {
			remoteKey = prefix + "/" + filename
		}
		if err := s3c.PutObject(ctx, remoteKey, archiveBytes, "application/gzip"); err != nil {
			rec.Error = "local backup saved, but remote S3/OSS upload failed: " + err.Error()
			o.notifier.Notify(ctx, "backup-s3:"+label, "warning", "backup", targetRef, fmt.Sprintf("[备份机外上传失败] %s", label),
				fmt.Sprintf("本地备份已保存（`%s`），但上传到对象存储失败：`%s`", filename, err.Error()))
		} else {
			rec.RemoteSynced = true
			rec.RemoteKey = remoteKey
		}
	}

	if err := o.store.CreateBackupRecord(rec); err != nil {
		return nil, err
	}

	// Enforce retention rotation
	o.pruneOldBackups(ctx, bCfg.KeepCount, s3c)

	o.audit(actor, "run_backup", filename, "L1", map[string]any{
		"type":          in.TargetType,
		"size_bytes":    rec.SizeBytes,
		"remote_synced": rec.RemoteSynced,
	}, "ok", fmt.Sprintf("size=%dB synced=%t", rec.SizeBytes, rec.RemoteSynced), time.Since(start))

	return rec, nil
}

func (o *Orchestrator) buildSystemBackupArchive() ([]byte, error) {
	// 1. Hot consistent SQLite snapshot using VACUUM INTO
	snapPath := filepath.Join(o.cfg.BackupsDir(), ".snap-"+newID("db")+".sqlite")
	if err := o.store.SnapshotTo(snapPath); err != nil {
		return nil, fmt.Errorf("sqlite snapshot: %w", err)
	}
	defer os.Remove(snapPath)

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	addFile := func(diskPath, archiveName string) error {
		info, err := os.Stat(diskPath)
		if err != nil || info.IsDir() {
			return nil
		}
		f, err := os.Open(diskPath)
		if err != nil {
			return err
		}
		defer f.Close()
		hdr := &tar.Header{
			Name:    filepath.ToSlash(archiveName),
			Size:    info.Size(),
			Mode:    0o600,
			ModTime: info.ModTime(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		return err
	}

	if err := addFile(snapPath, "dockpilot.db"); err != nil {
		return nil, err
	}

	// 2. Include Caddyfile & caddy/sites/*.caddy
	_ = addFile(filepath.Join(o.cfg.CaddyDir(), "Caddyfile"), "caddy/Caddyfile")
	if entries, err := os.ReadDir(o.cfg.CaddySitesDir()); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".caddy") {
				_ = addFile(filepath.Join(o.cfg.CaddySitesDir(), e.Name()), "caddy/sites/"+e.Name())
			}
		}
	}

	// 3. Include apps/*/.env and apps/*/compose.yaml
	if appDirs, err := os.ReadDir(o.cfg.AppsDir()); err == nil {
		for _, d := range appDirs {
			if !d.IsDir() {
				continue
			}
			base := filepath.Join(o.cfg.AppsDir(), d.Name())
			_ = addFile(filepath.Join(base, ".env"), "apps/"+d.Name()+"/.env")
			_ = addFile(filepath.Join(base, "compose.yaml"), "apps/"+d.Name()+"/compose.yaml")
		}
	}

	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (o *Orchestrator) pruneOldBackups(ctx context.Context, keep int, s3c *backup.S3Client) {
	if keep <= 0 {
		keep = 7
	}
	all, err := o.store.ListBackupRecords(500)
	if err != nil || len(all) <= keep {
		return
	}
	for _, old := range all[keep:] {
		if old.LocalPath != "" {
			_ = os.Remove(old.LocalPath)
		}
		if old.RemoteSynced && old.RemoteKey != "" && s3c.Configured() {
			_ = s3c.DeleteObject(ctx, old.RemoteKey)
		}
		_ = o.store.DeleteBackupRecord(old.ID)
	}
}

func tarGzDirectory(root string) ([]byte, error) {
	if _, err := os.Stat(root); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		hdr := &tar.Header{
			Name:    filepath.ToSlash(rel),
			Size:    info.Size(),
			Mode:    0o644,
			ModTime: info.ModTime(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err = io.Copy(tw, f)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gzipBytes(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func sanitizeFileSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "backup"
	}
	return out
}
