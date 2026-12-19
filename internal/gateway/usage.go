package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
	_ "time/tzdata" // IANA zones also work in scratch images and on Windows.

	"github.com/killerprojecte/antigravity-protocol/internal/state"
	"github.com/killerprojecte/antigravity-protocol/internal/wire"
)

// Protected by Server.mu. Only one download and one batch worker can run.
type usageTasks struct {
	refreshing, repricing, resume bool
	refreshError, repriceError    string
}

func (s *Server) startUsageWorker() {
	s.workers.Go(func() {
		s.queueReprice(false)
		s.queueRefresh()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.queueRefresh()
			}
		}
	})
}

func (s *Server) queueReprice(start bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tasks := &s.usageTasks
	if s.closed {
		return
	}
	if tasks.repricing {
		// The catalog may have changed after the last batch committed.
		tasks.resume = true
		return
	}
	tasks.repricing, tasks.repriceError = true, ""
	s.workers.Go(func() {
		for {
			err := s.store.Reprice(s.ctx, start)
			s.mu.Lock()
			if tasks.resume && !s.closed {
				tasks.resume, start = false, false
				s.mu.Unlock()
				continue
			}
			tasks.repricing = false
			if err != nil && !s.closed {
				tasks.repriceError = "Could not update usage costs."
			}
			s.mu.Unlock()
			return
		}
	})
}

func (s *Server) queueRefresh() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.usageTasks.refreshing {
		return
	}
	s.usageTasks.refreshing, s.usageTasks.refreshError = true, ""
	s.workers.Go(func() {
		err := s.refreshPrices("https://models.dev/api.json")
		s.mu.Lock()
		s.usageTasks.refreshing = false
		if err != nil && !s.closed {
			s.usageTasks.refreshError = err.Error()
		}
		s.mu.Unlock()
	})
}

func (s *Server) refreshPrices(endpoint string) error {
	transport, err := wire.NewTransport(s.cfg.ProxyURL)
	if err != nil {
		return errors.New("Invalid price refresh proxy.")
	}
	defer transport.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return errors.New("Invalid price endpoint.")
	}
	client := &http.Client{Transport: transport}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("Could not reach models.dev.")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("models.dev returned HTTP %d", resp.StatusCode)
	}
	const maxCatalog = 32 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalog+1))
	if err != nil || len(data) > maxCatalog {
		return errors.New("Could not read models.dev catalog.")
	}
	changed, err := s.store.InstallPrices(data)
	if err != nil {
		return errors.New("Could not validate or store models.dev prices.")
	}
	if changed {
		s.queueReprice(false)
	}
	return nil
}

func parseUsageQuery(v url.Values) (state.UsageQuery, error) {
	q := state.UsageQuery{Accounts: v["account"], Pool: v.Get("pool"), Step: v.Get("step")}
	if q.Step == "" {
		q.Step = "hour"
	}
	if q.Step != "hour" && q.Step != "day" {
		return q, errors.New("step must be hour or day")
	}
	if q.Pool != "" && q.Pool != "Claude" && q.Pool != "Gemini" && q.Pool != "Unknown" {
		return q, errors.New("invalid usage pool")
	}
	zone, err := time.LoadLocation(v.Get("tz"))
	if err != nil || zone == time.Local {
		return q, errors.New("tz must be an IANA time zone")
	}
	q.Location = zone
	to, err := strconv.ParseInt(v.Get("to"), 10, 64)
	if !v.Has("to") {
		to, err = time.Now().Unix()+1, nil
	}
	if err != nil || to <= 0 || to > 253402300799 {
		return q, errors.New("invalid to timestamp")
	}
	from, err := strconv.ParseInt(v.Get("from"), 10, 64)
	if !v.Has("from") {
		from, err = to-86400, nil
	}
	if err != nil || from < 0 || from >= to {
		return q, errors.New("from must be before to")
	}
	q.From, q.To = time.Unix(from, 0), time.Unix(to, 0)
	if q.To.Sub(q.From) > 3660*24*time.Hour {
		return q, errors.New("usage window exceeds ten years")
	}
	return q, nil
}

func (s *Server) usageAdmin(w http.ResponseWriter, r *http.Request, path string) {
	switch {
	case path == "usage" && r.Method == http.MethodGet:
		q, err := parseUsageQuery(r.URL.Query())
		if err != nil {
			writeError(w, 400, "invalid_request_error", err.Error(), "")
			return
		}
		result, err := s.store.QueryUsage(r.Context(), q)
		if err != nil {
			respondError(w, err)
			return
		}
		writeJSON(w, 200, result)
	case path == "pricing" && r.Method == http.MethodGet:
		status, err := s.store.Pricing()
		if err != nil {
			respondError(w, err)
			return
		}
		s.mu.Lock()
		tasks := s.usageTasks
		s.mu.Unlock()
		status.Job.Running = tasks.repricing || (status.Job.Running && tasks.repriceError == "")
		status.Job.Error = tasks.repriceError
		writeJSON(w, 200, struct {
			state.PricingStatus
			Refreshing bool   `json:"refreshing"`
			Error      string `json:"error,omitempty"`
		}{status, tasks.refreshing, tasks.refreshError})
	case path == "pricing/refresh" && r.Method == http.MethodPost:
		s.queueRefresh()
		writeJSON(w, 202, map[string]bool{"accepted": true})
	case path == "pricing/reprice" && r.Method == http.MethodPost:
		s.queueReprice(true)
		writeJSON(w, 202, map[string]bool{"accepted": true})
	default:
		writeError(w, 405, "method_not_allowed", "Unsupported usage or pricing operation.", "")
	}
}
