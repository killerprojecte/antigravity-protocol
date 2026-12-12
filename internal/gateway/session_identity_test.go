package gateway

import (
	"net/http/httptest"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/responses"
)

func TestPrepareSessionIdentityDoesNotTreatClientAffinityAsConversationID(t *testing.T) {
	tests := []struct {
		name       string
		header     string
		cacheKey   string
		want       string
	}{
		{name: "generic session header is not authoritative", header: "X-Session-ID", want: ""},
		{name: "generic Session-ID is not authoritative", header: "Session-ID", want: ""},
		{name: "prompt cache key is not conversation identity", cacheKey: "cache-affinity-123", want: ""},
		{name: "gateway session header is explicit", header: "X-Agp-Session-ID", want: "agp-session-123"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/v1/responses", nil)
			if tc.header != "" {
				value := "client-affinity-123"
				if tc.header == "X-Agp-Session-ID" {
					value = "agp-session-123"
				}
				r.Header.Set(tc.header, value)
			}
			req := responses.Request{PromptCacheKey: tc.cacheKey}
			seed, err := prepareSessionIdentity(r, req, sessionHint{}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != "" {
				if seed.Hint.ConversationID != tc.want {
					t.Fatalf("conversation ID = %q, want %q", seed.Hint.ConversationID, tc.want)
				}
				return
			}
			if seed.Hint.ConversationID == "client-affinity-123" || seed.Hint.ConversationID == tc.cacheKey {
				t.Fatalf("cache affinity leaked into native conversation ID: %q", seed.Hint.ConversationID)
			}
			if seed.Hint.ConversationID == "" {
				t.Fatal("expected generated native conversation ID")
			}
		})
	}
}

func TestPrepareSessionIdentityMetadataTakesPrecedenceOverGatewayHeader(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/responses", nil)
	r.Header.Set("X-Agp-Session-ID", "header-session")
	req := responses.Request{Metadata: map[string]string{"agp_session_id": "metadata-session"}}
	seed, err := prepareSessionIdentity(r, req, sessionHint{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if seed.Hint.ConversationID != "metadata-session" {
		t.Fatalf("conversation ID = %q, want metadata-session", seed.Hint.ConversationID)
	}
}
