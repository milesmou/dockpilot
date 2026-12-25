package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"dockpilot/internal/runtime"
)

func (o *Orchestrator) ListLocalImages(ctx context.Context) ([]runtime.ImageSummary, error) {
	imgs, err := o.rt.ListLocalImages(ctx)
	if err != nil {
		return nil, err
	}
	apps, _ := o.store.ListApps()

	// Cross-reference which managed apps currently use each local image
	for i := range imgs {
		var usedBy []string
		for _, app := range apps {
			matched := false
			for _, tag := range imgs[i].RepoTags {
				if app.Image == tag || (app.ComposeYAML != "" && strings.Contains(app.ComposeYAML, tag)) {
					matched = true
					break
				}
			}
			if matched {
				usedBy = append(usedBy, app.Name)
			}
		}
		imgs[i].InUseBy = usedBy
	}

	sort.Slice(imgs, func(i, j int) bool {
		return imgs[i].CreatedAt.After(imgs[j].CreatedAt)
	})
	return imgs, nil
}

func (o *Orchestrator) LoadImageTar(ctx context.Context, actor Actor, tarData []byte) ([]string, error) {
	start := time.Now()
	if len(tarData) == 0 {
		return nil, fmt.Errorf("empty image archive")
	}
	tags, err := o.rt.LoadImageTar(ctx, tarData)
	if err != nil {
		o.audit(actor, "load_image", "docker", "L1", map[string]any{"bytes": len(tarData)}, "error", err.Error(), time.Since(start))
		return nil, err
	}
	o.audit(actor, "load_image", strings.Join(tags, ","), "L1", map[string]any{"bytes": len(tarData), "tags": tags}, "ok", fmt.Sprintf("loaded %d image(s)", len(tags)), time.Since(start))
	return tags, nil
}

func (o *Orchestrator) RemoveLocalImage(ctx context.Context, actor Actor, imageRef string, force bool) error {
	start := time.Now()
	imageRef = strings.TrimSpace(imageRef)
	if imageRef == "" {
		return fmt.Errorf("image reference is required")
	}
	if !force {
		imgs, err := o.ListLocalImages(ctx)
		if err == nil {
			for _, img := range imgs {
				match := img.ID == imageRef
				for _, t := range img.RepoTags {
					if t == imageRef {
						match = true
					}
				}
				if match && len(img.InUseBy) > 0 {
					return fmt.Errorf("image %q is currently used by app(s): %s (pass force=true to override)", imageRef, strings.Join(img.InUseBy, ", "))
				}
			}
		}
	}
	if err := o.rt.RemoveImage(ctx, imageRef, force); err != nil {
		o.audit(actor, "remove_image", imageRef, "L2", map[string]any{"force": force}, "error", err.Error(), time.Since(start))
		return err
	}
	o.audit(actor, "remove_image", imageRef, "L2", map[string]any{"force": force}, "ok", "removed", time.Since(start))
	return nil
}

func (o *Orchestrator) PruneLocalImages(ctx context.Context, actor Actor) (runtime.PruneResult, error) {
	start := time.Now()
	res, err := o.rt.PruneImages(ctx)
	if err != nil {
		o.audit(actor, "prune_images", "docker", "L1", nil, "error", err.Error(), time.Since(start))
		return res, err
	}
	o.audit(actor, "prune_images", "docker", "L1", nil, "ok", fmt.Sprintf("deleted=%d reclaimed=%.1fMB", res.ImagesDeleted, res.SpaceReclaimed), time.Since(start))
	return res, nil
}
