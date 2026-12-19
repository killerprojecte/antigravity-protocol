package wire

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"sync"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/trace"
)

type inferenceTraceKey struct{}
type requestLoggerKey struct{}
type searchTraceKey struct{}

// WithRequestLogger keeps response correlation local to one request, even
// when many responses share the same account client.
func WithRequestLogger(ctx context.Context, logger *slog.Logger) context.Context {
	return context.WithValue(ctx, requestLoggerKey{}, logger)
}

// The AICode model from the catalog is not a wire model ID: only the
// experience is sent. Report model_version separately if upstream returns it.
func (c *Client) withSearchTrace(ctx context.Context, mode, model string) context.Context {
	attrs := []slog.Attr{slog.String("search_mode", mode), slog.String("route", c.opts.Route)}
	if c.opts.Route == "aicode" {
		attrs = append(attrs, slog.String("experience", aicodeExperience))
		if mode == "standalone" {
			attrs = append(attrs, slog.String("catalog_model", model))
		}
	} else {
		attrs = append(attrs, slog.String("model", model))
	}
	return context.WithValue(ctx, searchTraceKey{}, attrs)
}

// UsageLogAttrs keeps the search and response summaries content-free. A
// missing cache_write_tokens means unknown; an explicit zero is meaningful.
func UsageLogAttrs(usage *protocol.Usage) []slog.Attr {
	if usage == nil {
		return nil
	}
	attrs := []slog.Attr{
		slog.Int64("input_tokens", usage.InputTokens), slog.Int64("output_tokens", usage.OutputTokens),
		slog.Int64("total_tokens", usage.TotalTokens), slog.Int64("reasoning_tokens", usage.ReasoningTokens),
		slog.Int64("cache_read_tokens", usage.CachedTokens),
	}
	if usage.CacheWriteTokens != nil {
		attrs = append(attrs, slog.Int64("cache_write_tokens", *usage.CacheWriteTokens))
	}
	return attrs
}

// Keep query text in the opt-in trace. Log one summary per logical request,
// not one per retry or SSE packet.
func logSearch(ctx context.Context, version string, usage *protocol.Usage, err error) {
	logger, _ := ctx.Value(requestLoggerKey{}).(*slog.Logger)
	if logger == nil {
		return
	}
	attrs := ctx.Value(searchTraceKey{}).([]slog.Attr)
	if version != "" {
		attrs = append(attrs, slog.String("model_version", version))
	}
	attrs = append(attrs, UsageLogAttrs(usage)...)
	if err != nil {
		if e, ok := err.(*protocol.Error); ok {
			attrs = append(attrs, slog.Int("status", e.Status))
		}
		logger.LogAttrs(ctx, slog.LevelWarn, "web search request failed", attrs...)
		return
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "web search request", attrs...)
}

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
	searchAttrs, _ := req.Context().Value(searchTraceKey{}).([]slog.Attr)
	for _, attr := range searchAttrs {
		metadata[attr.Key] = attr.Value.Any()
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
