package gateway

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/trace"
	"github.com/killerprojecte/antigravity-protocol/internal/wire"
)

type capturedTraceEvent struct {
	Direction string         `json:"direction"`
	Body      string         `json:"body_base64"`
	Metadata  map[string]any `json:"metadata"`
}

func traceEvents(t *testing.T, archive []byte) (map[string][]capturedTraceEvent, map[string]any) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	connections := map[string][]capturedTraceEvent{}
	var manifest map[string]any
	for _, file := range zr.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(r)
		if file.Name == "manifest.json" {
			err = decoder.Decode(&manifest)
		} else {
			for {
				var event capturedTraceEvent
				err = decoder.Decode(&event)
				if err == io.EOF {
					err = nil
					break
				}
				if err != nil {
					break
				}
				connections[file.Name] = append(connections[file.Name], event)
			}
		}
		_ = r.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	return connections, manifest
}

func traceBody(t *testing.T, events []capturedTraceEvent, direction string) []byte {
	t.Helper()
	var result []byte
	for _, event := range events {
		if event.Direction == direction {
			data, err := base64.StdEncoding.DecodeString(event.Body)
			if err != nil {
				t.Fatal(err)
			}
			result = append(result, data...)
		}
	}
	return result
}

func awaitTraceReady(t *testing.T, g *testServer, id string) trace.Status {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		status, err := g.server.traces.SessionStatus(id)
		if err != nil {
			t.Fatal(err)
		}
		if status.Ready {
			return status
		}
		select {
		case <-deadline.C:
			t.Fatalf("trace did not close: %+v", status)
		case <-tick.C:
		}
	}
}

func downloadTrace(t *testing.T, g *testServer, id string) []byte {
	t.Helper()
	awaitTraceReady(t, g, id)
	response := g.request(t, http.MethodGet, "/admin/trace/download/"+id, nil)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("download status %d, headers %v", response.StatusCode, response.Header)
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestTraceHTTPRoundTripCapturesNativeAndDownstreamBytes(t *testing.T) {
	const nativeSSE = ": native heartbeat\r\n\r\ndata: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"traced answer\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":2,\"candidatesTokenCount\":3,\"totalTokenCount\":5}}}\r\n\r\n"
	requests := make(chan []byte, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1internal:streamGenerateContent" {
			t.Errorf("unexpected upstream endpoint %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		data, _ := io.ReadAll(r.Body)
		requests <- data
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, nativeSSE)
	}))
	defer upstream.Close()
	g := newTestServer(t, nil, config.Defaults(), nil)
	credentials, err := g.manager.Credentials(g.account)
	if err != nil {
		t.Fatal(err)
	}
	identity := credentials.Identity()
	identity.ProjectID = "trace-project"
	if err = credentials.UpdateIdentity(context.Background(), identity); err != nil {
		t.Fatal(err)
	}
	g.server.factory = func(c protocol.Credentials) protocol.Backend {
		return wire.NewClient(c, wire.Options{BaseURL: upstream.URL, SkipDiscovery: true, MaxRetries: -1, Models: []protocol.Model{{ID: "fixture-model", IsGemini: true, MaxOutputTokens: 1024}}})
	}
	started := objectResponse(t, g.request(t, http.MethodPost, "/admin/trace/start", nil))
	id := started["session_id"].(string)
	var incoming, outgoing, nativeRequests [][]byte
	for _, stream := range []bool{false, true} {
		raw := []byte(fmt.Sprintf("{\n \"model\": \"fixture-model\", \"input\": \"hello trace\", \"stream\": %t\n}\n", stream))
		req, _ := http.NewRequest(http.MethodPost, g.http.URL+"/v1/responses", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+testKey)
		req.Header.Set("Content-Type", "application/json")
		response, err := g.http.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil || response.StatusCode != 200 || !bytes.Contains(body, []byte("traced answer")) {
			t.Fatalf("response status %d, error %v, body %s", response.StatusCode, err, body)
		}
		incoming = append(incoming, raw)
		outgoing = append(outgoing, body)
		nativeRequests = append(nativeRequests, <-requests)
	}
	stopped := objectResponse(t, g.request(t, http.MethodPost, "/admin/trace/stop", nil))
	if stopped["enabled"] != false || stopped["session_id"] != id {
		t.Fatalf("incorrect stopped status: %v", stopped)
	}
	archive := downloadTrace(t, g, id)
	connections, manifest := traceEvents(t, archive)
	if len(connections) != 2 || manifest["complete"] != true {
		t.Fatalf("incomplete capture: %v", manifest)
	}
	for i := range incoming {
		events := connections[fmt.Sprintf("%06d.jsonl", i)]
		if len(events) == 0 || events[len(events)-1].Direction != "connection_close" {
			t.Fatalf("connection %d did not close", i)
		}
		for direction, expected := range map[string][]byte{
			"responses_request": incoming[i], "gemini_request": nativeRequests[i],
			"gemini_response_chunk": []byte(nativeSSE), "responses_http_body": outgoing[i],
		} {
			if actual := traceBody(t, events, direction); !bytes.Equal(actual, expected) {
				t.Fatalf("connection %d %s differs:\nactual %s\nexpected %s", i, direction, actual, expected)
			}
		}
		encoded, _ := json.Marshal(events)
		if bytes.Contains(encoded, []byte(testKey)) || bytes.Contains(encoded, []byte("fixture-access")) || bytes.Contains(encoded, []byte("fixture-refresh")) {
			t.Fatal("authentication credentials leaked into trace")
		}
	}
}

func TestTraceStopDrainsBackgroundAndRecoversDownloadThroughStatus(t *testing.T) {
	startedGeneration, finish := make(chan struct{}), make(chan struct{})
	backend := &mockBackend{generate: func(ctx context.Context, _ *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		close(startedGeneration)
		select {
		case <-finish:
			return &protocol.Usage{}, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "background trace complete"}}, FinishReason: "STOP"}}})
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}}
	g := newTestServer(t, backend, config.Defaults(), nil)
	status := objectResponse(t, g.request(t, "POST", "/admin/trace/start", nil))
	id := status["session_id"].(string)
	_ = objectResponse(t, g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "background", "background": true}))
	<-startedGeneration
	stopped := objectResponse(t, g.request(t, "POST", "/admin/trace/stop", nil))
	if stopped["ready"] != false || stopped["active_connections"] != float64(1) {
		t.Fatalf("background capture closed too early: %v", stopped)
	}
	pending := g.request(t, "GET", "/admin/trace/download/"+id, nil)
	if pending.StatusCode != 409 || pending.Header.Get("Content-Disposition") != "" || !strings.HasPrefix(pending.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("pending download did not return a JSON conflict: %v", pending)
	}
	_ = pending.Body.Close()
	// Requests arriving after stop do not join the prior capture.
	_ = objectResponse(t, g.request(t, "POST", "/v1/responses", protocol.Object{"input": "missing model"}))
	close(finish)
	archive := downloadTrace(t, g, id)
	connections, _ := traceEvents(t, archive)
	if len(connections) != 1 || !bytes.Contains(traceBody(t, connections["000000.jsonl"], "responses_output"), []byte("background trace complete")) {
		t.Fatal("background result missing or post-stop connection captured")
	}
	status = objectResponse(t, g.request(t, "GET", "/admin/trace/status", nil))
	if status["session_id"] != id || status["ready"] != true {
		t.Fatalf("refresh lost the stopped capture: %v", status)
	}
	_ = objectResponse(t, g.request(t, "POST", "/admin/trace/start", nil))
	status = objectResponse(t, g.request(t, "GET", "/admin/trace/status", nil))
	last := status["last_stopped"].(map[string]any)
	if last["session_id"] != id || last["ready"] != true {
		t.Fatalf("starting another interval lost download: %v", status)
	}
}

func TestTraceRecordsRejectedRequestsAndActualErrors(t *testing.T) {
	g := newTestServer(t, &mockBackend{}, config.Defaults(), nil)
	status := objectResponse(t, g.request(t, "POST", "/admin/trace/start", nil))
	id := status["session_id"].(string)
	for i := 0; i < cap(g.server.admission); i++ {
		g.server.admission <- struct{}{}
	}
	response := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "queue full"})
	if response.StatusCode != 429 {
		t.Fatalf("status %d", response.StatusCode)
	}
	wanted, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	for i := 0; i < cap(g.server.admission); i++ {
		<-g.server.admission
	}
	_ = objectResponse(t, g.request(t, "POST", "/admin/trace/stop", nil))
	connections, _ := traceEvents(t, downloadTrace(t, g, id))
	events := connections["000000.jsonl"]
	if !bytes.Equal(traceBody(t, events, "responses_http_body"), wanted) || !bytes.Contains(traceBody(t, events, "responses_request"), []byte("queue full")) {
		t.Fatal("rejected request/response was not captured")
	}
	for _, path := range []string{"/admin/trace/download/unknown", "/admin/trace/download/%2e%2e"} {
		response := g.request(t, "GET", path, nil)
		_ = response.Body.Close()
		if response.StatusCode != 404 || response.Header.Get("Content-Disposition") != "" {
			t.Fatalf("invalid session accepted: %s %d", path, response.StatusCode)
		}
	}
}
