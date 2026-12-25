package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"strings"

	"dockpilot/internal/store"
)

func generateWebhookToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "dp_wh_" + hex.EncodeToString(b)
}

func (o *Orchestrator) GetOrInitWebhookToken(appName string) (string, error) {
	app, err := o.store.GetAppByName(appName)
	if err != nil {
		return "", err
	}
	if app.WebhookToken != "" {
		return app.WebhookToken, nil
	}
	app.WebhookToken = generateWebhookToken()
	if err := o.store.UpdateApp(app); err != nil {
		return "", err
	}
	return app.WebhookToken, nil
}

func (o *Orchestrator) RotateWebhookToken(actor Actor, appName string) (string, error) {
	app, err := o.store.GetAppByName(appName)
	if err != nil {
		return "", err
	}
	app.WebhookToken = generateWebhookToken()
	if err := o.store.UpdateApp(app); err != nil {
		return "", err
	}
	o.audit(actor, "rotate_webhook_token", app.Name, "L1", nil, "ok", "webhook token rotated", 0)
	return app.WebhookToken, nil
}

type WebhookDeployInput struct {
	Image       string           `json:"image,omitempty"`
	PullPolicy  store.PullPolicy `json:"pull_policy,omitempty"`
	ComposeYAML string           `json:"compose_yaml,omitempty"`
	Message     string           `json:"message,omitempty"`
}

func (o *Orchestrator) TriggerWebhookDeploy(ctx context.Context, appName, providedToken string, in WebhookDeployInput) (*DeployAppResult, error) {
	app, err := o.store.GetAppByName(appName)
	if err != nil {
		return nil, err
	}
	if app.WebhookToken == "" || len(providedToken) != len(app.WebhookToken) ||
		subtle.ConstantTimeCompare([]byte(providedToken), []byte(app.WebhookToken)) != 1 {
		return nil, fmt.Errorf("invalid webhook token")
	}

	policy := in.PullPolicy
	if strings.TrimSpace(string(policy)) == "" {
		// CI webhooks pushing updated images usually want fresh pulls unless app is strictly local-only
		if app.PullPolicy == store.PullNever {
			policy = store.PullNever
		} else if strings.TrimSpace(in.Image) == "" || strings.HasSuffix(in.Image, ":latest") {
			policy = store.PullAlways
		} else {
			policy = store.PullIfNotPresent
		}
	}

	msg := strings.TrimSpace(in.Message)
	if msg == "" {
		msg = "CI/CD webhook deploy"
	}

	res, err := o.DeployApp(ctx, Actor{Type: "webhook", ID: "ci-webhook"}, DeployAppInput{
		Name:        app.Name,
		Image:       in.Image,
		PullPolicy:  policy,
		ComposeYAML: in.ComposeYAML,
		Message:     msg,
	})
	if err != nil {
		// DeployApp already sent the rollback/failure Feishu alert
		return res, err
	}

	body := fmt.Sprintf(
		"**应用**：`%s`\n**新版本**：v%d\n**镜像**：`%s`\n**备注**：%s\n**健康探活**：HTTP %d (%dms)",
		res.App.Name, res.Revision, res.App.Image, msg, res.Health.StatusCode, res.Health.LatencyMs,
	)
	o.notifier.Notify(ctx, "", "info", "deploy", res.App.Name, fmt.Sprintf("[CI 发布成功] %s -> v%d", res.App.Name, res.Revision), body)
	return res, nil
}
