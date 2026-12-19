package gateway

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/auth"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func (s *Server) admin(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/admin/")
	switch {
	case path == "status" && r.Method == http.MethodGet:
		s.mu.Lock()
		active := len(s.tasks)
		s.mu.Unlock()
		id, _ := s.accounts.DefaultID()
		stats := s.limiter.Stats()
		status := protocol.Object{"protocol_version": NativeVersion, "route": s.cfg.Route, "active_responses": active, "default_account": id, "max_concurrency": stats.Limit, "concurrency": stats, "response_retention_hours": s.cfg.ResponseTTLHours, "prompt_mode": s.promptMode(), "prompt_profile": s.promptBridgeBinding()}
		if s.promptBridge != nil && s.cfg.PromptBridge.Profile != "" {
			status["prompt_harness"] = s.cfg.PromptBridge.Profile
		}
		writeJSON(w, 200, status)
	case path == "concurrency" && r.Method == http.MethodGet:
		writeJSON(w, 200, s.limiter.Stats())
	case path == "concurrency" && (r.Method == http.MethodPost || r.Method == http.MethodPut):
		var body struct {
			MaxConcurrency *int `json:"max_concurrency"`
			Limit          *int `json:"limit"`
		}
		if err := decodeBody(w, r, 1<<16, &body); err != nil {
			respondError(w, err)
			return
		}
		var target *int
		if body.MaxConcurrency != nil {
			target = body.MaxConcurrency
		} else if body.Limit != nil {
			target = body.Limit
		}
		if target == nil {
			writeError(w, 400, "invalid_request_error", "max_concurrency is required.", "max_concurrency")
			return
		}
		if err := s.limiter.SetLimit(*target); err != nil {
			writeError(w, 400, "invalid_request_error", err.Error(), "max_concurrency")
			return
		}
		if err := saveMaxConcurrency(s.cfg.StateDir, *target); err != nil {
			respondError(w, err)
			return
		}
		s.mu.Lock()
		s.cfg.MaxConcurrency = *target
		s.mu.Unlock()
		writeJSON(w, 200, s.limiter.Stats())
	case path == "accounts" && r.Method == http.MethodGet:
		accounts, err := s.accounts.List()
		if err != nil {
			respondError(w, err)
			return
		}
		writeJSON(w, 200, protocol.Object{"accounts": accounts})
	case path == "trace/status" && r.Method == http.MethodGet:
		writeJSON(w, 200, s.traces.Status())
	case path == "trace/start" && r.Method == http.MethodPost:
		status, err := s.traces.Start()
		if err != nil {
			writeError(w, 409, "trace_state", err.Error(), "")
			return
		}
		writeJSON(w, 200, status)
	case path == "trace/stop" && r.Method == http.MethodPost:
		status, err := s.traces.Stop()
		if err != nil {
			writeError(w, 409, "trace_state", err.Error(), "")
			return
		}
		writeJSON(w, 200, status)
	case strings.HasPrefix(path, "trace/download/") && r.Method == http.MethodGet:
		id := strings.TrimPrefix(path, "trace/download/")
		status, err := s.traces.SessionStatus(id)
		if err != nil {
			writeError(w, 404, "trace_not_found", "Trace session was not found.", "")
			return
		}
		if status.Enabled || !status.Ready {
			w.Header().Set("Retry-After", "2")
			writeError(w, 409, "trace_not_ready", "Stop trace and wait for its active connections to finish before downloading.", "")
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=antigravity-trace-%s.zip", id))
		archive := &traceArchiveWriter{ResponseWriter: w}
		if err := s.traces.WriteZIPContext(r.Context(), id, archive); err != nil {
			// ZIP output may already have started. Never append a JSON error to
			// an archive, which would turn an interrupted download into a
			// seemingly successful but corrupt file.
			s.logger.Error("could not export trace", "session_id", id, "error", err)
			if archive.written == 0 {
				w.Header().Del("Content-Disposition")
				writeError(w, 500, "trace_export_failed", "Could not read the trace files for export.", "")
			} else {
				panic(http.ErrAbortHandler)
			}
		}
	case path == "quotas" && r.Method == http.MethodGet:
		s.adminQuotas(w, r, false)
	case path == "quotas/refresh" && r.Method == http.MethodPost:
		s.adminQuotas(w, r, true)
	case path == "login" && r.Method == http.MethodPost:
		var body struct {
			Unified     bool `json:"unified"`
			MakeDefault bool `json:"make_default"`
		}
		if err := decodeBody(w, r, 4096, &body); err != nil {
			writeError(w, 400, "invalid_json", err.Error(), "")
			return
		}
		s.mu.Lock()
		for id, session := range s.logins {
			if session.ExpiresAt.Before(time.Now()) {
				_ = session.Close()
				delete(s.logins, id)
			}
		}
		full := len(s.logins) >= 8
		s.mu.Unlock()
		if full {
			writeError(w, 429, "too_many_logins", "Finish or cancel an existing login before starting another.", "")
			return
		}
		// The dashboard works on local and remote servers through the native
		// hosted redirect and paste flow. The CLI also offers a loopback listener.
		session, err := s.accounts.BeginLogin(s.ctx, auth.LoginOptions{Unified: body.Unified, NoBrowser: true, MakeDefault: body.MakeDefault})
		if err != nil {
			respondError(w, err)
			return
		}
		s.mu.Lock()
		s.logins[session.ID] = session
		s.mu.Unlock()
		writeJSON(w, 200, protocol.Object{"login_id": session.ID, "authorization_url": session.AuthURL, "redirect_uri": session.RedirectURI, "expires_at": session.ExpiresAt})
	case strings.HasPrefix(path, "login/"):
		parts := strings.Split(path, "/")
		if len(parts) < 2 {
			writeError(w, 404, "not_found", "Login not found.", "")
			return
		}
		s.mu.Lock()
		session := s.logins[parts[1]]
		s.mu.Unlock()
		if session == nil {
			writeError(w, 404, "login_not_found", "Login session expired or was not found.", "")
			return
		}
		if r.Method == http.MethodDelete && len(parts) == 2 {
			_ = session.Close()
			s.mu.Lock()
			delete(s.logins, session.ID)
			s.mu.Unlock()
			writeJSON(w, 200, protocol.Object{"cancelled": true})
			return
		}
		if r.Method != http.MethodPost || len(parts) != 3 || parts[2] != "complete" {
			writeError(w, 405, "method_not_allowed", "Use POST /admin/login/{id}/complete or DELETE /admin/login/{id}.", "")
			return
		}
		var body struct {
			Callback string `json:"callback"`
		}
		if err := decodeBody(w, r, 64<<10, &body); err != nil {
			writeError(w, 400, "invalid_json", err.Error(), "")
			return
		}
		account, err := s.accounts.CompleteLogin(r.Context(), session, strings.TrimSpace(body.Callback))
		if err != nil {
			writeError(w, 400, "login_failed", err.Error(), "")
			return
		}
		_ = session.Close()
		s.mu.Lock()
		delete(s.logins, session.ID)
		s.mu.Unlock()
		writeJSON(w, 200, protocol.Object{"account": account})
	case strings.HasPrefix(path, "accounts/"):
		parts := strings.Split(path, "/")
		if len(parts) < 2 || parts[1] == "" {
			writeError(w, 404, "account_not_found", "Account not found.", "")
			return
		}
		id := parts[1]
		if r.Method == http.MethodPost && len(parts) == 3 && parts[2] == "default" {
			if err := s.accounts.SetDefault(id); err != nil {
				writeError(w, 400, "account_not_found", err.Error(), "")
				return
			}
			writeJSON(w, 200, protocol.Object{"default_account": id})
			return
		}
		if r.Method == http.MethodDelete && len(parts) == 2 {
			if err := s.accounts.Remove(id); err != nil {
				writeError(w, 404, "account_not_found", err.Error(), "")
				return
			}
			s.mu.Lock()
			var retired []protocol.Backend
			for key, backend := range s.backends {
				if strings.HasPrefix(key, id+"/") {
					retired = append(retired, backend)
					delete(s.backends, key)
				}
			}
			for _, t := range s.tasks {
				if t.account == id {
					t.cancel()
				}
			}
			s.mu.Unlock()
			if err := closeBackends(retired); err != nil {
				s.logger.Warn("could not close removed account backend", "error", err)
			}
			writeJSON(w, 200, protocol.Object{"deleted": true})
			return
		}
		writeError(w, 405, "method_not_allowed", "Method not allowed.", "")
	case path == "models" && r.Method == http.MethodGet:
		c, err := s.credentials(r, "")
		if err != nil {
			respondError(w, err)
			return
		}
		models, err := s.backend(c).Models(r.Context())
		if err != nil {
			respondError(w, err)
			return
		}
		writeJSON(w, 200, protocol.Object{"models": models})
	case path == "models/refresh" && r.Method == http.MethodPost:
		c, err := s.credentials(r, "")
		if err != nil {
			respondError(w, err)
			return
		}
		b := s.backend(c)
		if refresher, ok := b.(interface{ RefreshModels() }); ok {
			refresher.RefreshModels()
		}
		if refresher, ok := b.(interface{ RefreshRemoteConfig(context.Context) error }); ok {
			if err := refresher.RefreshRemoteConfig(r.Context()); err != nil {
				// Native remote-config failures retain the last snapshot and do
				// not prevent model discovery or subsequent inference.
				s.logger.Warn("could not refresh account remote configuration", "error", err)
			}
		}
		models, err := b.Models(r.Context())
		if err != nil {
			respondError(w, err)
			return
		}
		writeJSON(w, 200, protocol.Object{"models": models})
	default:
		writeError(w, 404, "not_found", "Unknown administration endpoint.", "")
	}
}

func (s *Server) adminQuotas(w http.ResponseWriter, r *http.Request, force bool) {
	accounts, err := s.accounts.List()
	if err != nil {
		respondError(w, err)
		return
	}
	results := make([]any, len(accounts))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, account := range accounts {
		wg.Add(1)
		go func(i int, account auth.Account) {
			defer wg.Done()
			result := protocol.Object{"account_id": account.ID, "email": account.Email}
			select {
			case sem <- struct{}{}:
			case <-r.Context().Done():
				result["error"] = "request cancelled"
				results[i] = result
				return
			}
			defer func() {
				<-sem
			}()
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			credentials, err := s.accounts.Credentials(account.ID)
			if err == nil {
				backend := s.backend(credentials)
				if quotaBackend, ok := backend.(interface {
					QuotaWithRefresh(context.Context, bool) (protocol.Object, error)
				}); ok {
					var quota protocol.Object
					quota, err = quotaBackend.QuotaWithRefresh(ctx, force)
					if err == nil {
						for key, value := range quota {
							result[key] = value
						}
						result["account_id"] = account.ID
						result["email"] = account.Email
					}
				} else {
					err = fmt.Errorf("quota endpoint is not supported by this backend")
				}
			}
			if err != nil {
				result["error"] = err.Error()
			}
			results[i] = result
		}(i, account)
	}
	wg.Wait()
	writeJSON(w, 200, protocol.Object{"accounts": results})
}
