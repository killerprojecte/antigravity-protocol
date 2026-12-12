package wire

import (
	"io"
	"net/http"
	"sync"

	"github.com/killerprojecte/antigravity-protocol/internal/trace"
)

type inferenceTraceKey struct{}

func cloneTraceMetadata(metadata map[string]any) map[string]any {
	copy := make(map[string]any, len(metadata)+2)
	for key, value := range metadata {
		copy[key] = value
	}
	return copy
}

// Capture only the inference transport. Control-plane and OAuth/token requests
// are deliberately excluded, and no arbitrary headers are copied to the trace.
func (c *Client) traceRequest(req *http.Request, encoded []byte) (*trace.Recorder, map[string]any) {
	raw, inference := req.Context().Value(inferenceTraceKey{}).([]byte)
	recorder := trace.FromContext(req.Context())
	if !inference || recorder == nil {
		return nil, nil
	}
	metadata := map[string]any{
		"attempt": recorder.NextUpstreamAttempt(), "method": req.Method,
		"url": req.URL.String(), "route": c.opts.Route,
		"user_agent":       req.UserAgent(),
		"content_type":     req.Header.Get("Content-Type"),
		"content_encoding": req.Header.Get("Content-Encoding"),
		"body_bytes":       len(raw),
		"wire_body_bytes":  len(encoded),
	}
	// The serialized JSON remains readable even when native compression is in
	// use. A separate event preserves the exact compressed bytes sent.
	recorder.Record("gemini_request", metadata, raw)
	if req.Header.Get("Content-Encoding") != "" {
		recorder.Record("gemini_request_wire", metadata, encoded)
	}
	return recorder, metadata
}

type traceResponseBody struct {
	io.ReadCloser
	recorder  *trace.Recorder
	metadata  map[string]any
	mu        sync.Mutex
	offset    int64
	eof       bool
	readErr   string
	closeOnce sync.Once
	closeErr  error
}

func (b *traceResponseBody) Read(data []byte) (int, error) {
	n, err := b.ReadCloser.Read(data)
	b.mu.Lock()
	defer b.mu.Unlock()
	if n > 0 {
		metadata := cloneTraceMetadata(b.metadata)
		metadata["offset"] = b.offset
		b.recorder.Record("gemini_response_chunk", metadata, data[:n])
		b.offset += int64(n)
	}
	if err == io.EOF {
		b.eof = true
	} else if err != nil {
		b.readErr = err.Error()
	}
	return n, err
}

func (b *traceResponseBody) Close() error {
	b.closeOnce.Do(func() {
		// Close the transport first so an idle-timeout Close can unblock a Read.
		b.closeErr = b.ReadCloser.Close()
		b.mu.Lock()
		defer b.mu.Unlock()
		metadata := cloneTraceMetadata(b.metadata)
		metadata["body_bytes"] = b.offset
		metadata["eof"] = b.eof
		if b.readErr != "" {
			metadata["error"] = b.readErr
		}
		b.recorder.Record("gemini_response_end", metadata, nil)
	})
	return b.closeErr
}
