package wire

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestQuotaSummaryReturnsRemainingPercentAndResetTime(t *testing.T) {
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
		_ = json.NewEncoder(w).Encode(map[string]any{
			"groups": []any{
				map[string]any{
					"displayName": "Gemini Models",
					"buckets": []any{
						map[string]any{
							"bucketId": "gemini-5h", "window": "5h",
							"remainingFraction": 0.9798726, "resetTime": "2026-12-12T18:00:00Z",
						},
					},
				},
			},
		})
	}))
	defer server.Close()
	auth := credentials()
	auth.token = "fixture-access-token"
	client := NewClient(auth, Options{BaseURL: server.URL})
	quota, err := client.Quota(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	groups := array(quota["groups"])
	if len(groups) != 1 {
		t.Fatalf("groups=%#v", groups)
	}
	buckets := array(object(groups[0])["buckets"])
	if len(buckets) != 1 {
		t.Fatalf("buckets=%#v", buckets)
	}
	bucket := object(buckets[0])
	if bucket["remaining_percent"] != 98 {
		t.Fatalf("remaining_percent=%v", bucket["remaining_percent"])
	}
	if bucket["reset_time"] != "2026-12-12T18:00:00Z" {
		t.Fatalf("reset_time=%v", bucket["reset_time"])
	}
}
