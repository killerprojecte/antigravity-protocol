package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func TestReviewLiveStreamHugeCursorDoesNotOverflow(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	var finishOnce sync.Once
	defer finishOnce.Do(func() { close(finish) })
	b := &mockBackend{generate: func(ctx context.Context, _ *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		close(started)
		select {
		case <-finish:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "done"}}, FinishReason: "STOP"}}})
	}}
	g := newTestServer(t, b, config.Defaults(), nil)
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "hello", "background": true})
	first := objectResponse(t, r)
	if r.StatusCode != 200 {
		t.Fatal(r.StatusCode, first)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("background did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	path := "/v1/responses/" + first["id"].(string) + "?stream=true&starting_after=" + strconv.Itoa(int(^uint(0)>>1))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.http.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testKey)
	stream, err := g.http.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	finishOnce.Do(func() { close(finish) })
	data, err := io.ReadAll(stream.Body)
	if err != nil || stream.StatusCode != 200 || len(data) != 0 {
		t.Fatalf("large valid cursor panicked or replayed old events: status=%d body=%q error=%v", stream.StatusCode, data, err)
	}
}

func TestReviewPreviousResponseCannotBypassContextByteLimit(t *testing.T) {
	var calls atomic.Int32
	b := &mockBackend{generate: func(_ context.Context, _ *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		calls.Add(1)
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "ok"}}, FinishReason: "STOP"}}})
	}}
	cfg := config.Defaults()
	// This tight budget is the legacy passthrough boundary: one caller message
	// fits, but composing it with the previous turn must exceed the limit.
	cfg.PromptBridge.Enabled = false
	cfg.MaxRequestBytes = 4096
	g := newTestServer(t, b, cfg, nil)
	message := strings.Repeat("x", 2400)
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": message})
	first := objectResponse(t, r)
	if r.StatusCode != 200 {
		t.Fatalf("first request fits configured byte budget: status=%d body=%v", r.StatusCode, first)
	}
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "previous_response_id": first["id"], "input": message})
	second := objectResponse(t, r)
	if r.StatusCode != http.StatusRequestEntityTooLarge || calls.Load() != 1 {
		t.Fatalf("composed context exceeded limit but reached inference: status=%d calls=%d response=%v", r.StatusCode, calls.Load(), second)
	}
}

type reviewBlockingBody struct {
	entered chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (b *reviewBlockingBody) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.release
	return 0, io.EOF
}
func (*reviewBlockingBody) Close() error { return nil }

type reviewCountingBody struct {
	io.Reader
	reads *atomic.Int32
}

func (b reviewCountingBody) Read(p []byte) (int, error) { b.reads.Add(1); return b.Reader.Read(p) }

func TestReviewAdmissionHappensBeforeBodyDecoding(t *testing.T) {
	cfg := config.Defaults()
	cfg.MaxConcurrency = 1
	b := &mockBackend{generate: func(context.Context, *protocol.GenerateRequest, func(protocol.Chunk) error) (*protocol.Usage, error) {
		return nil, nil
	}}
	g := newTestServer(t, b, cfg, nil)
	release := make(chan struct{})
	var wg sync.WaitGroup
	defer func() { close(release); wg.Wait() }()
	for i := 0; i < cfg.MaxConcurrency*8; i++ {
		body := &reviewBlockingBody{entered: make(chan struct{}), release: release}
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/responses", body)
		req.Header.Set("Authorization", "Bearer "+testKey)
		wg.Add(1)
		go func() { defer wg.Done(); g.server.ServeHTTP(httptest.NewRecorder(), req) }()
		select {
		case <-body.entered:
		case <-time.After(3 * time.Second):
			t.Fatal("admitted request did not reach decoding")
		}
	}
	var reads atomic.Int32
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/v1/responses", reviewCountingBody{Reader: strings.NewReader(`{"model":"fixture-model","input":"hello"}`), reads: &reads})
	req.Header.Set("Authorization", "Bearer "+testKey)
	recorder := httptest.NewRecorder()
	g.server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusTooManyRequests || reads.Load() != 0 {
		t.Fatalf("queue admission happened after reading body: status=%d reads=%d", recorder.Code, reads.Load())
	}
}

type reviewModelBackend struct{ mockBackend }

func (*reviewModelBackend) Models(context.Context) ([]protocol.Model, error) {
	return []protocol.Model{{ID: "model-a", SupportsThinking: true, IsGemini: true, MaxOutputTokens: 1024}, {ID: "model-b", SupportsThinking: true, IsGemini: true, MaxOutputTokens: 1024}}, nil
}

func TestReviewCachedNativeSignatureIsBoundToItsModel(t *testing.T) {
	var calls atomic.Int32
	var secondReq *protocol.GenerateRequest
	b := &reviewModelBackend{mockBackend: mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		if calls.Add(1) == 2 {
			secondReq = req
		}
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"functionCall": protocol.Object{"id": "call_model_a", "name": "echo", "args": protocol.Object{"text": "hello"}}, "thoughtSignature": "c2ln"}}, FinishReason: "STOP"}}})
	}}}
	g := newTestServer(t, b, config.Defaults(), nil)
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "model-a", "input": "hello", "tools": fixtureTools(), "store": false})
	first := objectResponse(t, r)
	if r.StatusCode != 200 {
		t.Fatal(r.StatusCode, first)
	}
	input := []any{protocol.Object{"role": "user", "content": "hello"}}
	for _, item := range first["output"].([]any) {
		if item.(map[string]any)["type"] == "function_call" {
			input = append(input, item)
		}
	}
	input = append(input, protocol.Object{"type": "function_call_output", "call_id": "call_model_a", "output": "hello"})
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "model-b", "input": input, "tools": fixtureTools(), "store": false})
	second := objectResponse(t, r)
	if r.StatusCode != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("cross-model replay should degrade and succeed: status=%d calls=%d response=%v", r.StatusCode, calls.Load(), second)
	}
	raw, err := json.Marshal(secondReq.Contents)
	if err != nil || strings.Contains(string(raw), "c2ln") || !strings.Contains(string(raw), "functionResponse") {
		t.Fatalf("another model's cached Google signature must be stripped: contents=%s err=%v", raw, err)
	}
}
