package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

func (s *Store) CreateSite(site *Site) error {
	now := time.Now().UTC()
	if site.CreatedAt.IsZero() {
		site.CreatedAt = now
	}
	site.UpdatedAt = now

	aliasesJSON, err := json.Marshal(site.Aliases)
	if err != nil {
		return err
	}
	if site.Aliases == nil {
		aliasesJSON = []byte("[]")
	}
	headersJSON, err := json.Marshal(site.CustomHeaders)
	if err != nil {
		return err
	}
	if site.CustomHeaders == nil {
		headersJSON = []byte("{}")
	}

	_, err = s.db.Exec(`
		INSERT INTO sites (
			id, name, description, type, domain, aliases_json, app_name, upstream, health_path,
			root_dir, redirect_url, redirect_code, auto_https, enable_gzip, spa_fallback,
			cors_enabled, max_body_mb, basic_auth_user, basic_auth_hash, custom_headers_json,
			extra_caddy, enabled, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		site.ID, site.Name, site.Description, string(site.Type), site.Domain, string(aliasesJSON),
		site.AppName, site.Upstream, site.HealthPath, site.RootDir, site.RedirectURL, site.RedirectCode,
		boolToInt(site.AutoHTTPS), boolToInt(site.EnableGzip), boolToInt(site.SPAFallback),
		boolToInt(site.CORSEnabled), site.MaxBodyMB, site.BasicAuthUser, site.BasicAuthHash,
		string(headersJSON), site.ExtraCaddy, boolToInt(site.Enabled), site.CreatedAt, site.UpdatedAt,
	)
	return err
}

func (s *Store) UpdateSite(site *Site) error {
	site.UpdatedAt = time.Now().UTC()

	aliasesJSON, err := json.Marshal(site.Aliases)
	if err != nil {
		return err
	}
	if site.Aliases == nil {
		aliasesJSON = []byte("[]")
	}
	headersJSON, err := json.Marshal(site.CustomHeaders)
	if err != nil {
		return err
	}
	if site.CustomHeaders == nil {
		headersJSON = []byte("{}")
	}

	res, err := s.db.Exec(`
		UPDATE sites
		SET description=?, type=?, domain=?, aliases_json=?, app_name=?, upstream=?, health_path=?,
		    root_dir=?, redirect_url=?, redirect_code=?, auto_https=?, enable_gzip=?, spa_fallback=?,
		    cors_enabled=?, max_body_mb=?, basic_auth_user=?, basic_auth_hash=?, custom_headers_json=?,
		    extra_caddy=?, enabled=?, updated_at=?
		WHERE id=?
	`,
		site.Description, string(site.Type), site.Domain, string(aliasesJSON), site.AppName,
		site.Upstream, site.HealthPath, site.RootDir, site.RedirectURL, site.RedirectCode,
		boolToInt(site.AutoHTTPS), boolToInt(site.EnableGzip), boolToInt(site.SPAFallback),
		boolToInt(site.CORSEnabled), site.MaxBodyMB, site.BasicAuthUser, site.BasicAuthHash,
		string(headersJSON), site.ExtraCaddy, boolToInt(site.Enabled), site.UpdatedAt, site.ID,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteSite(id string) error {
	res, err := s.db.Exec(`DELETE FROM sites WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) GetSiteByName(name string) (*Site, error) {
	row := s.db.QueryRow(`
		SELECT id, name, description, type, domain, aliases_json, app_name, upstream, health_path,
		       root_dir, redirect_url, redirect_code, auto_https, enable_gzip, spa_fallback,
		       cors_enabled, max_body_mb, basic_auth_user, basic_auth_hash, custom_headers_json,
		       extra_caddy, enabled, created_at, updated_at
		FROM sites WHERE name=?
	`, name)
	return scanSite(row)
}

func (s *Store) ListSites() ([]Site, error) {
	rows, err := s.db.Query(`
		SELECT id, name, description, type, domain, aliases_json, app_name, upstream, health_path,
		       root_dir, redirect_url, redirect_code, auto_https, enable_gzip, spa_fallback,
		       cors_enabled, max_body_mb, basic_auth_user, basic_auth_hash, custom_headers_json,
		       extra_caddy, enabled, created_at, updated_at
		FROM sites ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	sites := make([]Site, 0)
	for rows.Next() {
		st, err := scanSite(rows)
		if err != nil {
			return nil, err
		}
		sites = append(sites, *st)
	}
	return sites, rows.Err()
}

func (s *Store) ListSitesByAppName(appName string) ([]Site, error) {
	rows, err := s.db.Query(`
		SELECT id, name, description, type, domain, aliases_json, app_name, upstream, health_path,
		       root_dir, redirect_url, redirect_code, auto_https, enable_gzip, spa_fallback,
		       cors_enabled, max_body_mb, basic_auth_user, basic_auth_hash, custom_headers_json,
		       extra_caddy, enabled, created_at, updated_at
		FROM sites WHERE app_name=? ORDER BY created_at ASC
	`, appName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	sites := make([]Site, 0)
	for rows.Next() {
		st, err := scanSite(rows)
		if err != nil {
			return nil, err
		}
		sites = append(sites, *st)
	}
	return sites, rows.Err()
}

func scanSite(sc scanner) (*Site, error) {
	var st Site
	var typ, aliasesJSON, headersJSON string
	var autoHTTPS, enableGzip, spaFallback, corsEnabled, enabled int
	err := sc.Scan(
		&st.ID, &st.Name, &st.Description, &typ, &st.Domain, &aliasesJSON, &st.AppName,
		&st.Upstream, &st.HealthPath, &st.RootDir, &st.RedirectURL, &st.RedirectCode,
		&autoHTTPS, &enableGzip, &spaFallback, &corsEnabled, &st.MaxBodyMB,
		&st.BasicAuthUser, &st.BasicAuthHash, &headersJSON, &st.ExtraCaddy, &enabled,
		&st.CreatedAt, &st.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	st.Type = SiteType(typ)
	st.AutoHTTPS = autoHTTPS == 1
	st.EnableGzip = enableGzip == 1
	st.SPAFallback = spaFallback == 1
	st.CORSEnabled = corsEnabled == 1
	st.Enabled = enabled == 1
	st.Aliases = []string{}
	if aliasesJSON != "" {
		_ = json.Unmarshal([]byte(aliasesJSON), &st.Aliases)
	}
	st.CustomHeaders = map[string]string{}
	if headersJSON != "" {
		_ = json.Unmarshal([]byte(headersJSON), &st.CustomHeaders)
	}
	return &st, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
