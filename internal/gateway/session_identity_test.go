package gateway

import (
	"context"
	"errors"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

func TestPrepareSessionIdentityDoesNotTreatClientAffinityAsConversationID(t *testing.T) {
	tests := []struct {
		name     string
		header   string
		cacheKey string
		want     string
	}{
		{name: "generic X-Session-ID is not authoritative", header: "X-Session-ID"},
		{name: "generic Session-ID is not authoritative", header: "Session-ID"},
		{name: "prompt cache key is not conversation identity", cacheKey: "cache-affinity-123"},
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
				if seed.Hint.ClientSessionID != tc.want {
					t.Fatalf("client session ID = %q, want %q", seed.Hint.ClientSessionID, tc.want)
				}
				if seed.Hint.ConversationID == tc.want {
					t.Fatal("external client session ID leaked into native conversation ID")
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
	if seed.Hint.ClientSessionID != "metadata-session" {
		t.Fatalf("client session ID = %q, want metadata-session", seed.Hint.ClientSessionID)
	}
	if seed.Hint.ConversationID == "metadata-session" {
		t.Fatal("external client session ID leaked into native conversation ID")
	}
}

func TestConcurrentFirstClientSessionRequestsShareOneNativeIdentity(t *testing.T) {
	s := &Server{cfg: config.Defaults(), sessions: map[string]sessionState{}}
	req := responses.Request{Metadata: map[string]string{"agp_session_id": "external-thread"}}
	const count = 24
	seeds := make([]sessionSeed, count)
	for i := range seeds {
		var err error
		seeds[i], err = prepareSessionIdentity(httptest.NewRequest("POST", "/v1/responses", nil), req, sessionHint{}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	results := make(chan sessionHint, count)
	var wg sync.WaitGroup
	for _, seed := range seeds {
		wg.Add(1)
		go func(seed sessionSeed) {
			defer wg.Done()
			hint, err := s.commitSessionIdentity(context.Background(), req, "account-a", seed, protocol.Model{ID: "fixture", IsGemini: true})
			if err != nil {
				t.Error(err)
				return
			}
			results <- hint
		}(seed)
	}
	wg.Wait()
	close(results)
	conversation, trajectory := "", ""
	invocations := map[int32]bool{}
	for hint := range results {
		if conversation == "" {
			conversation, trajectory = hint.ConversationID, hint.TrajectoryID
		}
		if hint.ConversationID != conversation || hint.TrajectoryID != trajectory || hint.ClientSessionID != "external-thread" {
			t.Fatalf("concurrent first requests split the native session: %#v", hint)
		}
		invocations[hint.Invocation] = true
	}
	if conversation == "external-thread" || len(invocations) != count {
		t.Fatalf("native identity or invocation allocation incorrect: %q %#v", conversation, invocations)
	}
	for i := range count {
		if !invocations[int32(i)] {
			t.Fatalf("missing invocation %d", i)
		}
	}
	otherSeed, err := prepareSessionIdentity(httptest.NewRequest("POST", "/v1/responses", nil), req, sessionHint{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.commitSessionIdentity(context.Background(), req, "account-b", otherSeed, protocol.Model{ID: "fixture", IsGemini: true})
	if err != nil {
		t.Fatal(err)
	}
	if other.ConversationID == conversation || other.TrajectoryID == trajectory || other.Invocation != 0 {
		t.Fatal("client session crossed account scope")
	}
}

func TestPortableParentUsesDispatchedInMemorySessionAndInheritsRoot(t *testing.T) {
	s := &Server{cfg: config.Defaults(), sessions: map[string]sessionState{}}
	parentRequest := responses.Request{Metadata: map[string]string{"agp_session_id": "parent"}}
	r := httptest.NewRequest("POST", "/v1/responses", nil)
	parent, err := s.sessionIdentity(r, parentRequest, "account", sessionHint{}, nil, protocol.Model{ID: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	childRequest := responses.Request{Metadata: map[string]string{"agp_session_id": "child", "agp_parent_session_id": "parent"}}
	child, err := s.sessionIdentity(r, childRequest, "account", sessionHint{}, nil, protocol.Model{ID: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if child.ConversationID == parent.ConversationID || child.ParentCascadeID != parent.ConversationID || child.RootCascadeID != parent.RootCascadeID {
		t.Fatalf("child lineage incorrect: parent=%#v child=%#v", parent, child)
	}
}

func TestInMemoryClientSessionExpiresBeforeReuseOrParentLookup(t *testing.T) {
	s := &Server{cfg: config.Defaults(), sessions: map[string]sessionState{}}
	s.cfg.ResponseTTLHours = 1
	r := httptest.NewRequest("POST", "/v1/responses", nil)
	req := responses.Request{Metadata: map[string]string{"agp_session_id": "client"}}
	first, err := s.sessionIdentity(r, req, "account", sessionHint{}, nil, protocol.Model{ID: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	key := "account\x00" + first.ConversationID
	expired := s.sessions[key]
	expired.UpdatedAt = time.Now().Add(-2 * time.Hour)
	s.sessions[key] = expired
	if _, err := s.lookupClientSession("account", "client"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("expired in-memory parent remained available: %v", err)
	}
	second, err := s.sessionIdentity(r, req, "account", sessionHint{}, nil, protocol.Model{ID: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if second.ConversationID == first.ConversationID || second.Invocation != 0 {
		t.Fatal("expired client session was reused")
	}
	currentKey := "account\x00" + second.ConversationID
	expired = s.sessions[currentKey]
	expired.UpdatedAt = time.Now().Add(-2 * time.Hour)
	s.sessions[currentKey] = expired
	third, err := s.sessionIdentity(r, req, "account", sessionHint{}, nil, protocol.Model{ID: "fixture"})
	if err != nil || third.ConversationID == second.ConversationID || third.Invocation != 0 {
		t.Fatalf("dispatch did not expire in-memory session: %#v %v", third, err)
	}
}

func TestOldReplayHintCannotRewindSavedSessionAfterRestart(t *testing.T) {
	db, err := state.Open(t.TempDir(), state.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Save(&state.Record{
		ID: "resp_latest", AccountID: "account", Stored: true,
		ClientSessionID: "client", ConversationID: "native", TrajectoryID: "trajectory", RootCascadeID: "native",
		Invocation: 7, ModelUsage: map[string]string{"used_claude": "true", "used_claude_conservative": "true", "used_non_gemini_model": "true"},
	}); err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: config.Defaults(), store: db, sessions: map[string]sessionState{}}
	req := responses.Request{Metadata: map[string]string{"agp_session_id": "client"}}
	oldHint := sessionHint{ClientSessionID: "client", ConversationID: "native", TrajectoryID: "trajectory", RootCascadeID: "native", Invocation: 1, ModelUsage: map[string]string{"used_claude": "false"}}
	hint, err := s.sessionIdentity(httptest.NewRequest("POST", "/v1/responses", nil), req, "account", oldHint, nil, protocol.Model{ID: "gemini", IsGemini: true})
	if err != nil {
		t.Fatal(err)
	}
	if hint.Invocation != 8 || hint.ConversationID != "native" || hint.TrajectoryID != "trajectory" {
		t.Fatalf("old replay rewound saved dispatch identity: %#v", hint)
	}
	assertFamilyUsage(t, hint.ModelUsage, "true")
}
