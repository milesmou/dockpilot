package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"dockpilot/internal/cron"
	"dockpilot/internal/store"
)

type CreateCronJobInput struct {
	Name         string            `json:"name"`
	Description  string            `json:"description"`
	Schedule     string            `json:"schedule"` // e.g. "0 3 * * *" or "@daily" or "@every 30m"
	Type         store.CronJobType `json:"type"`     // http | docker_exec | prune_images | backup
	Payload      map[string]any    `json:"payload"`
	Enabled      *bool             `json:"enabled,omitempty"`
	NotifyOnFail *bool             `json:"notify_on_fail,omitempty"`
}

type UpdateCronJobInput struct {
	Description  *string            `json:"description,omitempty"`
	Schedule     *string            `json:"schedule,omitempty"`
	Type         *store.CronJobType `json:"type,omitempty"`
	Payload      map[string]any     `json:"payload,omitempty"`
	Enabled      *bool              `json:"enabled,omitempty"`
	NotifyOnFail *bool              `json:"notify_on_fail,omitempty"`
}

var (
	cronRunningMu sync.Mutex
	cronRunning   = make(map[string]bool)
)

func (o *Orchestrator) ListCronJobs() ([]store.CronJob, error) {
	return o.store.ListCronJobs()
}

func (o *Orchestrator) ListCronRuns(jobID string, limit int) ([]store.CronRun, error) {
	return o.store.ListCronRuns(jobID, limit)
}

func (o *Orchestrator) CreateCronJob(actor Actor, in CreateCronJobInput) (*store.CronJob, error) {
	start := time.Now()
	in.Name = strings.TrimSpace(strings.ToLower(in.Name))
	if !appNameRe.MatchString(in.Name) {
		return nil, fmt.Errorf("invalid cron job name %q: must match ^[a-z][a-z0-9-]{1,39}$", in.Name)
	}
	sched, err := cron.Parse(in.Schedule)
	if err != nil {
		return nil, err
	}
	if err := validateCronTypeAndPayload(in.Type, in.Payload); err != nil {
		return nil, err
	}
	payloadBytes, err := json.Marshal(in.Payload)
	if err != nil {
		return nil, err
	}
	if in.Payload == nil {
		payloadBytes = []byte("{}")
	}

	nextRun := sched.Next(time.Now().UTC())
	job := &store.CronJob{
		ID:           newID("cron"),
		Name:         in.Name,
		Description:  strings.TrimSpace(in.Description),
		Schedule:     strings.TrimSpace(in.Schedule),
		Type:         in.Type,
		PayloadJSON:  string(payloadBytes),
		Enabled:      boolPtrOr(in.Enabled, true),
		NotifyOnFail: boolPtrOr(in.NotifyOnFail, true),
		NextRunAt:    &nextRun,
	}
	if err := o.store.CreateCronJob(job); err != nil {
		return nil, err
	}
	o.audit(actor, "create_cron_job", job.Name, "L1", map[string]any{"schedule": job.Schedule, "type": job.Type}, "ok", "created", time.Since(start))
	return job, nil
}

func (o *Orchestrator) UpdateCronJob(actor Actor, name string, in UpdateCronJobInput) (*store.CronJob, error) {
	start := time.Now()
	job, err := o.store.GetCronJobByName(name)
	if err != nil {
		return nil, err
	}
	if in.Description != nil {
		job.Description = strings.TrimSpace(*in.Description)
	}
	if in.Schedule != nil {
		sched, err := cron.Parse(*in.Schedule)
		if err != nil {
			return nil, err
		}
		job.Schedule = strings.TrimSpace(*in.Schedule)
		nextRun := sched.Next(time.Now().UTC())
		job.NextRunAt = &nextRun
	}
	if in.Type != nil {
		job.Type = *in.Type
	}
	if in.Payload != nil {
		if err := validateCronTypeAndPayload(job.Type, in.Payload); err != nil {
			return nil, err
		}
		b, _ := json.Marshal(in.Payload)
		job.PayloadJSON = string(b)
	}
	if in.Enabled != nil {
		job.Enabled = *in.Enabled
	}
	if in.NotifyOnFail != nil {
		job.NotifyOnFail = *in.NotifyOnFail
	}
	if err := o.store.UpdateCronJob(job); err != nil {
		return nil, err
	}
	o.audit(actor, "update_cron_job", job.Name, "L1", map[string]any{"schedule": job.Schedule, "enabled": job.Enabled}, "ok", "updated", time.Since(start))
	return job, nil
}

func (o *Orchestrator) RequestDeleteCronJob(ctx context.Context, actor Actor, name, reason string) (*store.Approval, bool, error) {
	start := time.Now()
	job, err := o.store.GetCronJobByName(name)
	if err != nil {
		return nil, false, err
	}
	if reason == "" {
		reason = "requested by " + actor.ID
	}
	if actor.Type == "agent" {
		payloadBytes, _ := json.Marshal(map[string]any{"name": job.Name})
		ap := &store.Approval{
			ID:          newID("apr"),
			Action:      "delete_cron_job",
			TargetApp:   job.Name,
			PayloadJSON: string(payloadBytes),
			Reason:      reason,
			RequestedBy: actor.ID,
			Status:      "pending",
		}
		if err := o.store.CreateApproval(ap); err != nil {
			return nil, false, err
		}
		o.notifier.NotifyApproval(ctx, ap, o.cfg.PublicURL)
		o.audit(actor, "delete_cron_job", job.Name, "L2", map[string]any{"approval_id": ap.ID}, "pending_approval", "queued for approval", time.Since(start))
		return ap, false, nil
	}
	if err := o.store.DeleteCronJob(job.ID); err != nil {
		return nil, false, err
	}
	o.audit(actor, "delete_cron_job", job.Name, "L2", nil, "ok", "deleted", time.Since(start))
	return nil, true, nil
}

func (o *Orchestrator) RunCronJobNow(ctx context.Context, actor Actor, name string) (*store.CronRun, error) {
	job, err := o.store.GetCronJobByName(name)
	if err != nil {
		return nil, err
	}
	trigger := "manual"
	if actor.Type == "agent" {
		trigger = "agent"
	}
	return o.executeCronJob(ctx, job, trigger, actor), nil
}

// StartCronScheduler runs the background loop checking due cron jobs every 15 seconds.
func (o *Orchestrator) StartCronScheduler(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			o.runDueCronJobs(ctx, now.UTC())
		}
	}
}

func (o *Orchestrator) runDueCronJobs(ctx context.Context, now time.Time) {
	jobs, err := o.store.ListCronJobs()
	if err != nil {
		return
	}
	for i := range jobs {
		job := jobs[i]
		if !job.Enabled {
			continue
		}
		if job.NextRunAt == nil || !now.Before(*job.NextRunAt) {
			go o.executeCronJob(ctx, &job, "schedule", Actor{Type: "system", ID: "cron"})
		}
	}
}

func (o *Orchestrator) executeCronJob(ctx context.Context, job *store.CronJob, trigger string, actor Actor) *store.CronRun {
	cronRunningMu.Lock()
	if cronRunning[job.ID] {
		cronRunningMu.Unlock()
		return &store.CronRun{
			JobID:   job.ID,
			JobName: job.Name,
			Trigger: trigger,
			Status:  "error",
			Error:   "job is already running",
		}
	}
	cronRunning[job.ID] = true
	cronRunningMu.Unlock()
	defer func() {
		cronRunningMu.Lock()
		delete(cronRunning, job.ID)
		cronRunningMu.Unlock()
	}()

	start := time.Now()
	output, execErr := o.dispatchCronAction(ctx, job, actor)
	durMs := time.Since(start).Milliseconds()

	if len(output) > 4000 {
		output = output[:4000] + "\n...(truncated)"
	}

	run := &store.CronRun{
		JobID:      job.ID,
		JobName:    job.Name,
		Trigger:    trigger,
		Status:     "ok",
		DurationMs: durMs,
		Output:     output,
	}
	if execErr != nil {
		run.Status = "error"
		run.Error = execErr.Error()
	}
	_ = o.store.AppendCronRun(run)

	now := time.Now().UTC()
	job.LastRunAt = &now
	job.LastStatus = run.Status
	job.LastDurationMs = durMs
	job.LastOutput = output
	if execErr != nil {
		job.LastOutput = execErr.Error()
	}
	if sched, err := cron.Parse(job.Schedule); err == nil {
		next := sched.Next(now)
		job.NextRunAt = &next
	}
	_ = o.store.UpdateCronJob(job)

	if execErr != nil && job.NotifyOnFail {
		body := fmt.Sprintf("**任务**：`%s` (%s)\n**触发方式**：`%s`\n**耗时**：%dms\n**错误**：`%s`",
			job.Name, job.Type, trigger, durMs, execErr.Error())
		o.notifier.Notify(ctx, "cron-fail:"+job.Name, "critical", "cron", job.Name, fmt.Sprintf("[计划任务失败] %s", job.Name), body)
	}
	return run
}

func (o *Orchestrator) dispatchCronAction(ctx context.Context, job *store.CronJob, actor Actor) (string, error) {
	switch job.Type {
	case store.CronTypeHTTP:
		var p struct {
			Method     string            `json:"method"`
			URL        string            `json:"url"`
			Headers    map[string]string `json:"headers"`
			Body       string            `json:"body"`
			TimeoutSec int               `json:"timeout_sec"`
		}
		if err := json.Unmarshal([]byte(job.PayloadJSON), &p); err != nil {
			return "", err
		}
		if p.Method == "" {
			p.Method = http.MethodGet
		}
		timeout := time.Duration(p.TimeoutSec) * time.Second
		if timeout <= 0 || timeout > 5*time.Minute {
			timeout = 30 * time.Second
		}
		req, err := http.NewRequestWithContext(ctx, strings.ToUpper(p.Method), p.URL, bytes.NewBufferString(p.Body))
		if err != nil {
			return "", err
		}
		for k, v := range p.Headers {
			req.Header.Set(k, v)
		}
		resp, err := (&http.Client{Timeout: timeout}).Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		summary := fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
		if resp.StatusCode >= 400 {
			return summary, fmt.Errorf("HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
		}
		return summary, nil

	case store.CronTypeDockerExec:
		var p struct {
			Container string   `json:"container"`
			Command   []string `json:"command"`
			ShellCmd  string   `json:"shell_cmd"`
		}
		if err := json.Unmarshal([]byte(job.PayloadJSON), &p); err != nil {
			return "", err
		}
		cmd := p.Command
		if len(cmd) == 0 && strings.TrimSpace(p.ShellCmd) != "" {
			cmd = []string{"sh", "-c", p.ShellCmd}
		}
		if p.Container == "" || len(cmd) == 0 {
			return "", fmt.Errorf("docker_exec requires container and command/shell_cmd")
		}
		return o.rt.ExecInContainer(ctx, p.Container, cmd)

	case store.CronTypePruneImages:
		res, err := o.PruneLocalImages(ctx, actor)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("deleted=%d images, reclaimed=%.1f MB", res.ImagesDeleted, res.SpaceReclaimed), nil

	case store.CronTypeBackup:
		var in RunBackupInput
		if err := json.Unmarshal([]byte(job.PayloadJSON), &in); err != nil {
			return "", err
		}
		if in.Name == "" {
			in.Name = job.Name
		}
		rec, err := o.RunBackup(ctx, actor, in)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("backup=%s size=%dB remote_synced=%t", rec.Filename, rec.SizeBytes, rec.RemoteSynced), nil

	default:
		return "", fmt.Errorf("unsupported cron job type %q", job.Type)
	}
}

func validateCronTypeAndPayload(typ store.CronJobType, payload map[string]any) error {
	switch typ {
	case store.CronTypeHTTP:
		u, _ := payload["url"].(string)
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return fmt.Errorf("http cron job requires payload.url starting with http:// or https://")
		}
	case store.CronTypeDockerExec:
		c, _ := payload["container"].(string)
		if strings.TrimSpace(c) == "" {
			return fmt.Errorf("docker_exec cron job requires payload.container")
		}
	case store.CronTypePruneImages, store.CronTypeBackup:
		// valid with optional payload
	default:
		return fmt.Errorf("cron job type must be 'http', 'docker_exec', 'prune_images', or 'backup'")
	}
	return nil
}
