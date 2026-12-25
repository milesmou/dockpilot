package service

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"dockpilot/internal/caddy"
	"dockpilot/internal/runtime"
	"dockpilot/internal/store"
)

type DiagnosisReport struct {
	AppName        string                    `json:"app_name"`
	Mode           store.DeployMode          `json:"mode"`
	Domain         string                    `json:"domain"`
	CurrentRev     int                       `json:"current_revision"`
	RuntimeState   *runtime.AppRuntimeState  `json:"runtime_state"`
	InternalHealth runtime.HealthProbeResult `json:"internal_health"`
	TLSStatus      TLSCertStatus             `json:"tls_status"`
	CaddyErrors    []caddy.AccessError       `json:"caddy_recent_errors,omitempty"`
	ErrorLogLines  []string                  `json:"recent_error_logs,omitempty"`
	HostPressure   HostMetrics               `json:"host_metrics"`
	RootCauseHints []string                  `json:"root_cause_hints"`
	DiagnosedAt    string                    `json:"diagnosed_at"`
}

var errorLineRe = regexp.MustCompile(`(?i)(error|fatal|panic|exception|traceback|oom|killed|refused|timeout|unhealthy|502|503|500|warn)`)

func (o *Orchestrator) DiagnoseApp(ctx context.Context, actor Actor, appName string) (*DiagnosisReport, error) {
	start := time.Now()
	app, err := o.store.GetAppByName(appName)
	if err != nil {
		return nil, err
	}

	rtState, inspErr := o.rt.InspectApp(ctx, app)
	if inspErr != nil {
		rtState = &runtime.AppRuntimeState{Status: "error"}
	}

	health := o.rt.ProbeHealth(ctx, app)
	tlsStatus := CheckTLSCert(ctx, app.Domain, o.rt.Mode())
	caddyErrors := o.caddy.ReadRecentErrors(app.Domain, 10)
	host := CollectHostMetrics(o.cfg.DataDir, o.rt.Mode())

	rawLogs, _ := o.rt.GetLogs(ctx, app, 120)
	maskedLogs := store.RedactText(rawLogs, app.Env)
	errLines := extractErrorLines(maskedLogs, 25)

	hints := buildRootCauseHints(app, rtState, health, tlsStatus, caddyErrors, host, errLines)

	report := &DiagnosisReport{
		AppName:        app.Name,
		Mode:           app.Mode,
		Domain:         app.Domain,
		CurrentRev:     app.CurrentRevision,
		RuntimeState:   rtState,
		InternalHealth: health,
		TLSStatus:      tlsStatus,
		CaddyErrors:    caddyErrors,
		ErrorLogLines:  errLines,
		HostPressure:   host,
		RootCauseHints: hints,
		DiagnosedAt:    time.Now().UTC().Format(time.RFC3339),
	}

	o.audit(actor, "diagnose_app", app.Name, "L0", map[string]any{"name": app.Name}, "ok", strings.Join(hints, "; "), time.Since(start))
	return report, nil
}

func extractErrorLines(logs string, maxLines int) []string {
	if logs == "" {
		return nil
	}
	seen := make(map[string]bool)
	out := make([]string, 0, maxLines)
	lines := strings.Split(logs, "\n")
	for i := len(lines) - 1; i >= 0 && len(out) < maxLines; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if errorLineRe.MatchString(line) && !seen[line] {
			seen[line] = true
			out = append(out, line)
		}
	}
	// Reverse back to chronological order
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	return out
}

func buildRootCauseHints(
	app *store.App,
	rtState *runtime.AppRuntimeState,
	health runtime.HealthProbeResult,
	tlsStatus TLSCertStatus,
	caddyErrors []caddy.AccessError,
	host HostMetrics,
	errLines []string,
) []string {
	var hints []string

	if rtState == nil || rtState.Status == "missing" {
		hints = append(hints, "No running Docker container found for this app; trigger deploy_app or check if container was removed externally.")
	} else {
		if rtState.OOMKilled {
			hints = append(hints, "Container was OOMKilled (exit 137): memory exhausted; increase memory limit or inspect memory leak.")
		}
		if rtState.Status != "running" && rtState.LastExitCode != 0 {
			hints = append(hints, fmt.Sprintf("Container exited with code %d; inspect recent_error_logs for startup crash or missing env var.", rtState.LastExitCode))
		}
		if rtState.RestartCount >= 3 {
			hints = append(hints, fmt.Sprintf("Container crash-looping (restarts=%d).", rtState.RestartCount))
		}
	}

	if !health.OK {
		hints = append(hints, fmt.Sprintf("Internal health probe (%s) failed: %s. Verify internal_port=%d and process listen address (0.0.0.0).", app.HealthPath, health.Error, app.InternalPort))
	} else if len(caddyErrors) > 0 {
		hints = append(hints, fmt.Sprintf("Container internal health is OK, but Caddy logged %d recent 5xx/slow responses for %s; check upstream timeout or application-level 500 errors.", len(caddyErrors), app.Domain))
	}

	if app.Domain != "" {
		if !tlsStatus.Valid {
			hints = append(hints, fmt.Sprintf("HTTPS/TLS check failed for %s: %s. Verify wildcard DNS record points to this server and ports 80/443 are open.", app.Domain, tlsStatus.Error))
		} else if tlsStatus.DaysRemaining < 14 {
			hints = append(hints, fmt.Sprintf("TLS certificate for %s expires in %d days; check Caddy ACME renewal logs.", app.Domain, tlsStatus.DaysRemaining))
		}
	}

	if host.DiskUsedPct >= 85 {
		hints = append(hints, fmt.Sprintf("Host disk usage critical (%.1f%%); prune unused Docker images/build cache immediately.", host.DiskUsedPct))
	}
	if host.MemUsedPct >= 90 {
		hints = append(hints, fmt.Sprintf("Host memory usage critical (%.1f%%); containers risk OOMKill.", host.MemUsedPct))
	}

	for _, line := range errLines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "connection refused") {
			hints = append(hints, "Logs show 'connection refused': check downstream DB/Redis service connectivity or internal network.")
			break
		}
	}

	if len(hints) == 0 {
		hints = append(hints, "All checks passed: container running, internal health OK, TLS valid, host resources healthy.")
	}
	return hints
}
