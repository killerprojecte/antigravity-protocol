package gateway

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

type accountQuotaBackend struct {
	mockBackend
	id    string
	quota func(string, bool) (protocol.Object, error)
}

func (b *accountQuotaBackend) QuotaWithRefresh(_ context.Context, force bool) (protocol.Object, error) {
	return b.quota(b.id, force)
}

func weeklyQuotaSummary(at, reset time.Time, used ...float64) protocol.Object {
	buckets := make([]any, 0, len(used))
	for _, p := range used {
		buckets = append(buckets, protocol.Object{"id": "weekly", "window": "7d", "reset_time": reset.Format(time.RFC3339), "remaining_percent": 100 - p})
	}
	group := protocol.Object{"display_name": "Gemini", "buckets": buckets}
	return protocol.Object{"fetched_at": at.Format(time.RFC3339), "groups": []any{group}}
}

func installQuotaPrices(t *testing.T, g *testServer) {
	t.Helper()
	if _, err := g.store.InstallPrices([]byte(`{"google":{"models":{"gemini-test":{"cost":{"input":1,"output":2}}}},"anthropic":{"models":{"claude-test":{"cost":{"input":1,"output":2}}}}}`)); err != nil {
		t.Fatal(err)
	}
}

func TestAdminQuotaLateResponseUsesLatestSnapshot(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Second)
	reset := at.Add(time.Hour)
	for _, result := range []string{"older", "failed"} {
		t.Run(result, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			backend := &accountQuotaBackend{quota: func(string, bool) (protocol.Object, error) {
				if calls.Add(1) == 1 {
					close(entered)
					<-release
					if result == "failed" {
						return nil, errors.New("quota unavailable")
					}
					return weeklyQuotaSummary(at.Add(-time.Minute), reset, 20), nil
				}
				return weeklyQuotaSummary(at, reset, 30), nil
			}}
			g := newTestServer(t, backend, config.Defaults(), nil)
			accounts, err := g.manager.List()
			if err != nil {
				t.Fatal(err)
			}
			read := func() protocol.Object { return g.server.accountQuota(t.Context(), accounts[0], true) }
			late := make(chan protocol.Object, 1)
			go func() { late <- read() }()
			<-entered
			fresh := read()
			close(release)
			got := <-late
			for _, q := range []protocol.Object{fresh, got} {
				ws := q["windows"].([]state.QuotaWindow)
				if q["fetched_at"] != at.Format(time.RFC3339) || len(ws) != 1 || ws[0].UsedPercent == nil || *ws[0].UsedPercent != 30 {
					t.Fatalf("expected latest reading: %v", q)
				}
			}
			stored, err := g.store.LatestQuota(g.account)
			if err != nil || !stored.FetchedAt.Equal(at) {
				t.Fatalf("stored snapshot: %v, %v", stored, err)
			}
			if (got["stale"] == true) != (result == "failed") || (got["error"] != nil) != (result == "failed") {
				t.Fatalf("wrong refresh status: %v", got)
			}
		})
	}
}

func TestAdminQuotaCachedReadingIncludesLaterUsage(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Second).Add(-5 * time.Minute)
	reset := at.Add(time.Hour)
	summary := weeklyQuotaSummary(at, reset, 25)
	g := newTestServer(t, &accountQuotaBackend{quota: func(_ string, force bool) (protocol.Object, error) {
		if force {
			return nil, errors.New("quota unavailable")
		}
		return summary, nil
	}}, config.Defaults(), nil)
	installQuotaPrices(t, g)
	read := func(method, path string) protocol.Object {
		t.Helper()
		return objectResponse(t, g.request(t, method, path, nil))["accounts"].([]any)[0].(protocol.Object)
	}
	for i, delta := range []time.Duration{-time.Minute, time.Minute} {
		if err := g.store.RecordUsage(state.UsageEvent{ID: delta.String(), Account: g.account, Model: "gemini-test", At: at.Add(delta), Input: 1_000_000}); err != nil {
			t.Fatal(err)
		}
		account := read("GET", "/admin/quotas")
		w := account["windows"].([]any)[0].(protocol.Object)
		if account["fetched_at"] != summary["fetched_at"] || w["used_percent"] != 25.0 || w["used_usd"] != float64(i+1) || w["tokens"] != float64(i+1)*1e6 {
			t.Fatalf("cached quota after %d calls: %v", i+1, account)
		}
	}

	// A pre-upgrade cache stored only the first duplicate in Windows.
	at = at.Add(2 * time.Minute)
	legacy := state.QuotaSnapshot{FetchedAt: at, Summary: weeklyQuotaSummary(at, reset, 30, 20), Windows: quotaWindows(weeklyQuotaSummary(at, reset, 30), nil)}
	if err := g.store.SaveQuota(g.account, legacy); err != nil {
		t.Fatal(err)
	}
	account := read("POST", "/admin/quotas/refresh")
	ws := account["windows"].([]any)
	w := ws[0].(protocol.Object)
	buckets := account["groups"].([]any)[0].(protocol.Object)["buckets"].([]any)
	if account["stale"] != true || len(buckets) != 2 || len(ws) != 1 || w["conflict"] != true || w["used_percent"] != nil || w["limit_usd"] != nil || w["used_usd"] != 2.0 {
		t.Fatalf("legacy fallback should retain only the ledger and raw details: %v", account)
	}
}

func TestAdminQuotasPreserveNativeMetadataAndIsolateAccountFailure(t *testing.T) {
	g := newTestServer(t, nil, config.Defaults(), nil)
	second, err := g.manager.Import(context.Background(), strings.NewReader(`{"id_token_email":"second@example.test","token":{"access_token":"second-access","refresh_token":"second-refresh","expiry":"2099-01-01T00:00:00Z"}}`), false)
	if err != nil {
		t.Fatal(err)
	}
	var regular, forced atomic.Int32
	g.server.factory = func(c protocol.Credentials) protocol.Backend {
		return &accountQuotaBackend{id: c.Identity().ID, quota: func(id string, force bool) (protocol.Object, error) {
			if force {
				forced.Add(1)
			} else {
				regular.Add(1)
			}
			if id == second.ID {
				return nil, errors.New("second account quota unavailable")
			}
			return protocol.Object{
				"fetched_at": "2026-12-12T12:00:00Z", "description": "Native description",
				"groups":              []any{protocol.Object{"display_name": "Server group", "description": "Group detail", "buckets": []any{protocol.Object{"remaining_percent": 0, "remaining_percent_display": "0.00"}}}},
				"modelAvailabilities": []any{protocol.Object{"model": "fixture-model"}},
				"bankedResets":        protocol.Object{"count": 2},
			}, nil
		}}
	}
	for _, request := range []struct{ method, path string }{{"GET", "/admin/quotas"}, {"POST", "/admin/quotas/refresh"}} {
		result := objectResponse(t, g.request(t, request.method, request.path, nil))
		accounts := result["accounts"].([]any)
		if len(accounts) != 2 {
			t.Fatalf("missing signed-in accounts: %v", result)
		}
		for _, raw := range accounts {
			account := raw.(map[string]any)
			if account["account_id"] == second.ID {
				if account["error"] != "second account quota unavailable" || account["groups"] != nil {
					t.Fatalf("account error was mixed with another balance: %v", account)
				}
			} else if account["account_id"] != g.account || account["description"] != "Native description" || account["modelAvailabilities"] == nil || account["bankedResets"] == nil {
				t.Fatalf("native summary metadata lost: %v", account)
			}
		}
	}
	if regular.Load() != 2 || forced.Load() != 2 {
		t.Fatalf("wrong refresh dispatch: normal %d forced %d", regular.Load(), forced.Load())
	}
}
