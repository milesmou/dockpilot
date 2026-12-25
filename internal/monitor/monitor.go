package monitor

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"dockpilot/internal/alert"
	"dockpilot/internal/config"
	"dockpilot/internal/service"
	"dockpilot/internal/store"
)

type Monitor struct {
	cfg      *config.Config
	orch     *service.Orchestrator
	notifier *alert.Notifier

	mu           sync.Mutex
	failCount    map[string]int
	lastTLSCheck time.Time
}

func New(cfg *config.Config, orch *service.Orchestrator, notifier *alert.Notifier) *Monitor {
	return &Monitor{
		cfg:       cfg,
		orch:      orch,
		notifier:  notifier,
		failCount: make(map[string]int),
	}
}

func (m *Monitor) Run(ctx context.Context) {
	interval := m.cfg.MonitorInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.tick(ctx)
		}
	}
}

func (m *Monitor) tick(ctx context.Context) {
	settings := m.notifier.Settings()
	apps, err := m.orch.Store().ListApps()
	if err != nil {
		return
	}

	checkTLS := time.Since(m.lastTLSCheck) >= time.Hour
	if checkTLS {
		m.lastTLSCheck = time.Now()
	}

	seenTLS := make(map[string]bool)
	for _, app := range apps {
		if app.Status == "stopped" || app.Status == "deploying" {
			continue
		}
		m.checkApp(ctx, &app)
		if checkTLS && app.Domain != "" && !seenTLS[app.Domain] {
			seenTLS[app.Domain] = true
			m.checkTLSDomain(ctx, app.Domain, "app "+app.Name, settings.TLSWarnDays)
		}
	}

	if checkTLS {
		if sites, err := m.orch.Store().ListSites(); err == nil {
			for _, site := range sites {
				if !site.Enabled || !site.AutoHTTPS || site.Domain == "" || seenTLS[site.Domain] {
					continue
				}
				seenTLS[site.Domain] = true
				m.checkTLSDomain(ctx, site.Domain, "site "+site.Name, settings.TLSWarnDays)
			}
		}
	}

	m.checkHost(ctx, settings)
}

func (m *Monitor) checkApp(ctx context.Context, app *store.App) {
	insp, err := m.orch.Runtime().InspectApp(ctx, app)
	if err == nil && insp != nil && (insp.OOMKilled || (insp.Status != "running" && insp.LastExitCode != 0)) {
		diag, _ := m.orch.DiagnoseApp(ctx, service.Actor{Type: "system", ID: "monitor"}, app.Name)
		hint := ""
		if diag != nil && len(diag.RootCauseHints) > 0 {
			hint = "\n**自动诊断**：" + strings.Join(diag.RootCauseHints, "；")
		}
		_ = m.orch.Store().UpdateAppStatus(app.ID, "error")
		body := fmt.Sprintf("**应用**：`%s`\n**域名**：`https://%s`\n**状态**：`%s` (exit=%d, oom=%t)%s",
			app.Name, app.Domain, insp.Status, insp.LastExitCode, insp.OOMKilled, hint)
		m.notifier.Notify(ctx, "crash:"+app.Name, "critical", "crash", app.Name, fmt.Sprintf("[容器异常退出] %s", app.Name), body)
		return
	}
	m.notifier.NotifyResolved(ctx, "crash:"+app.Name, "crash", app.Name, fmt.Sprintf("[已恢复] 容器 %s 恢复运行", app.Name), fmt.Sprintf("应用 `%s` 已恢复正常运行。", app.Name))

	probe := m.orch.Runtime().ProbeHealth(ctx, app)
	m.mu.Lock()
	if !probe.OK {
		m.failCount[app.Name]++
		fails := m.failCount[app.Name]
		m.mu.Unlock()
		if fails >= 3 {
			_ = m.orch.Store().UpdateAppStatus(app.ID, "unhealthy")
			body := fmt.Sprintf("**应用**：`%s`\n**探活地址**：`%s`\n**连续失败**：%d 次\n**错误**：`%s`",
				app.Name, probe.TargetURL, fails, probe.Error)
			m.notifier.Notify(ctx, "health:"+app.Name, "critical", "health", app.Name, fmt.Sprintf("[健康检查失败] %s", app.Name), body)
		}
		return
	}
	wasFailing := m.failCount[app.Name] >= 3
	m.failCount[app.Name] = 0
	m.mu.Unlock()

	if wasFailing || app.Status == "unhealthy" {
		_ = m.orch.Store().UpdateAppStatus(app.ID, "running")
		m.notifier.NotifyResolved(ctx, "health:"+app.Name, "health", app.Name, fmt.Sprintf("[已恢复] %s 健康检查通过", app.Name),
			fmt.Sprintf("应用 `%s` 健康检查已恢复正常（HTTP %d，延迟 %dms）。", app.Name, probe.StatusCode, probe.LatencyMs))
	}
}

func (m *Monitor) checkTLSDomain(ctx context.Context, domain, label string, warnDays int) {
	if warnDays <= 0 {
		warnDays = 14
	}
	st := service.CheckTLSCert(ctx, domain, m.orch.Runtime().Mode())
	key := "tls:" + domain
	if !st.Valid {
		body := fmt.Sprintf("**域名**：`%s` (%s)\n**异常**：`%s`\n请检查泛解析 DNS 与 Caddy 日志。", domain, label, st.Error)
		m.notifier.Notify(ctx, key, "warning", "tls", domain, fmt.Sprintf("[HTTPS 证书异常] %s", domain), body)
		return
	}
	if st.DaysRemaining < warnDays {
		body := fmt.Sprintf("**域名**：`%s` (%s)\n**剩余天数**：%d 天 (到期 %s)\n请检查 Caddy 自动续期状态。", domain, label, st.DaysRemaining, st.NotAfter)
		m.notifier.Notify(ctx, key, "warning", "tls", domain, fmt.Sprintf("[HTTPS 证书即将过期] %s", domain), body)
		return
	}
	m.notifier.NotifyResolved(ctx, key, "tls", domain, fmt.Sprintf("[已恢复] %s HTTPS 证书有效", domain),
		fmt.Sprintf("域名 `%s` 证书正常，剩余 %d 天。", domain, st.DaysRemaining))
}

func (m *Monitor) checkHost(ctx context.Context, settings store.AlertSettings) {
	host := service.CollectHostMetrics(m.cfg.DataDir, m.orch.Runtime().Mode())
	if settings.DiskThreshold > 0 && host.DiskUsedPct >= settings.DiskThreshold {
		body := fmt.Sprintf("**主机**：`%s`\n**磁盘使用率**：**%.1f%%** (%.1f GB / %.1f GB)\n建议及时执行 `docker image prune` 清理构建缓存。",
			host.Hostname, host.DiskUsedPct, host.DiskUsedGB, host.DiskTotalGB)
		m.notifier.Notify(ctx, "host:disk", "critical", "host", host.Hostname, fmt.Sprintf("[磁盘告警] %.1f%%", host.DiskUsedPct), body)
	} else {
		m.notifier.NotifyResolved(ctx, "host:disk", "host", host.Hostname, "[已恢复] 主机磁盘水位恢复正常",
			fmt.Sprintf("当前磁盘使用率 %.1f%%。", host.DiskUsedPct))
	}

	if settings.MemThreshold > 0 && host.MemUsedPct >= settings.MemThreshold {
		body := fmt.Sprintf("**主机**：`%s`\n**内存使用率**：**%.1f%%** (%d MB / %d MB)\n容器存在 OOM 风险。",
			host.Hostname, host.MemUsedPct, host.MemUsedMB, host.MemTotalMB)
		m.notifier.Notify(ctx, "host:mem", "warning", "host", host.Hostname, fmt.Sprintf("[内存告警] %.1f%%", host.MemUsedPct), body)
	} else {
		m.notifier.NotifyResolved(ctx, "host:mem", "host", host.Hostname, "[已恢复] 主机内存水位恢复正常",
			fmt.Sprintf("当前内存使用率 %.1f%%。", host.MemUsedPct))
	}
}
