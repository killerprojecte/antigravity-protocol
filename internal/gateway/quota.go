package gateway

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/killerprojecte/antigravity-protocol/internal/auth"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

// Keep sampling off the inference path. QuotaWithRefresh shares the native
// five-minute success cache and joins concurrent requests for one account.
func (s *Server) startQuotaWorker() {
	s.workers.Go(func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for s.ctx.Err() == nil {
			accounts, err := s.accounts.List()
			if err != nil {
				s.logger.Warn("could not list accounts for quota sampling", "error", err)
			} else {
				s.sampleQuotas(s.ctx, accounts, false)
			}
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
}

func (s *Server) sampleQuotas(ctx context.Context, accounts []auth.Account, force bool) []protocol.Object {
	results := make([]protocol.Object, len(accounts))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, account := range accounts {
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			if ctx.Err() == nil {
				results[i] = s.accountQuota(ctx, account, force)
			}
		})
	}
	wg.Wait()
	return results
}

func (s *Server) accountQuota(ctx context.Context, account auth.Account, force bool) protocol.Object {
	result := protocol.Object{"account_id": account.ID, "email": account.Email, "windows": []state.QuotaWindow{}}
	// A timed-out upstream fetch must not cancel local ledger reads.
	fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	q, fetchErr := s.fetchQuota(fetchCtx, account.ID, force)
	cancel()
	if fetchErr != nil && ctx.Err() != nil {
		result["error"] = fetchErr.Error()
		return result
	}
	// A concurrent refresh can finish while this request is in flight, even
	// when this fetch fails. Resolve cached observations only after the fetch.
	last, err := s.store.LatestQuota(account.ID)
	if err != nil {
		result["error"] = err.Error()
		return result
	}
	if fetchErr != nil {
		result["error"] = fetchErr.Error()
		if last.FetchedAt.IsZero() {
			return result
		}
		result["stale"] = true
	}
	if !last.FetchedAt.IsZero() && !q.FetchedAt.After(last.FetchedAt) {
		q = last
	} else if q.Bindings == nil {
		q.Bindings = last.Bindings
	}
	// Older snapshots kept only the first duplicate in Windows. Their native
	// groups still contain all readings, so apply the same rules on cache hits.
	if _, ok := q.Summary["groups"]; ok || q.Windows == nil {
		q.Windows = quotaWindows(q.Summary, q.Bindings)
	}
	if q.FetchedAt.After(last.FetchedAt) {
		// SaveQuota can reject this write if a newer snapshot won the race.
		if err := s.store.SaveQuota(account.ID, q); err != nil {
			result["error"] = err.Error()
		} else if latest, err := s.store.LatestQuota(account.ID); err != nil {
			result["error"] = err.Error()
		} else {
			q = latest
		}
	}
	maps.Copy(result, q.Summary)
	windows, err := s.store.EstimateQuota(ctx, account.ID, q)
	if err != nil {
		if result["error"] == nil {
			result["error"] = err.Error()
		}
		windows = q.Windows
	}
	result["windows"] = windows
	return result
}

func (s *Server) fetchQuota(ctx context.Context, id string, force bool) (state.QuotaSnapshot, error) {
	var q state.QuotaSnapshot
	credentials, err := s.accounts.Credentials(id)
	if err != nil {
		return q, err
	}
	backend := s.backend(credentials)
	qb, ok := backend.(interface {
		QuotaWithRefresh(context.Context, bool) (protocol.Object, error)
	})
	if !ok {
		return q, errors.New("quota endpoint is not supported by this backend")
	}
	raw, err := qb.QuotaWithRefresh(ctx, force)
	if err != nil {
		return q, err
	}
	q.FetchedAt, _ = time.Parse(time.RFC3339Nano, quotaText(raw["fetched_at"]))
	// Persist only the native summary, never credentials or arbitrary backend
	// fields. A missing timestamp is not evidence of a new observation.
	q.Summary = protocol.Object{}
	for _, key := range []string{"fetched_at", "groups", "description", "modelAvailabilities", "bankedResets"} {
		if v, ok := raw[key]; ok {
			q.Summary[key] = v
		}
	}
	if catalog, ok := backend.(interface{ CachedModels() []protocol.Model }); ok {
		if models := catalog.CachedModels(); len(models) != 0 {
			q.Bindings = quotaBindings(models)
		}
	}
	return q, nil
}

func quotaText(v any) string { text, _ := v.(string); return text }

func quotaBindings(models []protocol.Model) map[string]string {
	bindings := make(map[string]string)
	for _, model := range models {
		info, _ := model.Raw["beyondModelInfo"].(protocol.Object)
		id := quotaText(info["quotaBucketName"])
		if id == "" {
			continue
		}
		pool := state.ModelPool(model.ID)
		if pool == "Unknown" {
			pool = state.ModelPool(quotaText(info["modelId"]))
		}
		if other, seen := bindings[id]; seen && other != pool {
			pool = "Unknown"
		}
		bindings[id] = pool
	}
	return bindings
}

func quotaPool(id, name, group string, bindings map[string]string) string {
	if pool, ok := bindings[id]; ok {
		return pool
	}
	// Only explicit family labels count; an unrelated model's availability,
	// the order of groups, or the window duration cannot identify this pool.
	pool := "Unknown"
	for _, label := range []string{id, name, group} {
		for _, word := range strings.FieldsFunc(label, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			if family := state.ModelPool(word); family != "Unknown" {
				if pool != "Unknown" && pool != family {
					return "Unknown"
				}
				pool = family
			}
		}
	}
	return pool
}

func quotaPeriod(label string) string {
	label = strings.ToLower(strings.Join(strings.Fields(label), " "))
	switch label {
	case "1w", "weekly", "week", "1 week", "7 days", "7 day", "7d", "168h":
		return "7d"
	case "5h", "5 hours", "5 hour":
		return "5h"
	case "daily", "day", "1 day", "24 hours", "24h":
		return "1d"
	case "hourly", "hour", "1 hour":
		return "1h"
	}
	return label
}

// Duplicates describe one observation, not a series. Keep only a common
// reset boundary for the local ledger; the raw summary retains every reading.
func mergeQuotaWindow(w *state.QuotaWindow, other state.QuotaWindow) {
	if w.DisplayName != other.DisplayName {
		w.DisplayName = w.BucketID
	}
	if w.ResetTime != other.ResetTime {
		a, errA := time.Parse(time.RFC3339Nano, w.ResetTime)
		b, errB := time.Parse(time.RFC3339Nano, other.ResetTime)
		if errA == nil && errB == nil && a.Equal(b) {
			w.ResetTime = a.UTC().Format(time.RFC3339Nano)
		} else {
			w.ResetTime = ""
			w.Conflict = true
		}
	}
	a, b := w.UsedPercent, other.UsedPercent
	samePercent := a == nil && b == nil || a != nil && b != nil && *a == *b
	if w.Conflict || !samePercent || w.RemainingAmount != other.RemainingAmount || w.Disabled != other.Disabled {
		w.Conflict = true
		w.UsedPercent = nil
		w.RemainingAmount = ""
		w.Disabled = w.Disabled && other.Disabled
	}
}

func quotaWindows(summary protocol.Object, bindings map[string]string) []state.QuotaWindow {
	windows := []state.QuotaWindow{}
	seen := map[[3]string]int{}
	groups, _ := summary["groups"].([]any)
	for _, raw := range groups {
		group, _ := raw.(protocol.Object)
		groupName := quotaText(group["display_name"])
		buckets, _ := group["buckets"].([]any)
		for _, item := range buckets {
			b, _ := item.(protocol.Object)
			w := state.QuotaWindow{BucketID: quotaText(b["id"]), DisplayName: quotaText(b["display_name"]),
				Window: quotaPeriod(quotaText(b["window"])), ResetTime: quotaText(b["reset_time"]),
				RemainingAmount: quotaText(b["remaining_amount"])}
			w.Disabled, _ = b["disabled"].(bool)
			w.Pool = quotaPool(w.BucketID, w.DisplayName, groupName, bindings)
			if w.DisplayName == "" {
				w.DisplayName = groupName
			}
			remaining, ok := b["remaining_fraction"].(float64)
			if ok {
				remaining *= 100
			} else {
				remaining, ok = b["remaining_percent"].(float64)
			}
			if ok && remaining >= 0 && remaining <= 100 {
				percent := 100 - remaining
				w.UsedPercent = &percent
			}
			if w.BucketID != "" {
				key := [3]string{w.Pool, w.Window, w.BucketID}
				if i, ok := seen[key]; ok {
					mergeQuotaWindow(&windows[i], w)
					continue
				}
				seen[key] = len(windows)
			}
			windows = append(windows, w)
		}
	}
	return windows
}
