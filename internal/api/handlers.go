package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"dockpilot/internal/service"
	"dockpilot/internal/store"
)

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request, _ service.Actor) {
	health, err := s.orch.GetHostHealth(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	pending, _ := s.orch.Store().ListApprovals("pending", 50)
	alerts, _ := s.orch.Store().ListAlertEvents(10)
	health["pending_approvals"] = len(pending)
	health["recent_alerts"] = alerts
	health["mcp_endpoint"] = s.cfg.PublicURL + "/mcp"
	writeJSON(w, http.StatusOK, health)
}

func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	apps, err := s.orch.Store().ListApps()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]store.App, 0, len(apps))
	for _, a := range apps {
		if actor.Type == "agent" {
			out = append(out, a.MaskedCopy())
		} else {
			out = append(out, a)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": out})
}

func (s *Server) handleGetApp(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	name := r.PathValue("name")
	app, err := s.orch.Store().GetAppByName(name)
	if err != nil {
		if service.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "app not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	revs, _ := s.orch.Store().ListRevisions(app.ID, 20)
	rtState, _ := s.orch.Runtime().InspectApp(r.Context(), app)
	outApp := *app
	if actor.Type == "agent" {
		outApp = app.MaskedCopy()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app":       outApp,
		"revisions": revs,
		"runtime":   rtState,
	})
}

func (s *Server) handleCreateApp(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	var in service.CreateAppInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	res, err := s.orch.CreateApp(r.Context(), actor, in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleDeployApp(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	var in service.DeployAppInput
	_ = json.NewDecoder(r.Body).Decode(&in)
	in.Name = r.PathValue("name")
	res, err := s.orch.DeployApp(r.Context(), actor, in)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "result": res})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRollbackApp(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	var p struct {
		Version int `json:"version"`
	}
	_ = json.NewDecoder(r.Body).Decode(&p)
	res, err := s.orch.RollbackApp(r.Context(), actor, r.PathValue("name"), p.Version)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRestartApp(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	health, err := s.orch.RestartApp(r.Context(), actor, r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "health": health})
}

func (s *Server) handleBindDomain(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	var p struct {
		Domain string `json:"domain"`
	}
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	app, tlsSt, err := s.orch.BindDomain(r.Context(), actor, r.PathValue("name"), p.Domain)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"app": app, "tls": tlsSt})
}

func (s *Server) handleDiagnoseApp(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	report, err := s.orch.DiagnoseApp(r.Context(), actor, r.PathValue("name"))
	if err != nil {
		if service.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "app not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) handleGetLogs(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	keyword := r.URL.Query().Get("keyword")
	logs, err := s.orch.GetLogs(r.Context(), actor, r.PathValue("name"), tail, keyword)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) handleDeleteApp(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	reason := r.URL.Query().Get("reason")
	ap, deleted, err := s.orch.RequestDeleteApp(r.Context(), actor, r.PathValue("name"), reason)
	if err != nil {
		if service.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "app not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if deleted {
		writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "pending_approval", "approval": ap})
}

func (s *Server) handleListApprovals(w http.ResponseWriter, r *http.Request, _ service.Actor) {
	status := r.URL.Query().Get("status")
	list, err := s.orch.Store().ListApprovals(status, 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": list})
}

func (s *Server) handleApproveAction(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	ap, err := s.orch.DecideApproval(r.Context(), actor, r.PathValue("id"), true)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approval": ap})
}

func (s *Server) handleRejectAction(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	ap, err := s.orch.DecideApproval(r.Context(), actor, r.PathValue("id"), false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approval": ap})
}

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request, _ service.Actor) {
	logs, err := s.orch.Store().ListAuditLogs(100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"audit_logs": logs})
}

func (s *Server) handleListAlerts(w http.ResponseWriter, r *http.Request, _ service.Actor) {
	events, err := s.orch.Store().ListAlertEvents(100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": events})
}

func (s *Server) handleTestAlert(w http.ResponseWriter, r *http.Request, _ service.Actor) {
	if err := s.orch.Notifier().SendTest(r.Context()); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Feishu test card sent"})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request, _ service.Actor) {
	settings := s.orch.Notifier().Settings()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":     settings,
		"agent_token":  s.cfg.AgentToken,
		"mcp_endpoint": s.cfg.PublicURL + "/mcp",
		"runtime_mode": s.orch.Runtime().Mode(),
	})
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request, _ service.Actor) {
	var in store.AlertSettings
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := s.orch.Notifier().UpdateSettings(in); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": s.orch.Notifier().Settings()})
}

func (s *Server) handleListSites(w http.ResponseWriter, r *http.Request, _ service.Actor) {
	list, err := s.orch.ListSites(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sites": list})
}

func (s *Server) handleGetSite(w http.ResponseWriter, r *http.Request, _ service.Actor) {
	detail, err := s.orch.GetSiteDetail(r.Context(), r.PathValue("name"))
	if err != nil {
		if service.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "site not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleCreateSite(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	var in service.CreateSiteInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	res, err := s.orch.CreateSite(r.Context(), actor, in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleUpdateSite(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	var in service.UpdateSiteInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	res, err := s.orch.UpdateSite(r.Context(), actor, r.PathValue("name"), in)
	if err != nil {
		if service.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "site not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDeleteSite(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	reason := r.URL.Query().Get("reason")
	ap, deleted, err := s.orch.RequestDeleteSite(r.Context(), actor, r.PathValue("name"), reason)
	if err != nil {
		if service.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "site not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if deleted {
		writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "pending_approval", "approval": ap})
}

func (s *Server) handleUploadStaticZip(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart form: "+err.Error())
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing form field 'file' (.zip)")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, 64<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read upload: "+err.Error())
		return
	}
	count, err := s.orch.UploadStaticZip(r.Context(), actor, r.PathValue("name"), data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "files_deployed": count})
}

func (s *Server) handleListImages(w http.ResponseWriter, r *http.Request, _ service.Actor) {
	imgs, err := s.orch.ListLocalImages(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": imgs})
}

func (s *Server) handleLoadImageTar(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart form: "+err.Error())
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing form field 'file' (.tar or .tar.gz)")
		return
	}
	defer file.Close()

	// Allow large Docker image archives up to 1GB
	data, err := io.ReadAll(io.LimitReader(file, 1<<30))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read image archive: "+err.Error())
		return
	}
	tags, err := s.orch.LoadImageTar(r.Context(), actor, data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "loaded_tags": tags})
}

func (s *Server) handlePruneImages(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	res, err := s.orch.PruneLocalImages(r.Context(), actor)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRemoveImage(w http.ResponseWriter, r *http.Request, actor service.Actor) {
	ref := r.PathValue("ref")
	force := r.URL.Query().Get("force") == "true"
	if err := s.orch.RemoveLocalImage(r.Context(), actor, ref, force); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
