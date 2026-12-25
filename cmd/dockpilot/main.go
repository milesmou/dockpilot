package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dockpilot/internal/alert"
	"dockpilot/internal/api"
	"dockpilot/internal/caddy"
	"dockpilot/internal/config"
	"dockpilot/internal/monitor"
	"dockpilot/internal/runtime"
	"dockpilot/internal/service"
	"dockpilot/internal/store"
)

func main() {
	cfg, err := config.Load(os.Args[1:])
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	st, err := store.Open(cfg.DBPath())
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	var rt runtime.ContainerRuntime
	var dockerRT *runtime.DockerRuntime
	if cfg.RuntimeMode == "mock" {
		rt = runtime.NewMockRuntime()
	} else {
		dr := runtime.NewDockerRuntime(cfg.DockerHost, cfg.DockerNetwork)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		pingErr := dr.Ping(ctx)
		cancel()
		if pingErr != nil {
			log.Printf("WARN: Docker Engine unreachable at %s (%v); falling back to mock runtime for local preview", cfg.DockerHost, pingErr)
			rt = runtime.NewMockRuntime()
		} else {
			dockerRT = dr
			rt = dr
		}
	}

	cm := caddy.NewManager(cfg.CaddyDir(), cfg.CaddySitesDir(), cfg.CaddyLogsDir(), cfg.CaddyContainer, rt)
	if err := cm.Init(); err != nil {
		log.Fatalf("init caddy dir: %v", err)
	}

	notifier := alert.NewNotifier(st, store.AlertSettings{
		FeishuWebhook:   cfg.FeishuWebhook,
		FeishuSecret:    cfg.FeishuSecret,
		BaseDomain:      cfg.BaseDomain,
		DiskThreshold:   cfg.DiskThreshold,
		MemThreshold:    cfg.MemThreshold,
		TLSWarnDays:     cfg.TLSWarnDays,
		CooldownMinutes: 10,
		ImageMirrors:    cfg.ImageMirrors,
		GHCRMirror:      cfg.GHCRMirror,
	})
	if dockerRT != nil {
		dockerRT.SetMirrorProvider(func() runtime.MirrorConfig {
			s := notifier.Settings()
			return runtime.MirrorConfig{
				DockerHubMirrors: s.ImageMirrors,
				GHCRMirror:       s.GHCRMirror,
			}
		})
	}

	orch := service.NewOrchestrator(cfg, st, rt, cm, notifier)
	mon := monitor.New(cfg, orch, notifier)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go mon.Run(ctx)
	go orch.StartCronScheduler(ctx)

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.NewServer(cfg, orch).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	fmt.Printf(`
============================================================
  DockPilot v0.1.0 started
  Dashboard : http://%s
  MCP URL   : http://%s/mcp
  Runtime   : %s
  Data Dir  : %s
  BaseDomain: *.%s
  AdminToken: %s
  AgentToken: %s
============================================================
`, cfg.Addr, cfg.Addr, rt.Mode(), cfg.DataDir, cfg.BaseDomain, cfg.AdminToken, cfg.AgentToken)

	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down DockPilot gracefully...")
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
}
