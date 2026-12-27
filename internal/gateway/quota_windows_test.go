package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

func TestQuotaWindowsPreserveBalancesAndBucketIdentity(t *testing.T) {
	buckets := []any{
		protocol.Object{"id": "same", "window": "1W", "remaining_fraction": 0.6, "reset_time": "2026-12-19T00:00:00Z"},
		protocol.Object{"id": "same", "window": "7d", "remaining_percent": 60.0, "reset_time": "2026-12-19T01:00:00+01:00"},
		protocol.Object{"id": "same", "window": "weekly", "remaining_fraction": 0.6, "reset_time": "2026-12-19T00:00:00Z"},
		protocol.Object{"id": "same", "window": "5 hours", "remaining_fraction": 0.0},
		protocol.Object{"id": "second", "window": "5h", "remaining_amount": "9007199254740993"},
		protocol.Object{"id": "disabled", "disabled": true, "window": "monthly", "remaining_percent": 80.0},
		protocol.Object{"id": "unreported", "window": "weekly"},
		protocol.Object{"id": "invalid", "window": "weekly", "remaining_fraction": 1.1},
	}
	summary := protocol.Object{"groups": []any{
		protocol.Object{"display_name": "Claude models", "buckets": buckets},
		protocol.Object{"display_name": "Gemini", "buckets": []any{buckets[1]}},
		protocol.Object{"display_name": "Claude / Gemini", "buckets": []any{protocol.Object{"id": "shared"}}},
		protocol.Object{"display_name": "Other", "buckets": []any{protocol.Object{"id": "unbound"}}},
	}}
	w := quotaWindows(summary, nil)
	if len(w) != 9 || w[0].Pool != "Claude" || w[0].Window != "7d" || w[0].Conflict || w[0].UsedPercent == nil || *w[0].UsedPercent != 40 ||
		w[1].Window != "5h" || *w[1].UsedPercent != 100 || w[2].BucketID != "second" {
		t.Fatalf("wrong bucket identity: %+v", w)
	}
	if w[2].UsedPercent != nil || w[2].RemainingAmount != "9007199254740993" || !w[3].Disabled ||
		*w[3].UsedPercent != 20 || w[4].UsedPercent != nil || w[5].UsedPercent != nil {
		t.Fatalf("lost native balance state: %+v", w)
	}
	if w[6].Pool != "Gemini" || w[7].Pool != "Unknown" || w[8].Pool != "Unknown" {
		t.Fatalf("wrong pool: %+v", w)
	}
	binding := protocol.Object{"beyondModelInfo": protocol.Object{"quotaBucketName": "same"}}
	models := []protocol.Model{{ID: "gemini-3-flash-agent", Raw: binding}}
	if got := quotaWindows(summary, quotaBindings(models))[0].Pool; got != "Gemini" {
		t.Fatalf("model binding ignored: %s", got)
	}
	models = append(models, protocol.Model{ID: "claude-test", Raw: binding})
	if got := quotaWindows(summary, quotaBindings(models))[0].Pool; got != "Unknown" {
		t.Fatalf("conflicting binding resolved as %s", got)
	}
}

func TestQuotaDuplicateReadingsAreOrderIndependent(t *testing.T) {
	const reset = "2026-12-19T00:00:00Z"
	for _, tc := range []struct {
		name      string
		a, b      protocol.Object
		wantReset string
	}{
		{"percent", protocol.Object{"remaining_percent": 70.0}, protocol.Object{"remaining_percent": 80.0}, reset},
		{"absent", protocol.Object{"remaining_fraction": 0.0}, protocol.Object{}, reset},
		{"count", protocol.Object{"remaining_amount": "9"}, protocol.Object{"remaining_amount": "8"}, reset},
		{"state", protocol.Object{"remaining_percent": 70.0}, protocol.Object{"remaining_percent": 70.0, "disabled": true}, reset},
		{"reset", protocol.Object{"remaining_percent": 70.0}, protocol.Object{"remaining_percent": 70.0, "reset_time": "2026-12-18T00:00:00Z"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, b := range []protocol.Object{tc.a, tc.b} {
				b["id"] = "shared"
				if b["reset_time"] == nil {
					b["reset_time"] = reset
				}
			}
			tc.a["window"], tc.b["window"] = "weekly", "7d"
			for _, buckets := range [][]any{{tc.a, tc.a, tc.b}, {tc.b, tc.a, tc.a}} {
				group := protocol.Object{"display_name": "Gemini", "buckets": buckets}
				ws := quotaWindows(protocol.Object{"groups": []any{group}}, nil)
				if len(ws) != 1 || !ws[0].Conflict || ws[0].UsedPercent != nil || ws[0].RemainingAmount != "" || ws[0].Disabled || ws[0].ResetTime != tc.wantReset {
					t.Fatalf("conflicting duplicates: %+v", ws)
				}
			}
		})
	}
}

func TestAdminQuotaWeeklyUsageKeepsGrowingAfterRefill(t *testing.T) {
	start := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	reset := start.AddDate(0, 0, 7)
	var at time.Time
	var percent float64
	backend := &accountQuotaBackend{quota: func(string, bool) (protocol.Object, error) {
		return weeklyQuotaSummary(at, reset, percent), nil
	}}
	g := newTestServer(t, backend, config.Defaults(), nil)
	installQuotaPrices(t, g)
	for day, sample := range []struct {
		percent float64
		cost    int64
		want    float64
	}{{60, 10, 10}, {0, 0, 10}, {5, 20, 30}, {15, 40, 70}, {35, 80, 150}} {
		at = start.AddDate(0, 0, day).Add(12 * time.Hour)
		percent = sample.percent
		if sample.cost > 0 {
			err := g.store.RecordUsage(state.UsageEvent{ID: fmt.Sprint(day), Account: g.account, Model: "gemini-test",
				At: at.Add(-time.Hour), Input: sample.cost * 1_000_000})
			if err != nil {
				t.Fatal(err)
			}
		}
		quota := objectResponse(t, g.request(t, "POST", "/admin/quotas/refresh", nil))
		account := quota["accounts"].([]any)[0].(protocol.Object)
		window := account["windows"].([]any)[0].(protocol.Object)
		path := fmt.Sprintf("/admin/usage?account=%s&pool=Gemini&step=day&from=%d&to=%d", g.account, start.Unix(), at.Unix())
		usage := objectResponse(t, g.request(t, "GET", path, nil))
		cost := usage["total"].(protocol.Object)["cost"]
		if window["used_percent"] != percent || window["used_usd"] != sample.want || window["used_usd"] != cost {
			t.Fatalf("day %d: quota %v, model cost %v, want %v USD at %v%%", day, window, cost, sample.want, percent)
		}
	}
}
func TestAdminQuotaRepeatedFilterAndLastGoodSnapshot(t *testing.T) {
	g := newTestServer(t, nil, config.Defaults(), nil)
	second, err := g.manager.Import(t.Context(), strings.NewReader(`{"id_token_email":"second@example.test","token":{"access_token":"fixture-access","refresh_token":"fixture-refresh","expiry":"2099-01-01T00:00:00Z"}}`), false)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	g.server.factory = func(c protocol.Credentials) protocol.Backend {
		return &accountQuotaBackend{id: c.Identity().ID, quota: func(id string, force bool) (protocol.Object, error) {
			calls.Add(1)
			if force {
				return nil, errors.New("quota unavailable")
			}
			return protocol.Object{"fetched_at": "2026-12-12T12:00:00Z", "groups": []any{protocol.Object{"display_name": "Gemini", "buckets": []any{protocol.Object{"id": id, "window": "weekly", "remaining_fraction": 0.75}}}}}, nil
		}}
	}
	read := func(method, path string) []any {
		t.Helper()
		return objectResponse(t, g.request(t, method, path, nil))["accounts"].([]any)
	}
	if len(read("GET", "/admin/quotas?account="+second.ID[:4])) != 0 || calls.Load() != 0 {
		t.Fatal("partial id matched account")
	}
	got := read("GET", "/admin/quotas?account="+second.ID+"&account="+second.ID)
	if len(got) != 1 || calls.Load() != 1 || got[0].(protocol.Object)["account_id"] != second.ID {
		t.Fatalf("repeated filter: %v", got)
	}
	got = read("POST", "/admin/quotas/refresh?account="+second.ID+"&account="+g.account)
	if len(got) != 2 || calls.Load() != 3 {
		t.Fatalf("multi-filter: %v", got)
	}
	for _, item := range got {
		account := item.(protocol.Object)
		if account["error"] != "quota unavailable" {
			t.Fatal(account)
		}
		windows := account["windows"].([]any)
		if account["account_id"] == g.account {
			if len(windows) != 0 || account["groups"] != nil {
				t.Fatal(account)
			}
			continue
		}
		w := windows[0].(protocol.Object)
		if account["stale"] != true || account["groups"] == nil || w["bucket_id"] != second.ID || w["window"] != "7d" || w["used_percent"] != 25.0 || w["used_usd"] != nil || w["limit_usd"] != nil || w["tokens"] != nil || w["estimated"] != false {
			t.Fatalf("last good snapshot: %v", account)
		}
	}
}

type quotaWorkerBackend struct {
	mockBackend
	started chan bool
}

func (b *quotaWorkerBackend) QuotaWithRefresh(ctx context.Context, force bool) (protocol.Object, error) {
	b.started <- force
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestQuotaWorkerUsesCacheAndStopsOnShutdown(t *testing.T) {
	b := &quotaWorkerBackend{started: make(chan bool, 1)}
	g := newTestServer(t, b, config.Defaults(), nil)
	g.server.startQuotaWorker()
	select {
	case force := <-b.started:
		if force {
			t.Fatal("worker bypassed quota cache")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("quota worker did not start")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := g.server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}
