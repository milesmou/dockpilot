package alert

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"dockpilot/internal/store"
)

type Notifier struct {
	store    *store.Store
	defaults store.AlertSettings
	http     *http.Client

	mu        sync.Mutex
	lastSent  map[string]time.Time
	activeKey map[string]bool
}

func NewNotifier(st *store.Store, defaults store.AlertSettings) *Notifier {
	return &Notifier{
		store:     st,
		defaults:  defaults,
		http:      &http.Client{Timeout: 8 * time.Second},
		lastSent:  make(map[string]time.Time),
		activeKey: make(map[string]bool),
	}
}

func (n *Notifier) Settings() store.AlertSettings {
	return n.store.GetAlertSettings(n.defaults)
}

func (n *Notifier) UpdateSettings(cfg store.AlertSettings) error {
	return n.store.SaveAlertSettings(cfg)
}

// GenFeishuSign computes the Feishu custom bot HMAC-SHA256 signature.
func GenFeishuSign(secret string, timestamp int64) string {
	stringToSign := fmt.Sprintf("%d\n%s", timestamp, secret)
	mac := hmac.New(sha256.New, []byte(stringToSign))
	_, _ = mac.Write([]byte{})
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// Notify fires an alert card with cooldown deduplication per dedupKey.
func (n *Notifier) Notify(ctx context.Context, dedupKey, severity, category, target, title, markdownBody string) {
	cfg := n.Settings()
	cooldown := time.Duration(cfg.CooldownMinutes) * time.Minute
	if cooldown <= 0 {
		cooldown = 10 * time.Minute
	}

	n.mu.Lock()
	if dedupKey != "" {
		if last, ok := n.lastSent[dedupKey]; ok && time.Since(last) < cooldown {
			n.mu.Unlock()
			return
		}
		n.lastSent[dedupKey] = time.Now()
		n.activeKey[dedupKey] = true
	}
	n.mu.Unlock()

	template := "blue"
	switch severity {
	case "critical":
		template = "red"
	case "warning":
		template = "orange"
	case "resolved":
		template = "green"
	}

	err := n.sendFeishuCard(ctx, cfg.FeishuWebhook, cfg.FeishuSecret, template, title, markdownBody, "")
	evt := &store.AlertEvent{
		DedupKey:  dedupKey,
		Severity:  severity,
		Category:  category,
		Target:    target,
		Title:     title,
		Message:   markdownBody,
		Delivered: err == nil && strings.TrimSpace(cfg.FeishuWebhook) != "",
	}
	if err != nil {
		evt.DeliveryErr = err.Error()
	} else if strings.TrimSpace(cfg.FeishuWebhook) == "" {
		evt.DeliveryErr = "feishu webhook not configured"
	}
	_ = n.store.AppendAlertEvent(evt)
}

// NotifyResolved clears an active dedupKey and sends a green recovery card if it was firing.
func (n *Notifier) NotifyResolved(ctx context.Context, dedupKey, category, target, title, markdownBody string) {
	n.mu.Lock()
	wasActive := n.activeKey[dedupKey]
	delete(n.activeKey, dedupKey)
	delete(n.lastSent, dedupKey)
	n.mu.Unlock()

	if !wasActive {
		return
	}

	cfg := n.Settings()
	err := n.sendFeishuCard(ctx, cfg.FeishuWebhook, cfg.FeishuSecret, "green", title, markdownBody, "")
	evt := &store.AlertEvent{
		DedupKey:  dedupKey,
		Severity:  "resolved",
		Category:  category,
		Target:    target,
		Title:     title,
		Message:   markdownBody,
		Delivered: err == nil && strings.TrimSpace(cfg.FeishuWebhook) != "",
	}
	if err != nil {
		evt.DeliveryErr = err.Error()
	}
	_ = n.store.AppendAlertEvent(evt)
}

// NotifyApproval sends an immediate orange card requesting human confirmation for an L2 action.
func (n *Notifier) NotifyApproval(ctx context.Context, approval *store.Approval, publicURL string) {
	cfg := n.Settings()
	title := fmt.Sprintf("[待审批 L2] %s -> %s", approval.Action, approval.TargetApp)
	body := fmt.Sprintf(
		"**申请方**：`%s`\n**动作**：`%s`\n**目标应用**：`%s`\n**原因**：%s\n**审批单号**：`%s`\n\n请登录 DockPilot 面板确认批准或拒绝。",
		approval.RequestedBy, approval.Action, approval.TargetApp, approval.Reason, approval.ID,
	)
	btnURL := ""
	if strings.TrimSpace(publicURL) != "" {
		btnURL = strings.TrimRight(publicURL, "/") + "/?tab=approvals"
	}
	err := n.sendFeishuCard(ctx, cfg.FeishuWebhook, cfg.FeishuSecret, "orange", title, body, btnURL)
	evt := &store.AlertEvent{
		DedupKey:  "approval:" + approval.ID,
		Severity:  "warning",
		Category:  "approval",
		Target:    approval.TargetApp,
		Title:     title,
		Message:   body,
		Delivered: err == nil && strings.TrimSpace(cfg.FeishuWebhook) != "",
	}
	if err != nil {
		evt.DeliveryErr = err.Error()
	} else if strings.TrimSpace(cfg.FeishuWebhook) == "" {
		evt.DeliveryErr = "feishu webhook not configured"
	}
	_ = n.store.AppendAlertEvent(evt)
}

// SendTest sends an immediate test Feishu interactive card and returns any delivery error.
func (n *Notifier) SendTest(ctx context.Context) error {
	cfg := n.Settings()
	if strings.TrimSpace(cfg.FeishuWebhook) == "" {
		return fmt.Errorf("feishu webhook URL is not configured")
	}
	title := "[DockPilot 测试] 飞书告警通道连接正常"
	body := fmt.Sprintf(
		"**时间**：%s\n**基础域名**：`*.%s`\n**告警阈值**：磁盘 > %.0f%% / 内存 > %.0f%% / 证书 < %d 天",
		time.Now().Format("2006-01-02 15:04:05"), cfg.BaseDomain, cfg.DiskThreshold, cfg.MemThreshold, cfg.TLSWarnDays,
	)
	err := n.sendFeishuCard(ctx, cfg.FeishuWebhook, cfg.FeishuSecret, "blue", title, body, "")
	evt := &store.AlertEvent{
		DedupKey:  "test",
		Severity:  "info",
		Category:  "test",
		Target:    "feishu",
		Title:     title,
		Message:   body,
		Delivered: err == nil,
	}
	if err != nil {
		evt.DeliveryErr = err.Error()
	}
	_ = n.store.AppendAlertEvent(evt)
	return err
}

func (n *Notifier) sendFeishuCard(ctx context.Context, webhookURL, secret, template, title, markdownBody, actionURL string) error {
	webhookURL = strings.TrimSpace(webhookURL)
	if webhookURL == "" {
		return nil
	}

	elements := []any{
		map[string]any{
			"tag": "div",
			"text": map[string]any{
				"tag":     "lark_md",
				"content": markdownBody,
			},
		},
	}
	if actionURL != "" {
		elements = append(elements, map[string]any{
			"tag": "action",
			"actions": []any{
				map[string]any{
					"tag": "button",
					"text": map[string]any{
						"tag":     "plain_text",
						"content": "前往 DockPilot 处理",
					},
					"type": "primary",
					"url":  actionURL,
				},
			},
		})
	}
	elements = append(elements, map[string]any{
		"tag": "note",
		"elements": []any{
			map[string]any{
				"tag":     "plain_text",
				"content": "DockPilot • " + time.Now().Format("2006-01-02 15:04:05"),
			},
		},
	})

	payload := map[string]any{
		"msg_type": "interactive",
		"card": map[string]any{
			"config": map[string]any{
				"wide_screen_mode": true,
			},
			"header": map[string]any{
				"template": template,
				"title": map[string]any{
					"tag":     "plain_text",
					"content": title,
				},
			},
			"elements": elements,
		},
	}

	if strings.TrimSpace(secret) != "" {
		ts := time.Now().Unix()
		payload["timestamp"] = strconv.FormatInt(ts, 10)
		payload["sign"] = GenFeishuSign(secret, ts)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("feishu HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var feishuResp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if json.Unmarshal(respBody, &feishuResp) == nil && feishuResp.Code != 0 {
		return fmt.Errorf("feishu error %d: %s", feishuResp.Code, feishuResp.Msg)
	}
	return nil
}
