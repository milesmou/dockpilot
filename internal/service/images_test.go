package service_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"strings"
	"testing"

	"dockpilot/internal/service"
	"dockpilot/internal/store"
)

func buildMockDockerSaveTarGz(t *testing.T, repoTag string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	manifest := `[{"Config":"cfg.json","RepoTags":["` + repoTag + `"],"Layers":["layer.tar"]}]`
	hdr := &tar.Header{
		Name: "manifest.json",
		Mode: 0o644,
		Size: int64(len(manifest)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar write header: %v", err)
	}
	if _, err := tw.Write([]byte(manifest)); err != nil {
		t.Fatalf("tar write body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestLocalDockerImagesWorkflow(t *testing.T) {
	orch, _, _, _ := setupTestEnv(t)
	ctx := context.Background()
	agent := service.Actor{Type: "agent", ID: "mcp-agent"}
	admin := service.Actor{Type: "admin", ID: "admin"}

	// 1. Deploying missing image with pull_policy=never must fail cleanly
	_, err := orch.CreateApp(ctx, agent, service.CreateAppInput{
		Name:         "offline-api",
		Mode:         store.ModeImage,
		Image:        "my-offline-api:v2.0.0",
		PullPolicy:   store.PullNever,
		InternalPort: 8080,
	})
	if err == nil || !strings.Contains(err.Error(), "pull_policy=never") {
		t.Fatalf("expected pull_policy=never error for missing local image, got err=%v", err)
	}
	// Clean up failed app record before retrying after image load
	_, _, _ = orch.RequestDeleteApp(ctx, admin, "offline-api", "cleanup")

	// 2. Load a gzip-compressed docker save archive
	tarGz := buildMockDockerSaveTarGz(t, "my-offline-api:v2.0.0")
	tags, err := orch.LoadImageTar(ctx, admin, tarGz)
	if err != nil || len(tags) != 1 || tags[0] != "my-offline-api:v2.0.0" {
		t.Fatalf("LoadImageTar failed: tags=%v err=%v", tags, err)
	}

	// 3. Now CreateApp with pull_policy=never succeeds using the loaded local image
	created, err := orch.CreateApp(ctx, agent, service.CreateAppInput{
		Name:         "offline-api",
		Mode:         store.ModeImage,
		Image:        "my-offline-api:v2.0.0",
		PullPolicy:   store.PullNever,
		InternalPort: 8080,
	})
	if err != nil {
		t.Fatalf("expected create app with loaded local image to succeed, got %v", err)
	}
	if created.App.PullPolicy != store.PullNever || created.App.Status != "running" {
		t.Fatalf("unexpected created app: %+v", created.App)
	}

	// 4. ListLocalImages should mark my-offline-api:v2.0.0 as in_use_by=["offline-api"]
	imgs, err := orch.ListLocalImages(ctx)
	if err != nil {
		t.Fatalf("ListLocalImages: %v", err)
	}
	foundInUse := false
	for _, img := range imgs {
		for _, tag := range img.RepoTags {
			if tag == "my-offline-api:v2.0.0" && len(img.InUseBy) == 1 && img.InUseBy[0] == "offline-api" {
				foundInUse = true
			}
		}
	}
	if !foundInUse {
		t.Fatalf("expected my-offline-api:v2.0.0 marked in_use_by=[offline-api], got %+v", imgs)
	}

	// 5. Removing an in-use image without force=true must be blocked
	if err := orch.RemoveLocalImage(ctx, admin, "my-offline-api:v2.0.0", false); err == nil {
		t.Fatalf("expected error removing in-use image without force")
	}

	// 6. PruneLocalImages succeeds
	if _, err := orch.PruneLocalImages(ctx, agent); err != nil {
		t.Fatalf("PruneLocalImages: %v", err)
	}
}
