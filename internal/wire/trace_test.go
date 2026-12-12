package wire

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
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/trace"
)

type traceEvent struct {
	Direction  string         `json:"direction"`
	Metadata   map[string]any `json:"metadata"`
	BodyBase64 string         `json:"body_base64"`
}

func finishTrace(t *testing.T, manager *trace.Manager, recorder *trace.Recorder) ([]traceEvent, []byte) {
	t.Helper()
	recorder.Close()
	status, err := manager.Stop()
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := manager.WriteZIPContext(context.Background(), status.SessionID, &archive); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.NewReader(bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	if err != nil {
		t.Fatal(err)
	}
	file, err := reader.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	var events []traceEvent
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var event traceEvent
		if err := decoder.Decode(&event); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events, data
}

func startTrace(t *testing.T) (*trace.Manager, *trace.Recorder, context.Context) {
	t.Helper()
	manager, err := trace.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	recorder := manager.Begin()
	if recorder == nil {
		t.Fatal("trace did not start")
	}
	return manager, recorder, trace.WithRecorder(context.Background(), recorder)
}

func traceBody(t *testing.T, event traceEvent) []byte {
	t.Helper()
	body, err := base64.StdEncoding.DecodeString(event.BodyBase64)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestTraceRecordsEveryOAuthAndCompressionAttempt(t *testing.T) {
	manager, recorder, ctx := startTrace(t)
	var encodings []string
	var wireLengths []int
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/quota" {
			fmt.Fprint(w, `{"control":"not traced"}`)
			return
		}
		encodings = append(encodings, req.Header.Get("Content-Encoding"))
		wireBody, err := io.ReadAll(req.Body)
		if err != nil {
			t.Error(err)
			return
		}
		wireLengths = append(wireLengths, len(wireBody))
		w.Header().Set("Content-Type", "application/json")
		switch len(encodings) {
		case 1:
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"expired"}}`)
		case 2:
			w.WriteHeader(http.StatusUnsupportedMediaType)
			fmt.Fprint(w, `{"error":{"message":"gzip unsupported"}}`)
		default:
			fmt.Fprint(w, `{"response":"ok"}`)
		}
	}))
	defer upstream.Close()
	target, _ := url.Parse(upstream.URL)
	httpClient := upstream.Client()
	httpClient.Transport = rewriteTransport{target: target, next: httpClient.Transport}
	client := NewClient(credentials(), Options{HTTPClient: httpClient, GzipMinBytes: gzipOverride(1)})
	body := []byte(`{"input":"` + strings.Repeat("request", 1000) + `"}`)
	response, err := client.do(ctx, http.MethodPost, "https://cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse", body, true)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	response, err = client.do(ctx, http.MethodPost, "https://cloudcode-pa.googleapis.com/quota", []byte(`{"private_control_plane":"secret"}`), false)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	_ = response.Body.Close()
	if !reflect.DeepEqual(encodings, []string{"gzip", "gzip", ""}) {
		t.Fatalf("attempts = %v", encodings)
	}
	events, data := finishTrace(t, manager, recorder)
	requests, wireRequests, statuses := 0, 0, []int{}
	bodies := map[int]string{}
	for _, event := range events {
		switch event.Direction {
		case "gemini_request":
			if int(event.Metadata["attempt"].(float64)) != requests {
				t.Fatal("attempt sequence is not contiguous")
			}
			if event.Metadata["user_agent"] != nativeUserAgent("consumer") {
				t.Fatalf("trace UA differs from the outgoing request: %v", event.Metadata["user_agent"])
			}
			if event.Metadata["body_bytes"] != float64(len(body)) || event.Metadata["wire_body_bytes"] != float64(wireLengths[requests]) {
				t.Fatal("trace body lengths differ from the JSON or the actual HTTP payload")
			}
			if event.Metadata["content_encoding"] != encodings[requests] {
				t.Fatal("trace content encoding differs from the actual HTTP attempt")
			}
			requests++
			if !bytes.Equal(traceBody(t, event), body) {
				t.Fatal("request JSON changed")
			}
		case "gemini_request_wire":
			wireRequests++
			if bytes.Equal(traceBody(t, event), body) {
				t.Fatal("compressed wire body was not captured")
			}
		case "gemini_response":
			if _, ok := event.Metadata["body_bytes"]; ok {
				t.Fatal("response metadata inherited a request body length")
			}
			if _, ok := event.Metadata["wire_body_bytes"]; ok {
				t.Fatal("response metadata inherited a request wire length")
			}
			statuses = append(statuses, int(event.Metadata["status"].(float64)))
		case "gemini_response_chunk":
			attempt := int(event.Metadata["attempt"].(float64))
			bodies[attempt] += string(traceBody(t, event))
		case "gemini_response_end":
			attempt := int(event.Metadata["attempt"].(float64))
			if event.Metadata["body_bytes"] != float64(len(bodies[attempt])) {
				t.Fatal("response byte count does not match the recorded response")
			}
			if _, ok := event.Metadata["wire_body_bytes"]; ok {
				t.Fatal("response byte count was mixed with the request wire length")
			}
		}
	}
	if requests != 3 || wireRequests != 2 || !reflect.DeepEqual(statuses, []int{401, 415, 200}) {
		t.Fatalf("requests=%d wire=%d statuses=%v", requests, wireRequests, statuses)
	}
	if bodies[0] != `{"error":{"message":"expired"}}` || bodies[1] != `{"error":{"message":"gzip unsupported"}}` || bodies[2] != `{"response":"ok"}` {
		t.Fatalf("retry response data lost: %#v", bodies)
	}
	for _, excluded := range []string{"old-token", "new-token", "private_control_plane", "not traced", "Authorization"} {
		if bytes.Contains(data, []byte(excluded)) {
			t.Fatalf("trace leaked excluded data %q", excluded)
		}
	}
}

func TestTracePreservesRawSSEAndInBandErrors(t *testing.T) {
	manager, recorder, ctx := startTrace(t)
	body := ": keepalive\r\nid: 17\r\nevent: message\r\ndata: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]}}]}}\r\n\r\n{\"error\":{\"code\":429,\"message\":\"budget reached\"}}\n\n"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, body)
	}))
	defer upstream.Close()
	client := staticClient(upstream.URL, nil)
	_, err := client.Generate(ctx, testRequest(), nil)
	if err == nil {
		t.Fatal("expected native in-band error")
	}
	events, _ := finishTrace(t, manager, recorder)
	var raw bytes.Buffer
	packets, failures := 0, 0
	for _, event := range events {
		switch event.Direction {
		case "gemini_response_chunk":
			if int(event.Metadata["offset"].(float64)) != raw.Len() {
				t.Fatal("non-contiguous response bytes")
			}
			raw.Write(traceBody(t, event))
		case "gemini_response_packet":
			packets++
		case "gemini_stream_error":
			failures++
		}
	}
	if raw.String() != body || packets != 1 || failures != 1 {
		t.Fatalf("raw=%q packets=%d errors=%d", raw.String(), packets, failures)
	}
}

type traceTestTransport struct{ body *traceCloseBody }

func (t traceTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 500, Header: make(http.Header), Body: t.body, Request: req}, nil
}

type traceCloseBody struct {
	io.Reader
	closed bool
}

func (b *traceCloseBody) Close() error { b.closed = true; return nil }

func TestTraceErrorResponseClosesOriginalBody(t *testing.T) {
	manager, recorder, ctx := startTrace(t)
	body := &traceCloseBody{Reader: strings.NewReader(`{"error":{"message":"failure"}}`)}
	client := staticClient("https://example.test", &http.Client{Transport: traceTestTransport{body: body}})
	if _, err := client.Generate(ctx, testRequest(), nil); err == nil {
		t.Fatal("missing upstream error")
	}
	if !body.closed {
		t.Fatal("tracing leaked the original error response body")
	}
	events, _ := finishTrace(t, manager, recorder)
	for _, event := range events {
		if event.Direction == "gemini_response_chunk" && string(traceBody(t, event)) == `{"error":{"message":"failure"}}` {
			return
		}
	}
	t.Fatal("error response body missing from trace")
}
