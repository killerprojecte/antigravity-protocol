package gateway

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
)

type meteredSearchBackend struct{ mockBackend }

func (*meteredSearchBackend) SearchWeb(context.Context, string) (protocol.Chunk, error) {
	return protocol.Chunk{
		RoutedModel: "gemini-2.5-flash",
		Usage:       &protocol.Usage{InputTokens: 6, OutputTokens: 2, TotalTokens: 8},
		Candidates:  []protocol.Candidate{{Parts: []protocol.Object{{"text": "search result"}}, FinishReason: "STOP"}},
	}, nil
}

func TestUsageMeterSeparatesCallsFromResponse(t *testing.T) {
	b := new(meteredSearchBackend)
	calls := 0
	b.generate = func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		calls++
		if err := emit(protocol.Chunk{RoutedModel: "claude-sonnet-4-5", Usage: &protocol.Usage{InputTokens: 10, OutputTokens: 1}}); err != nil {
			return nil, err
		}
		part := protocol.Object{"text": "answer"}
		if calls == 1 {
			part = protocol.Object{"functionCall": protocol.Object{"name": req.HostedSearchName, "id": "search-1", "args": protocol.Object{"query": "private query"}}}
		}
		written := int64(3)
		u := &protocol.Usage{InputTokens: 10, CachedTokens: 4, CacheWriteTokens: &written, OutputTokens: 3, ReasoningTokens: 1, TotalTokens: 13}
		return u, emit(protocol.Chunk{Usage: u, Candidates: []protocol.Candidate{{Parts: []protocol.Object{part}, FinishReason: "STOP"}}})
	}
	g := newTestServer(t, b, config.Defaults(), nil)
	tools := append(fixtureTools(), protocol.Object{"type": "web_search"})
	result := objectResponse(t, g.request(t, http.MethodPost, "/v1/responses", protocol.Object{"model": "fixture-model", "input": "ask", "tools": tools, "store": false}))
	g.server.wg.Wait()
	usage, _ := result["usage"].(protocol.Object)
	details, _ := usage["input_tokens_details"].(protocol.Object)
	if result["status"] != "completed" || usage["total_tokens"] != float64(34) || len(details) != 1 || details["cached_tokens"] != float64(8) {
		t.Fatalf("unexpected public usage: %v", result)
	}
	report := meterReport(t, g)
	if report.Total.Requests != 3 || report.Total.Input != 26 || report.Total.Output != 8 || len(report.Models) != 2 {
		t.Fatalf("expected two generations and one search: %+v", report)
	}
	for _, row := range report.Models {
		switch row.Model {
		case "gemini-2.5-flash":
			if row.Requests != 1 || row.Input != 6 || row.Write != nil {
				t.Fatalf("search usage: %+v", row)
			}
		case "claude-sonnet-4-5":
			if row.Requests != 2 || row.Read != 8 || row.Write == nil || *row.Write != 6 || row.Reasoning != 2 {
				t.Fatalf("generation usage: %+v", row)
			}
		default:
			t.Fatalf("misattributed usage: %+v", row)
		}
	}
}

func TestUsageMeterRetainsLastSnapshotOnFailure(t *testing.T) {
	b := &mockBackend{generate: func(_ context.Context, _ *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		for _, n := range []int64{1, 2} {
			if err := emit(protocol.Chunk{Usage: &protocol.Usage{InputTokens: 10, CachedTokens: 4, CacheWriteTokens: &n, OutputTokens: n, TotalTokens: 10 + n}}); err != nil {
				return nil, err
			}
		}
		return nil, io.ErrUnexpectedEOF
	}}
	g := newTestServer(t, b, config.Defaults(), nil)
	var logs bytes.Buffer
	g.server.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	resp := g.request(t, http.MethodPost, "/v1/responses", protocol.Object{"model": "fixture-model", "input": "private input", "stream": true})
	_, err := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	g.server.wg.Wait()
	total := meterReport(t, g).Total
	if total.Requests != 1 || total.Input != 10 || total.Output != 2 || total.Write == nil || *total.Write != 2 || total.Read != 4 {
		t.Fatalf("partial usage: %+v", total)
	}
	if !bytes.Contains(logs.Bytes(), []byte(`"cache_write_tokens":2`)) || !bytes.Contains(logs.Bytes(), []byte(`"cache_read_tokens":4`)) || bytes.Contains(logs.Bytes(), []byte("private input")) {
		t.Fatalf("unexpected summary: %s", logs.Bytes())
	}
}

func meterReport(t *testing.T, g *testServer) state.UsageReport {
	t.Helper()
	now := time.Now()
	r, err := g.store.QueryUsage(t.Context(), state.UsageQuery{From: now.Add(-time.Hour), To: now.Add(time.Minute), Step: "hour", Accounts: []string{g.account}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
