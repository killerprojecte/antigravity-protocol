package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/trace"
)

type responseTraceKey struct{}

// A connection remains open until both its HTTP handler and any background
// generation have finished. This also keeps the final unary/SSE bytes in the
// same file when generation completes before the HTTP writer flushes them.
type responseTrace struct {
	recorder *trace.Recorder
	owners   atomic.Int32
}

func (t *responseTrace) release() {
	if t.owners.Add(-1) == 0 {
		t.recorder.Close()
	}
}

func retainResponseTrace(ctx context.Context) func() {
	t, _ := ctx.Value(responseTraceKey{}).(*responseTrace)
	if t == nil {
		return func() {}
	}
	t.owners.Add(1)
	return sync.OnceFunc(t.release)
}

func (s *Server) traceResponse(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	recorder := s.traces.Begin()
	if recorder == nil {
		next(w, r)
		return
	}
	connection := &responseTrace{recorder: recorder}
	connection.owners.Store(1)
	defer connection.release()
	ctx := context.WithValue(trace.WithRecorder(r.Context(), recorder), responseTraceKey{}, connection)
	r = r.WithContext(ctx)
	writer := &traceResponseWriter{ResponseWriter: w, recorder: recorder}
	defer writer.finish()

	// Only an explicitly enabled trace takes this extra bounded body copy.
	// Capture before admission and decoding so malformed/queue-rejected requests
	// are observable too, without changing the configured request-size limit.
	var body []byte
	var err error
	if r.Body != nil {
		originalBody := r.Body
		body, err = io.ReadAll(http.MaxBytesReader(writer, originalBody, s.cfg.MaxRequestBytes))
		_ = originalBody.Close()
	}
	metadata := map[string]any{
		"method":       r.Method,
		"path":         r.URL.EscapedPath(),
		"content_type": r.Header.Get("Content-Type"),
		"complete":     err == nil,
	}
	query := map[string][]string{}
	for _, key := range []string{"stream", "starting_after", "after", "limit", "order"} {
		if values, ok := r.URL.Query()[key]; ok {
			query[key] = values
		}
	}
	if len(query) != 0 {
		metadata["query"] = query
	}
	if err != nil {
		metadata["error"] = err.Error()
	}
	recorder.Record("responses_request", metadata, body)
	if err != nil {
		respondError(writer, err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	next(writer, r)
}

// Unwrap keeps ResponseController's flushing/deadline capabilities available.
// Write observes the bytes actually accepted by the downstream HTTP writer,
// including errors, unary JSON, SSE framing, heartbeats, and replay streams.
type traceResponseWriter struct {
	http.ResponseWriter
	recorder *trace.Recorder
	status   int
	written  int64
}

func (w *traceResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *traceResponseWriter) WriteHeader(status int) {
	if status >= 100 && status < 200 {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if w.status != 0 {
		return
	}
	w.status = status
	w.ResponseWriter.WriteHeader(status)
	w.recorder.Record("responses_http_status", map[string]any{
		"status":       status,
		"content_type": w.Header().Get("Content-Type"),
		"response_id":  w.Header().Get("X-Request-ID"),
	}, nil)
}

func (w *traceResponseWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	n, err := w.ResponseWriter.Write(body)
	w.written += int64(n)
	if n > 0 {
		w.recorder.Record("responses_http_body", nil, body[:n])
	}
	if err != nil {
		w.recorder.Record("responses_http_error", map[string]any{"error": err.Error()}, nil)
	}
	return n, err
}

func (w *traceResponseWriter) finish() {
	w.recorder.Record("responses_http_end", map[string]any{"status": w.status, "body_bytes": w.written}, nil)
}

func recordResponseEvent(ctx context.Context, event protocol.Object) {
	if recorder := trace.FromContext(ctx); recorder != nil {
		if encoded, err := json.Marshal(event); err == nil {
			recorder.Record("responses_output", map[string]any{"source": "generation"}, encoded)
		}
	}
}

type traceArchiveWriter struct {
	http.ResponseWriter
	written int64
}

func (w *traceArchiveWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	w.written += int64(n)
	return n, err
}
