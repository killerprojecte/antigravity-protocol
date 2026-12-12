package wire

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func TestQuotaSummaryParsesNativeGroupsWindowsAndMissingValues(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1internal:retrieveUserQuotaSummary" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Fatalf("method=%s", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer fixture-access-token" {
			t.Fatalf("missing bearer token")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["project"] != "fixture-project" {
			t.Fatalf("project=%v", body["project"])
		}
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"groups": []any{
				map[string]any{
					"displayName": "Gemini Models",
					"buckets": []any{
						map[string]any{
							"bucketId":           "gemini-5h",
							"displayName":        "Gemini 5-hour",
							"refreshWindowLabel": "5h",
							"remainingFraction":  0.9798726,
							"resetTime":          "2026-12-12T18:00:00Z",
						},
						map[string]any{
							"bucketId":           "gemini-week",
							"refreshWindowLabel": "weekly",
							"resetTime":          "2026-12-19T00:00:00Z",
						},
					},
				},
			},
			"description": "Quota summary fixture",
			"modelAvailabilities": []any{
				map[string]any{"modelId": "gemini-test"},
			},
			"bankedResets": []any{
				map[string]any{"resetTime": "2026-12-13T00:00:00Z"},
			},
		})
	}))
	defer server.Close()
	auth := credentials()
	auth.token = "fixture-access-token"
	client := NewClient(auth, Options{BaseURL: server.URL, SkipDiscovery: true, Models: []protocol.Model{testModel()}})
	quota, err := client.Quota(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	groups := array(quota["groups"])
	if len(groups) != 1 {
		t.Fatalf("groups=%#v", groups)
	}
	buckets := array(object(groups[0])["buckets"])
	if len(buckets) != 2 {
		t.Fatalf("buckets=%#v", buckets)
	}
	first := object(buckets[0])
	if first["window"] != "5h" || first["remaining_percent"] != 98 {
		t.Fatalf("5h bucket=%#v", first)
	}
	second := object(buckets[1])
	if second["window"] != "weekly" {
		t.Fatalf("weekly bucket=%#v", second)
	}
	if _, exists := second["remaining_percent"]; exists {
		t.Fatal("missing remainingFraction must not be rendered as 0%")
	}
	if quota["description"] != "Quota summary fixture" || len(array(quota["modelAvailabilities"])) != 1 || len(array(quota["bankedResets"])) != 1 {
		t.Fatalf("native summary metadata was discarded: %#v", quota)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls=%d", calls.Load())
	}
	// Native quota snapshots are cached per account client; force refresh bypasses it.
	if _, err := client.Quota(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("cached quota made another request: calls=%d", calls.Load())
	}
	if _, err := client.RefreshQuota(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("forced quota refresh calls=%d", calls.Load())
	}
	if client.quotaAt.After(time.Now().Add(time.Second)) {
		t.Fatal("quota timestamp is in the future")
	}
}

func TestQuotaSummaryDuplicateWindowIsAmbiguousNotZero(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"groups": []any{
				map[string]any{
					"displayName": "Gemini",
					"buckets": []any{
						map[string]any{"bucketId": "a", "window": "5h", "remainingFraction": 0.5},
						map[string]any{"bucketId": "b", "refreshWindowLabel": "5h", "remainingFraction": 0.2},
					},
				},
			},
		})
	}))
	defer server.Close()
	auth := credentials()
	client := NewClient(auth, Options{BaseURL: server.URL, SkipDiscovery: true, Models: []protocol.Model{testModel()}})
	quota, err := client.Quota(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	buckets := array(object(array(quota["groups"])[0])["buckets"])
	for _, raw := range buckets {
		bucket := object(raw)
		if bucket["ambiguous"] != true {
			t.Fatalf("duplicate window not marked ambiguous: %#v", bucket)
		}
		if _, exists := bucket["remaining_percent"]; exists {
			t.Fatalf("ambiguous quota must not expose guessed percentage: %#v", bucket)
		}
	}
}
