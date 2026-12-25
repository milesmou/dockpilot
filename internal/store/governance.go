package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

func (s *Store) CreateApproval(a *Approval) error {
	if a.CreatedAt.IsZero() {
		a.CreatedAt = time.Now().UTC()
	}
	if a.Status == "" {
		a.Status = "pending"
	}
	_, err := s.db.Exec(`
		INSERT INTO approvals (id, action, target_app, payload_json, reason, requested_by, status, decision_by, result_message, created_at, decided_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, a.ID, a.Action, a.TargetApp, a.PayloadJSON, a.Reason, a.RequestedBy, a.Status, a.DecisionBy, a.ResultMessage, a.CreatedAt, a.DecidedAt)
	return err
}

func (s *Store) GetApproval(id string) (*Approval, error) {
	var a Approval
	var decidedAt sql.NullTime
	err := s.db.QueryRow(`
		SELECT id, action, target_app, payload_json, reason, requested_by, status, decision_by, result_message, created_at, decided_at
		FROM approvals WHERE id=?
	`, id).Scan(&a.ID, &a.Action, &a.TargetApp, &a.PayloadJSON, &a.Reason, &a.RequestedBy, &a.Status, &a.DecisionBy, &a.ResultMessage, &a.CreatedAt, &decidedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if decidedAt.Valid {
		t := decidedAt.Time
		a.DecidedAt = &t
	}
	return &a, nil
}

func (s *Store) UpdateApprovalDecision(id, status, decisionBy, resultMessage string) error {
	now := time.Now().UTC()
	res, err := s.db.Exec(`
		UPDATE approvals SET status=?, decision_by=?, result_message=?, decided_at=? WHERE id=?
	`, status, decisionBy, resultMessage, now, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ListApprovals(status string, limit int) ([]Approval, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	if status != "" {
		rows, err = s.db.Query(`
			SELECT id, action, target_app, payload_json, reason, requested_by, status, decision_by, result_message, created_at, decided_at
			FROM approvals WHERE status=? ORDER BY created_at DESC LIMIT ?
		`, status, limit)
	} else {
		rows, err = s.db.Query(`
			SELECT id, action, target_app, payload_json, reason, requested_by, status, decision_by, result_message, created_at, decided_at
			FROM approvals ORDER BY created_at DESC LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]Approval, 0)
	for rows.Next() {
		var a Approval
		var decidedAt sql.NullTime
		if err := rows.Scan(&a.ID, &a.Action, &a.TargetApp, &a.PayloadJSON, &a.Reason, &a.RequestedBy, &a.Status, &a.DecisionBy, &a.ResultMessage, &a.CreatedAt, &decidedAt); err != nil {
			return nil, err
		}
		if decidedAt.Valid {
			t := decidedAt.Time
			a.DecidedAt = &t
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

func (s *Store) AppendAuditLog(l *AuditLog) error {
	if l.CreatedAt.IsZero() {
		l.CreatedAt = time.Now().UTC()
	}
	res, err := s.db.Exec(`
		INSERT INTO audit_logs (actor_type, actor_id, action, target, risk_level, params_json, status, summary, duration_ms, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, l.ActorType, l.ActorID, l.Action, l.Target, l.RiskLevel, l.ParamsJSON, l.Status, l.Summary, l.DurationMs, l.CreatedAt)
	if err != nil {
		return err
	}
	l.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) ListAuditLogs(limit int) ([]AuditLog, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`
		SELECT id, actor_type, actor_id, action, target, risk_level, params_json, status, summary, duration_ms, created_at
		FROM audit_logs ORDER BY id DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]AuditLog, 0)
	for rows.Next() {
		var l AuditLog
		if err := rows.Scan(&l.ID, &l.ActorType, &l.ActorID, &l.Action, &l.Target, &l.RiskLevel, &l.ParamsJSON, &l.Status, &l.Summary, &l.DurationMs, &l.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, l)
	}
	return list, rows.Err()
}

func (s *Store) AppendAlertEvent(e *AlertEvent) error {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	delivered := 0
	if e.Delivered {
		delivered = 1
	}
	res, err := s.db.Exec(`
		INSERT INTO alert_events (dedup_key, severity, category, target, title, message, delivered, delivery_err, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, e.DedupKey, e.Severity, e.Category, e.Target, e.Title, e.Message, delivered, e.DeliveryErr, e.CreatedAt)
	if err != nil {
		return err
	}
	e.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) ListAlertEvents(limit int) ([]AlertEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`
		SELECT id, dedup_key, severity, category, target, title, message, delivered, delivery_err, created_at
		FROM alert_events ORDER BY id DESC LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]AlertEvent, 0)
	for rows.Next() {
		var e AlertEvent
		var delivered int
		if err := rows.Scan(&e.ID, &e.DedupKey, &e.Severity, &e.Category, &e.Target, &e.Title, &e.Message, &delivered, &e.DeliveryErr, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.Delivered = delivered == 1
		list = append(list, e)
	}
	return list, rows.Err()
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) GetSetting(key string) (string, bool) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if err != nil {
		return "", false
	}
	return v, true
}

func (s *Store) GetAlertSettings(defaults AlertSettings) AlertSettings {
	res := defaults
	if v, ok := s.GetSetting("feishu_webhook"); ok {
		res.FeishuWebhook = v
	}
	if v, ok := s.GetSetting("feishu_secret"); ok {
		res.FeishuSecret = v
	}
	if v, ok := s.GetSetting("base_domain"); ok && v != "" {
		res.BaseDomain = v
	}
	if v, ok := s.GetSetting("disk_threshold"); ok {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			res.DiskThreshold = f
		}
	}
	if v, ok := s.GetSetting("mem_threshold"); ok {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			res.MemThreshold = f
		}
	}
	if v, ok := s.GetSetting("tls_warn_days"); ok {
		if n, err := strconv.Atoi(v); err == nil {
			res.TLSWarnDays = n
		}
	}
	if v, ok := s.GetSetting("cooldown_minutes"); ok {
		if n, err := strconv.Atoi(v); err == nil {
			res.CooldownMinutes = n
		}
	}
	if v, ok := s.GetSetting("image_mirrors"); ok {
		var list []string
		if json.Unmarshal([]byte(v), &list) == nil {
			res.ImageMirrors = list
		}
	}
	if v, ok := s.GetSetting("ghcr_mirror"); ok {
		res.GHCRMirror = v
	}
	if res.CooldownMinutes <= 0 {
		res.CooldownMinutes = 10
	}
	return res
}

func (s *Store) SaveAlertSettings(cfg AlertSettings) error {
	mirrorsJSON, _ := json.Marshal(cfg.ImageMirrors)
	if cfg.ImageMirrors == nil {
		mirrorsJSON = []byte("[]")
	}
	pairs := map[string]string{
		"feishu_webhook":   cfg.FeishuWebhook,
		"feishu_secret":    cfg.FeishuSecret,
		"base_domain":      cfg.BaseDomain,
		"disk_threshold":   strconv.FormatFloat(cfg.DiskThreshold, 'f', 1, 64),
		"mem_threshold":    strconv.FormatFloat(cfg.MemThreshold, 'f', 1, 64),
		"tls_warn_days":    strconv.Itoa(cfg.TLSWarnDays),
		"cooldown_minutes": strconv.Itoa(cfg.CooldownMinutes),
		"image_mirrors":    string(mirrorsJSON),
		"ghcr_mirror":      cfg.GHCRMirror,
	}
	for k, v := range pairs {
		if err := s.SetSetting(k, v); err != nil {
			return err
		}
	}
	return nil
}
