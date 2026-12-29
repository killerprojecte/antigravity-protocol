package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/auth"
	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
	"github.com/killerprojecte/antigravity-protocol/internal/testutil"
)

const testKey = "gateway-fixture-key"

type mockBackend struct {
	generate func(context.Context, *protocol.GenerateRequest, func(protocol.Chunk) error) (*protocol.Usage, error)
}

func (b *mockBackend) Models(context.Context) ([]protocol.Model, error) {
	return []protocol.Model{{ID: "fixture-model", SupportsThinking: true, ThinkingLevel: 3, IsGemini: true, MaxOutputTokens: 1024, MaxInputTokens: 100000}}, nil
}
func (b *mockBackend) Generate(ctx context.Context, r *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
	return b.generate(ctx, r, emit)
}

type testServer struct {
	server  *Server
	http    *httptest.Server
	manager *auth.Manager
	store   *state.Store
	account string
}

func newTestServer(t *testing.T, b protocol.Backend, cfg config.Config, manager *auth.Manager) *testServer {
	t.Helper()
	dir := testutil.TempDir(t)
	if manager == nil {
		var e error
		manager, e = auth.OpenManager(dir, auth.Options{})
		if e != nil {
			t.Fatal(e)
		}
		_, e = manager.Import(context.Background(), strings.NewReader(`{"id_token_email":"fixture@example.test","token":{"access_token":"fixture-access","refresh_token":"fixture-refresh","expiry":"2099-01-01T00:00:00Z"}}`), true)
		if e != nil {
			t.Fatal(e)
		}
	}
	store, e := state.Open(dir, state.Options{})
	if e != nil {
		t.Fatal(e)
	}
	cfg.StateDir = dir
	cfg.APIKey = testKey
	opts := Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if b != nil {
		opts.BackendFactory = func(protocol.Credentials) protocol.Backend { return b }
	}
	s, e := New(cfg, manager, store, opts)
	if e != nil {
		store.Close()
		t.Fatal(e)
	}
	srv := httptest.NewServer(s)
	id, e := manager.DefaultID()
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
		srv.Close()
		_ = store.Close()
	})
	return &testServer{server: s, http: srv, manager: manager, store: store, account: id}
}
func (g *testServer) request(t *testing.T, method, path string, body any) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, e := json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
		r = bytes.NewReader(b)
	}
	req, e := http.NewRequest(method, g.http.URL+path, r)
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Authorization", "Bearer "+testKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Agp-Admin", "1")
	resp, e := g.http.Client().Do(req)
	if e != nil {
		t.Fatal(e)
	}
	return resp
}
func objectResponse(t *testing.T, r *http.Response) protocol.Object {
	t.Helper()
	defer r.Body.Close()
	var o protocol.Object
	if e := json.NewDecoder(r.Body).Decode(&o); e != nil {
		t.Fatal(e)
	}
	return o
}
func fixtureTools() []protocol.Object {
	return []protocol.Object{{"type": "function", "name": "echo", "description": "Echo text", "parameters": protocol.Object{"type": "object", "properties": protocol.Object{"text": protocol.Object{"type": "string"}}, "required": []any{"text"}}}}
}

func TestOAuthToNativeToolLoopThroughHTTP(t *testing.T) {
	var refreshes, rounds atomic.Int32
	var mu sync.Mutex
	var bodies []protocol.Object
	signature := base64.StdEncoding.EncodeToString([]byte("native-opaque-fixture-signature"))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			if e := r.ParseForm(); e != nil {
				t.Error(e)
			}
			if r.Header.Get("Authorization") != "" {
				t.Error("OAuth used Authorization")
			}
			if r.Form.Get("client_secret") == "" || r.Form.Get("client_id") != auth.ConsumerClientID {
				t.Error("OAuth installed client mismatch")
			}
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				if r.Form.Get("code_verifier") == "" {
					t.Error("missing PKCE")
				}
				fmt.Fprint(w, `{"access_token":"initial-access","refresh_token":"initial-refresh","expires_in":1,"token_type":"Bearer"}`)
			case "refresh_token":
				refreshes.Add(1)
				if r.Form.Has("scope") {
					t.Error("consumer refresh added scope")
				}
				fmt.Fprint(w, `{"access_token":"refreshed-access","refresh_token":"rotated-refresh","expires_in":3600,"token_type":"Bearer"}`)
			default:
				t.Error("unexpected grant")
			}
			return
		}
		if r.URL.Path == "/userinfo" {
			fmt.Fprint(w, `{"id":"fixture-user","email":"fixture@example.test","name":"Fixture"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer refreshed-access" {
			t.Errorf("inference/controlplane token mismatch: %s", r.URL.Path)
		}
		if r.ProtoMajor != 1 {
			t.Error("native transport used HTTP2")
		}
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "antigravity/cli/"+NativeVersion+" (") {
			t.Error("native UA missing")
		}
		if r.Header.Get("X-Goog-User-Project") != "" {
			t.Error("discovered body project leaked to quota header")
		}
		switch r.URL.Path {
		case "/v1internal:listExperiments":
			fmt.Fprint(w, `{}`)
		case "/v1internal:loadCodeAssist":
			fmt.Fprint(w, `{"cloudaicompanionProject":"fixture-project","currentTier":{"id":"standard-tier"},"paidTier":{"id":"standard-tier"}}`)
		case "/v1internal:fetchAvailableModels":
			fmt.Fprint(w, `{"models":{"fixture-model":{"displayName":"Fixture","supportsThinking":true,"thinkingLevel":3,"maxOutputTokens":1024,"maxTokens":100000}},"agentModelSorts":[{"displayName":"Fixture","groups":[{"displayName":"Fixture","modelIds":["fixture-model"]}]}]}`)
		case "/v1internal:streamGenerateContent":
			if r.URL.Query().Get("alt") != "sse" {
				t.Error("missing alt=sse")
			}
			var body protocol.Object
			if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
				t.Error(e)
			}
			mu.Lock()
			bodies = append(bodies, body)
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			if rounds.Add(1) == 1 {
				parts := []protocol.Object{{"thought": true, "text": "I should call echo."}, {"functionCall": protocol.Object{"id": "native_call_1", "name": "echo", "args": protocol.Object{"text": "hello"}}, "thoughtSignature": signature}}
				payload := protocol.Object{"response": protocol.Object{"candidates": []protocol.Object{{"content": protocol.Object{"role": "model", "parts": parts}, "finishReason": "STOP"}}, "usageMetadata": protocol.Object{"promptTokenCount": 20, "cachedContentTokenCount": 5, "candidatesTokenCount": 3, "thoughtsTokenCount": 4, "totalTokenCount": 27}}}
				b, _ := json.Marshal(payload)
				fmt.Fprintf(w, "data: %s\n\n", b)
			} else {
				fmt.Fprint(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Tool said hello.\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":25,\"candidatesTokenCount\":5,\"totalTokenCount\":30}}}\n\n")
			}
		default:
			t.Errorf("unexpected native endpoint %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	manager, e := auth.OpenManager(t.TempDir(), auth.Options{AuthorizationURL: upstream.URL + "/authorize", TokenURL: upstream.URL + "/token", UserInfoURL: upstream.URL + "/userinfo", HTTPClient: upstream.Client()})
	if e != nil {
		t.Fatal(e)
	}
	session, e := manager.BeginLogin(context.Background(), auth.LoginOptions{NoBrowser: true, MakeDefault: true})
	if e != nil {
		t.Fatal(e)
	}
	defer session.Close()
	u, _ := url.Parse(session.AuthURL)
	callback := session.RedirectURI + "?" + url.Values{"state": {u.Query().Get("state")}, "code": {"fixture-code"}}.Encode()
	if _, e = manager.CompleteLogin(context.Background(), session, callback); e != nil {
		t.Fatal(e)
	}
	cfg := config.Defaults()
	cfg.CloudCodeURL = upstream.URL
	g := newTestServer(t, nil, cfg, manager)
	first := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": []protocol.Object{{"role": "developer", "content": "Persistent instruction"}, {"role": "user", "content": "Call echo."}}, "instructions": "One turn only", "tools": fixtureTools(), "stream": true, "include": []string{"reasoning.encrypted_content"}})
	if first.StatusCode != 200 {
		t.Fatalf("first status %d %#v", first.StatusCode, objectResponse(t, first))
	}
	var result protocol.Object
	scanner := bufio.NewScanner(first.Body)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var event protocol.Object
		if e = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); e != nil {
			t.Fatal(e)
		}
		if event["type"] == "response.failed" {
			t.Fatalf("stream failed: %#v", event)
		}
		if event["type"] == "response.completed" {
			result = event["response"].(map[string]any)
			break
		}
	}
	if result == nil {
		t.Fatalf("no completion: %v", scanner.Err())
	}
	first.Body.Close()
	if refreshes.Load() != 1 {
		t.Fatalf("OAuth refreshes %d", refreshes.Load())
	}
	usage := result["usage"].(map[string]any)
	if usage["input_tokens"] != float64(20) || usage["output_tokens"] != float64(7) {
		t.Fatalf("usage %#v", usage)
	}
	id := result["id"].(string)
	// Deliberately make this call as soon as the completion event arrives. State
	// must be committed before that event, rather than racing the next round.
	second := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "previous_response_id": id, "input": []protocol.Object{{"type": "function_call_output", "call_id": "native_call_1", "output": "hello"}}, "tools": fixtureTools()})
	secondObject := objectResponse(t, second)
	if second.StatusCode != 200 {
		t.Fatalf("second status %d %#v", second.StatusCode, secondObject)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("native calls %d", len(bodies))
	}
	a := bodies[0]["request"].(map[string]any)
	b := bodies[1]["request"].(map[string]any)
	if a["sessionId"] != b["sessionId"] {
		t.Fatal("session changed across tool round")
	}
	nativeJSON, _ := json.Marshal(b)
	if !bytes.Contains(nativeJSON, []byte(signature)) {
		t.Fatal("tool signature was lost")
	}
	if bytes.Contains(nativeJSON, []byte("One turn only")) {
		t.Fatal("top-level instructions carried into next request")
	}
	if !bytes.Contains(nativeJSON, []byte("Persistent instruction")) {
		t.Fatal("input developer instruction was lost")
	}
	contents := b["contents"].([]any)
	found := false
	for _, content := range contents {
		c := content.(map[string]any)
		for _, part := range c["parts"].([]any) {
			p := part.(map[string]any)
			if value, ok := p["functionResponse"]; ok {
				found = true
				if c["role"] != "model" {
					t.Fatal("tool result has non-native role")
				}
				if value.(map[string]any)["id"] != "native_call_1" {
					t.Fatal("tool ID changed")
				}
			}
		}
	}
	if !found {
		t.Fatal("native tool result missing")
	}
}

func TestStatelessSignatureReplayAndAccountIsolation(t *testing.T) {
	var count atomic.Int32
	var signed atomic.Bool
	b := &mockBackend{generate: func(ctx context.Context, r *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		usage := &protocol.Usage{InputTokens: 10, OutputTokens: 2, TotalTokens: 12}
		if count.Add(1) == 1 {
			return usage, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"functionCall": protocol.Object{"id": "call_native", "name": "echo", "args": protocol.Object{"text": "hello"}}, "thoughtSignature": "c2lnbmF0dXJl"}}, FinishReason: "STOP"}}, Usage: usage})
		}
		data, _ := json.Marshal(r.Contents)
		signed.Store(bytes.Contains(data, []byte("c2lnbmF0dXJl")))
		return usage, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "ok"}}, FinishReason: "STOP"}}, Usage: usage})
	}}
	g := newTestServer(t, b, config.Defaults(), nil)
	r1 := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "Use echo", "tools": fixtureTools(), "store": false, "include": []string{"reasoning.encrypted_content"}})
	first := objectResponse(t, r1)
	if r1.StatusCode != 200 {
		t.Fatal(first)
	}
	id := first["id"].(string)
	get := g.request(t, "GET", "/v1/responses/"+id, nil)
	if get.StatusCode != 404 {
		t.Fatal("store:false retrieved")
	}
	get.Body.Close()
	input := []any{protocol.Object{"role": "user", "content": "Use echo"}}
	input = append(input, first["output"].([]any)...)
	input = append(input, protocol.Object{"type": "function_call_output", "call_id": "call_native", "output": "hello"})
	r2 := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": input, "tools": fixtureTools(), "store": false})
	second := objectResponse(t, r2)
	if r2.StatusCode != 200 || !signed.Load() {
		t.Fatalf("signed replay: %d %#v", r2.StatusCode, second)
	}
	other, e := g.manager.Import(context.Background(), strings.NewReader(`{"id_token_email":"other@example.test","token":{"access_token":"other","expiry":"2099-01-01T00:00:00Z"}}`), true)
	if e != nil {
		t.Fatal(e)
	}
	if other.ID == g.account {
		t.Fatal("account identity collision")
	}
	r3 := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": input, "tools": fixtureTools()})
	third := objectResponse(t, r3)
	if r3.StatusCode != 400 {
		t.Fatalf("cross-account capsule accepted: %d %#v", r3.StatusCode, third)
	}
}

func TestBackgroundResumeCancelAndRetrieval(t *testing.T) {
	started := make(chan struct{})
	b := &mockBackend{generate: func(ctx context.Context, r *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		close(started)
		if e := emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "started"}}}}}); e != nil {
			return nil, e
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	g := newTestServer(t, b, config.Defaults(), nil)
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "Wait", "background": true})
	first := objectResponse(t, r)
	if r.StatusCode != 200 {
		t.Fatal(first)
	}
	id := first["id"].(string)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("background did not run")
	}
	live := g.request(t, "GET", "/v1/responses/"+id+"?stream=true&starting_after=0", nil)
	defer live.Body.Close()
	cancel := g.request(t, "POST", "/v1/responses/"+id+"/cancel", protocol.Object{})
	cancelled := objectResponse(t, cancel)
	if cancelled["status"] != "cancelled" {
		t.Fatal(cancelled)
	}
	get := g.request(t, "GET", "/v1/responses/"+id, nil)
	stored := objectResponse(t, get)
	if stored["status"] != "cancelled" {
		t.Fatal(stored)
	}
	stream := g.request(t, "GET", "/v1/responses/"+id+"?stream=true&starting_after=0", nil)
	events, _ := io.ReadAll(stream.Body)
	stream.Body.Close()
	liveEvents, err := io.ReadAll(live.Body)
	if err != nil || stream.StatusCode != 200 || !bytes.Equal(events, liveEvents) || bytes.Contains(events, []byte("event: response.created")) {
		t.Fatalf("stream resume: %d %s live=%s err=%v", stream.StatusCode, events, liveEvents, err)
	}
	if bytes.Count(events, []byte("event: response.cancelled\n")) != 1 || bytes.Contains(events, []byte("event: response.failed")) {
		t.Fatalf("incorrect cancellation events: %s", events)
	}
	var terminal protocol.Object
	last := bytes.Split(bytes.TrimSpace(events), []byte("\ndata: "))
	if err := json.Unmarshal(last[len(last)-1], &terminal); err != nil {
		t.Fatal(err)
	}
	if terminal["type"] != "response.cancelled" || stored["error"] != nil || !reflect.DeepEqual(terminal["response"], stored) || !reflect.DeepEqual(cancelled, stored) {
		t.Fatalf("inconsistent cancellation: event=%v stored=%v cancel=%v", terminal, stored, cancelled)
	}
	deleted := g.request(t, "DELETE", "/v1/responses/"+id, nil)
	if deleted.StatusCode != 200 {
		t.Fatal(objectResponse(t, deleted))
	}
	deleted.Body.Close()
}

func TestResponsesUpstreamTimeout(t *testing.T) {
	for _, stage := range []string{"initial_config", "inference"} {
		t.Run(stage, func(t *testing.T) {
			var polls, generations atomic.Int32
			release := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				switch r.URL.Path {
				case "/v1internal:loadCodeAssist":
					fmt.Fprint(w, `{"cloudaicompanionProject":"fixture-project","currentTier":{"id":"standard-tier"}}`)
					return
				case "/v1internal:fetchAvailableModels":
					fmt.Fprint(w, `{"models":{"fixture-model":{"displayName":"Fixture"}},"agentModelSorts":[{"groups":[{"modelIds":["fixture-model"]}]}]}`)
					return
				case "/v1internal:listExperiments":
					polls.Add(1)
					if stage != "initial_config" {
						fmt.Fprint(w, `{}`)
						return
					}
				case "/v1internal:streamGenerateContent":
					if generations.Add(1) == 1 {
						fmt.Fprint(w, ": keep-alive\n\n")
						w.(http.Flusher).Flush()
					}
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				select {
				case <-r.Context().Done():
				case <-release:
				}
			}))
			t.Cleanup(upstream.Close)
			defer close(release)
			cfg := config.Defaults()
			cfg.CloudCodeURL = upstream.URL
			cfg.RequestTimeoutSeconds = 1
			wantGenerations := int32(0)
			if stage == "inference" {
				cfg.RequestTimeoutSeconds = 10
				cfg.StreamIdleTimeoutSeconds = 1
				wantGenerations = 2
			}
			g := newTestServer(t, nil, cfg, nil)
			g.http.Client().Timeout = 4 * time.Second
			stream := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "Wait", "stream": true})
			defer stream.Body.Close()
			unary := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "Wait"})
			result := objectResponse(t, unary)
			failure, _ := result["error"].(protocol.Object)
			if unary.StatusCode != 504 || failure["code"] != "upstream_timeout" {
				t.Fatalf("unary: %d %v", unary.StatusCode, result)
			}
			events, err := io.ReadAll(stream.Body)
			if err != nil || stream.StatusCode != 200 || !bytes.Contains(events, []byte("event: response.created")) || bytes.Count(events, []byte("event: response.failed")) != 1 || !bytes.Contains(events, []byte(`"code":"upstream_timeout"`)) {
				t.Fatalf("stream: %d %s err=%v", stream.StatusCode, events, err)
			}
			if polls.Load() != 1 || generations.Load() != wantGenerations {
				t.Fatalf("polls=%d generations=%d", polls.Load(), generations.Load())
			}
		})
	}
}

func TestFollowHeartbeatIsConnectionLocal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		job := &task{changed: make(chan struct{})}
		for _, seconds := range []int{14, 16, 31} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Duration(seconds)*time.Second)
			r := httptest.NewRequestWithContext(ctx, "GET", "/v1/responses/id?stream=true", nil)
			w := httptest.NewRecorder()
			new(Server).follow(w, r, job, -1)
			cancel()
			if !w.Flushed || w.Body.String() != strings.Repeat(": keep-alive\n\n", seconds/15) || len(job.events) != 0 {
				t.Fatalf("after %ds: body=%q, replay events=%d", seconds, w.Body.String(), len(job.events))
			}
		}
	})
}

func TestForegroundDisconnectCancelsUpstream(t *testing.T) {
	started := make(chan struct{})
	cancelled := make(chan struct{})
	b := &mockBackend{generate: func(ctx context.Context, r *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		if e := emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "start"}}}}}); e != nil {
			return nil, e
		}
		close(started)
		<-ctx.Done()
		close(cancelled)
		return nil, ctx.Err()
	}}
	g := newTestServer(t, b, config.Defaults(), nil)
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "Wait", "stream": true})
	// response.created can reach the client before backend dispatch.
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		r.Body.Close()
		t.Fatal("native request did not start")
	}
	r.Body.Close()
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("client disconnect did not cancel native request")
	}
}

func TestHTTPAuthenticationOriginsAndValidation(t *testing.T) {
	b := &mockBackend{generate: func(context.Context, *protocol.GenerateRequest, func(protocol.Chunk) error) (*protocol.Usage, error) {
		return nil, nil
	}}
	g := newTestServer(t, b, config.Defaults(), nil)
	for _, tc := range []struct {
		path, method, key, origin, admin string
		want                             int
	}{{"/admin/accounts", "GET", "", "", "", 401}, {"/admin/accounts", "GET", testKey, "https://untrusted.example", "", 403}, {"/admin/login", "POST", testKey, "", "", 403}, {"/healthz", "GET", "", "", "", 200}} {
		req, _ := http.NewRequest(tc.method, g.http.URL+tc.path, strings.NewReader(`{}`))
		if tc.key != "" {
			req.Header.Set("Authorization", "Bearer "+tc.key)
		}
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("X-Agp-Admin", tc.admin)
		r, e := g.http.Client().Do(req)
		if e != nil {
			t.Fatal(e)
		}
		r.Body.Close()
		if r.StatusCode != tc.want {
			t.Fatalf("%s got%d want%d", tc.path, r.StatusCode, tc.want)
		}
	}
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "unknown", "input": "hello"})
	if r.StatusCode != 400 {
		t.Fatal(objectResponse(t, r))
	}
	r.Body.Close()
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "hello", "tools": []protocol.Object{{"type": "web_search"}}})
	if r.StatusCode != 200 {
		t.Fatal(objectResponse(t, r))
	}
	r.Body.Close()
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "hello", "tools": []protocol.Object{{"type": "image_generation"}}})
	if r.StatusCode != 200 {
		t.Fatal(objectResponse(t, r))
	}
	r.Body.Close()
}
