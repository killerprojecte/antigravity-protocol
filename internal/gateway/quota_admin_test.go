package gateway

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type accountQuotaBackend struct {
	mockBackend
	id    string
	quota func(string, bool) (protocol.Object, error)
}

func (b *accountQuotaBackend) QuotaWithRefresh(_ context.Context, force bool) (protocol.Object, error) {
	return b.quota(b.id, force)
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
