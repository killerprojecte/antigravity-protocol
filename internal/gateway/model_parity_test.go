package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

func TestModelFamilyHistorySurvivesSessionRecordAndCapsule(t *testing.T) {
	s := &Server{cfg: config.Defaults(), sessions: map[string]sessionState{}}
	r := httptest.NewRequest("POST", "http://127.0.0.1/v1/responses", nil)
	request := responses.Request{Metadata: map[string]string{"agp_session_id": "same-conversation"}}
	anthropic := protocol.Model{ID: "looks-like-gemini", Raw: protocol.Object{"apiProvider": 26, "modelProvider": 2}}
	google := protocol.Model{ID: "gemini-flash", IsGemini: true, Raw: protocol.Object{"apiProvider": 0, "modelProvider": 4}}
	first, e := s.sessionIdentity(r, request, "account", sessionHint{}, nil, anthropic)
	if e != nil {
		t.Fatal(e)
	}
	second, e := s.sessionIdentity(r, request, "account", sessionHint{}, nil, google)
	if e != nil {
		t.Fatal(e)
	}
	for _, label := range []string{"used_claude", "used_claude_conservative", "used_non_gemini_model"} {
		if first.ModelUsage[label] != "true" || second.ModelUsage[label] != "true" {
			t.Fatalf("family history was lost: %#v -> %#v", first.ModelUsage, second.ModelUsage)
		}
	}
	db, e := state.Open(t.TempDir(), state.Options{})
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	record := &state.Record{ID: "resp_usage", AccountID: "account", Stored: true, Response: protocol.Object{"status": "completed"}, ConversationID: second.ConversationID, TrajectoryID: second.TrajectoryID, RootCascadeID: second.RootCascadeID, Invocation: second.Invocation, ModelUsage: second.ModelUsage}
	if e = db.Save(record); e != nil {
		t.Fatal(e)
	}
	restored, e := db.Get(record.ID)
	if e != nil {
		t.Fatal(e)
	}
	codec := &capsuleCodec{store: db, account: "account", hint: hintFrom(restored)}
	sealed, e := codec.Encode(responses.Capsule{Version: 1, Model: google.ID})
	if e != nil {
		t.Fatal(e)
	}
	reopened := &capsuleCodec{store: db, account: "account"}
	if _, e = reopened.Decode(sealed); e != nil {
		t.Fatal(e)
	}
	freshServer := &Server{cfg: config.Defaults(), sessions: map[string]sessionState{}}
	third, e := freshServer.sessionIdentity(r, request, "account", reopened.hint, nil, google)
	if e != nil {
		t.Fatal(e)
	}
	for _, label := range []string{"used_claude", "used_claude_conservative", "used_non_gemini_model"} {
		if third.ModelUsage[label] != "true" {
			t.Fatalf("capsule lost %s", label)
		}
	}
	if third.TrajectoryID != first.TrajectoryID {
		t.Fatal("trajectory changed after state recovery")
	}
}

func TestLegacyModelHistoryUsesNativeConservativeDefaults(t *testing.T) {
	s := &Server{cfg: config.Defaults(), sessions: map[string]sessionState{}}
	r := httptest.NewRequest("POST", "http://127.0.0.1/v1/responses", nil)
	hint := sessionHint{ConversationID: "legacy", TrajectoryID: "trajectory", RootCascadeID: "legacy"}
	got, e := s.sessionIdentity(r, responses.Request{}, "account", hint, nil, protocol.Model{ID: "gemini", IsGemini: true, Raw: protocol.Object{"modelProvider": 4}})
	if e != nil {
		t.Fatal(e)
	}
	if got.ModelUsage["used_claude"] != "false" || got.ModelUsage["used_claude_conservative"] != "true" || got.ModelUsage["used_non_gemini_model"] != "true" {
		t.Fatal(got.ModelUsage)
	}
}

type familyParityBackend struct{ mockBackend }

func (*familyParityBackend) Models(context.Context) ([]protocol.Model, error) {
	return []protocol.Model{
		{ID: "anthropic-model", SupportsThinking: true, Raw: protocol.Object{"apiProvider": 26, "modelProvider": 3}},
		{ID: "google-model", SupportsThinking: true, IsGemini: true, Raw: protocol.Object{"apiProvider": 0, "modelProvider": 4}},
	}, nil
}

func assertFamilyUsage(t *testing.T, got map[string]string, want string) {
	t.Helper()
	for _, key := range []string{"used_claude", "used_claude_conservative", "used_non_gemini_model"} {
		if got[key] != want {
			t.Errorf("%s=%q; want %s", key, got[key], want)
		}
	}
}

func TestModelUsageAdvancesOnlyWhenHTTPRequestsReachBackend(t *testing.T) {
	requests := make(chan protocol.GenerateRequest, 3)
	b := &familyParityBackend{mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		requests <- protocol.Clone(*req)
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "reasoning", "thought": true, "thoughtSignature": "c2ln"}, {"text": "ok"}}, FinishReason: "STOP"}}})
	}}}
	cfg := config.Defaults()
	cfg.MaxRequestBytes = 4096
	g := newTestServer(t, b, cfg, nil)
	// The incoming HTTP body fits, but conversion adds enough native metadata to
	// exceed the assembled-context limit. This is after identity validation and
	// must not mark this never-dispatched Anthropic model as used.
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "anthropic-model", "input": strings.Repeat("x", 3700), "metadata": protocol.Object{"agp_session_id": "family-session"}})
	rejected := objectResponse(t, r)
	if r.StatusCode != http.StatusRequestEntityTooLarge || rejected["error"].(map[string]any)["code"] != "context_too_large" {
		t.Fatalf("expected assembled-context rejection: status=%d response=%v", r.StatusCode, rejected)
	}
	select {
	case <-requests:
		t.Fatal("locally rejected request reached the backend")
	default:
	}
	trajectory := ""
	for i, model := range []string{"google-model", "anthropic-model", "google-model"} {
		r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": model, "input": "new model context", "metadata": protocol.Object{"agp_session_id": "family-session"}})
		response := objectResponse(t, r)
		if r.StatusCode != http.StatusOK {
			t.Fatal(r.StatusCode, response)
		}
		native := <-requests
		want := "true"
		if i == 0 {
			want = "false"
			trajectory = native.TrajectoryID
		}
		assertFamilyUsage(t, native.Labels, want)
		if native.Invocation != int32(i) || native.TrajectoryID == "" || native.TrajectoryID != trajectory {
			t.Fatalf("dispatch identity changed: round=%d invocation=%d trajectory=%q", i, native.Invocation, native.TrajectoryID)
		}
		record, err := g.store.Get(response["id"].(string))
		if err != nil {
			t.Fatal(err)
		}
		assertFamilyUsage(t, record.ModelUsage, want)
		if record.Invocation != native.Invocation || record.TrajectoryID != native.TrajectoryID {
			t.Fatal("saved record did not receive the dispatch identity")
		}
		foundCapsule := false
		for _, item := range response["output"].([]any) {
			value := item.(map[string]any)
			if value["type"] != "reasoning" {
				continue
			}
			codec := &capsuleCodec{store: g.store, account: g.account, promptBinding: g.server.promptBridgeBinding()}
			if _, err = codec.Decode(value["encrypted_content"].(string)); err != nil {
				t.Fatal(err)
			}
			assertFamilyUsage(t, codec.hint.ModelUsage, want)
			if codec.hint.Invocation != native.Invocation || codec.hint.TrajectoryID != native.TrajectoryID {
				t.Fatal("reasoning capsule retained the pre-dispatch seed")
			}
			foundCapsule = true
		}
		if !foundCapsule {
			t.Fatal("signed native reasoning did not produce a session capsule")
		}
	}
}

func TestQueuedCancellationDoesNotAdvanceModelUsage(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	requests := make(chan protocol.GenerateRequest, 2)
	b := &familyParityBackend{mockBackend{generate: func(ctx context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		isBlocker := false
		for _, content := range protocol.Clone(req.Contents) {
			if parts, ok := content["parts"].([]any); ok {
				for _, value := range parts {
					if part, ok := value.(map[string]any); ok && part["text"] == "wait" {
						isBlocker = true
					}
				}
			}
		}
		if isBlocker {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		} else {
			requests <- protocol.Clone(*req)
		}
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "ok"}}, FinishReason: "STOP"}}})
	}}}
	cfg := config.Defaults()
	cfg.MaxConcurrency = 1
	g := newTestServer(t, b, cfg, nil)
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "google-model", "input": "wait", "metadata": protocol.Object{"agp_session_id": "blocker"}, "background": true})
	blocker := objectResponse(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode, blocker)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("execution slot was not occupied")
	}
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "anthropic-model", "input": "queued", "metadata": protocol.Object{"agp_session_id": "queued-session"}, "background": true})
	queued := objectResponse(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode, queued)
	}
	r = g.request(t, "POST", "/v1/responses/"+queued["id"].(string)+"/cancel", protocol.Object{})
	cancelled := objectResponse(t, r)
	if r.StatusCode != http.StatusOK || cancelled["status"] != "cancelled" {
		t.Fatal(r.StatusCode, cancelled)
	}
	select {
	case <-requests:
		t.Fatal("cancelled queued request reached the backend")
	default:
	}
	releaseOnce.Do(func() { close(release) })
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "google-model", "input": "first dispatched turn", "metadata": protocol.Object{"agp_session_id": "queued-session"}})
	response := objectResponse(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode, response)
	}
	native := <-requests
	assertFamilyUsage(t, native.Labels, "false")
	if native.Invocation != 0 {
		t.Fatalf("queued cancellation consumed an invocation: %d", native.Invocation)
	}
}

func TestBackgroundPersistenceFailureDoesNotAdvanceModelUsage(t *testing.T) {
	called := make(chan struct{}, 1)
	b := &familyParityBackend{mockBackend{generate: func(context.Context, *protocol.GenerateRequest, func(protocol.Chunk) error) (*protocol.Usage, error) {
		called <- struct{}{}
		return nil, nil
	}}}
	g := newTestServer(t, b, config.Defaults(), nil)
	if err := g.store.Close(); err != nil {
		t.Fatal(err)
	}
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "anthropic-model", "input": "hello", "metadata": protocol.Object{"agp_session_id": "save-failed"}, "background": true})
	response := objectResponse(t, r)
	if r.StatusCode < 500 || r.StatusCode >= 600 {
		t.Fatal(r.StatusCode, response)
	}
	select {
	case <-called:
		t.Fatal("unpersisted background task reached the backend")
	default:
	}
	g.server.mu.Lock()
	defer g.server.mu.Unlock()
	if len(g.server.sessions) != 0 {
		t.Fatal("failed background admission changed session history")
	}
}

func TestConcurrentSessionDispatchRetainsCumulativeModelUsage(t *testing.T) {
	s := &Server{cfg: config.Defaults(), sessions: map[string]sessionState{}}
	seed := sessionSeed{Hint: sessionHint{ConversationID: "shared-session"}}
	models, _ := new(familyParityBackend).Models(context.Background())
	results := make(chan sessionHint, len(models))
	var wg sync.WaitGroup
	for _, model := range models {
		wg.Add(1)
		go func(model protocol.Model) {
			defer wg.Done()
			hint, err := s.commitSessionIdentity(context.Background(), responses.Request{}, "account", seed, model)
			if err != nil {
				t.Error(err)
				return
			}
			results <- hint
		}(model)
	}
	wg.Wait()
	close(results)
	invocations := map[int32]bool{}
	trajectory := ""
	for hint := range results {
		invocations[hint.Invocation] = true
		if trajectory == "" {
			trajectory = hint.TrajectoryID
		} else if trajectory != hint.TrajectoryID {
			t.Fatal("concurrent first requests split the trajectory")
		}
	}
	if len(invocations) != 2 || !invocations[0] || !invocations[1] {
		t.Fatalf("concurrent invocation allocation=%v", invocations)
	}
	assertFamilyUsage(t, s.sessions["account\x00shared-session"].Hint.ModelUsage, "true")
}

func TestDispatchedBackendFailureRetainsModelUsage(t *testing.T) {
	requests := make(chan protocol.GenerateRequest, 2)
	b := &familyParityBackend{mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		requests <- protocol.Clone(*req)
		if req.Model.ID == "anthropic-model" {
			return nil, &protocol.Error{Status: 503, Code: "UNAVAILABLE", Message: "fixture upstream failure"}
		}
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "ok"}}, FinishReason: "STOP"}}})
	}}}
	g := newTestServer(t, b, config.Defaults(), nil)
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "anthropic-model", "input": "hello", "metadata": protocol.Object{"agp_session_id": "failed-upstream"}})
	response := objectResponse(t, r)
	if r.StatusCode != http.StatusServiceUnavailable {
		t.Fatal(r.StatusCode, response)
	}
	first := <-requests
	assertFamilyUsage(t, first.Labels, "true")
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "google-model", "input": "new context", "metadata": protocol.Object{"agp_session_id": "failed-upstream"}})
	response = objectResponse(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode, response)
	}
	second := <-requests
	assertFamilyUsage(t, second.Labels, "true")
	if first.TrajectoryID != second.TrajectoryID || second.Invocation != 1 {
		t.Fatal("dispatched failed inference was rolled back")
	}
}
