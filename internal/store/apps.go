package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var ErrNotFound = errors.New("not found")

func (s *Store) CreateApp(app *App) error {
	now := time.Now().UTC()
	if app.CreatedAt.IsZero() {
		app.CreatedAt = now
	}
	app.UpdatedAt = now
	envJSON, err := json.Marshal(app.Env)
	if err != nil {
		return err
	}
	if app.Env == nil {
		envJSON = []byte("{}")
	}
	app.PullPolicy = NormalizePullPolicy(app.PullPolicy)
	_, err = s.db.Exec(`
		INSERT INTO apps (id, name, description, mode, image, pull_policy, compose_yaml, service_name, internal_port, domain, health_path, webhook_token, env_json, status, current_revision, prev_revision, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, app.ID, app.Name, app.Description, string(app.Mode), app.Image, string(app.PullPolicy), app.ComposeYAML, app.ServiceName, app.InternalPort, app.Domain, app.HealthPath, app.WebhookToken, string(envJSON), app.Status, app.CurrentRevision, app.PrevRevision, app.CreatedAt, app.UpdatedAt)
	return err
}

func (s *Store) UpdateApp(app *App) error {
	app.UpdatedAt = time.Now().UTC()
	envJSON, err := json.Marshal(app.Env)
	if err != nil {
		return err
	}
	if app.Env == nil {
		envJSON = []byte("{}")
	}
	app.PullPolicy = NormalizePullPolicy(app.PullPolicy)
	res, err := s.db.Exec(`
		UPDATE apps
		SET description=?, mode=?, image=?, pull_policy=?, compose_yaml=?, service_name=?, internal_port=?, domain=?, health_path=?, webhook_token=?, env_json=?, status=?, current_revision=?, prev_revision=?, updated_at=?
		WHERE id=?
	`, app.Description, string(app.Mode), app.Image, string(app.PullPolicy), app.ComposeYAML, app.ServiceName, app.InternalPort, app.Domain, app.HealthPath, app.WebhookToken, string(envJSON), app.Status, app.CurrentRevision, app.PrevRevision, app.UpdatedAt, app.ID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) UpdateAppStatus(id, status string) error {
	_, err := s.db.Exec(`UPDATE apps SET status=?, updated_at=? WHERE id=?`, status, time.Now().UTC(), id)
	return err
}

func (s *Store) DeleteApp(id string) error {
	res, err := s.db.Exec(`DELETE FROM apps WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetAppByName(name string) (*App, error) {
	row := s.db.QueryRow(`
		SELECT id, name, description, mode, image, pull_policy, compose_yaml, service_name, internal_port, domain, health_path, webhook_token, env_json, status, current_revision, prev_revision, created_at, updated_at
		FROM apps WHERE name=?
	`, name)
	return scanApp(row)
}

func (s *Store) GetAppByID(id string) (*App, error) {
	row := s.db.QueryRow(`
		SELECT id, name, description, mode, image, pull_policy, compose_yaml, service_name, internal_port, domain, health_path, webhook_token, env_json, status, current_revision, prev_revision, created_at, updated_at
		FROM apps WHERE id=?
	`, id)
	return scanApp(row)
}

func (s *Store) ListApps() ([]App, error) {
	rows, err := s.db.Query(`
		SELECT id, name, description, mode, image, pull_policy, compose_yaml, service_name, internal_port, domain, health_path, webhook_token, env_json, status, current_revision, prev_revision, created_at, updated_at
		FROM apps ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	apps := make([]App, 0)
	for rows.Next() {
		a, err := scanApp(rows)
		if err != nil {
			return nil, err
		}
		apps = append(apps, *a)
	}
	return apps, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanApp(sc scanner) (*App, error) {
	var a App
	var mode, pullPolicy, envJSON string
	err := sc.Scan(&a.ID, &a.Name, &a.Description, &mode, &a.Image, &pullPolicy, &a.ComposeYAML, &a.ServiceName, &a.InternalPort, &a.Domain, &a.HealthPath, &a.WebhookToken, &envJSON, &a.Status, &a.CurrentRevision, &a.PrevRevision, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.Mode = DeployMode(mode)
	a.PullPolicy = NormalizePullPolicy(PullPolicy(pullPolicy))
	a.Env = map[string]string{}
	if envJSON != "" {
		_ = json.Unmarshal([]byte(envJSON), &a.Env)
	}
	return &a, nil
}

func (s *Store) CreateRevision(rev *Revision) error {
	if rev.CreatedAt.IsZero() {
		rev.CreatedAt = time.Now().UTC()
	}
	res, err := s.db.Exec(`
		INSERT INTO revisions (app_id, version, mode, image, compose_yaml, status, message, actor, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rev.AppID, rev.Version, string(rev.Mode), rev.Image, rev.ComposeYAML, rev.Status, rev.Message, rev.Actor, rev.CreatedAt)
	if err != nil {
		return err
	}
	rev.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) UpdateRevisionStatus(id int64, status, message string) error {
	_, err := s.db.Exec(`UPDATE revisions SET status=?, message=? WHERE id=?`, status, message, id)
	return err
}

func (s *Store) GetRevision(appID string, version int) (*Revision, error) {
	var r Revision
	var mode string
	err := s.db.QueryRow(`
		SELECT id, app_id, version, mode, image, compose_yaml, status, message, actor, created_at
		FROM revisions WHERE app_id=? AND version=?
	`, appID, version).Scan(&r.ID, &r.AppID, &r.Version, &mode, &r.Image, &r.ComposeYAML, &r.Status, &r.Message, &r.Actor, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.Mode = DeployMode(mode)
	return &r, nil
}

func (s *Store) ListRevisions(appID string, limit int) ([]Revision, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`
		SELECT id, app_id, version, mode, image, compose_yaml, status, message, actor, created_at
		FROM revisions WHERE app_id=? ORDER BY version DESC LIMIT ?
	`, appID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	revs := make([]Revision, 0)
	for rows.Next() {
		var r Revision
		var mode string
		if err := rows.Scan(&r.ID, &r.AppID, &r.Version, &mode, &r.Image, &r.ComposeYAML, &r.Status, &r.Message, &r.Actor, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Mode = DeployMode(mode)
		revs = append(revs, r)
	}
	return revs, rows.Err()
}
