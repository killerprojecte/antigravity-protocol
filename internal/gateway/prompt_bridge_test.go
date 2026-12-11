package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func bridgeJSONEqual(a, b any) bool {
	x, ex := json.Marshal(a)
	y, ey := json.Marshal(b)
	return ex == nil && ey == nil && string(x) == string(y)
}

func bridgeNativeParts(t *testing.T, content protocol.Object) []protocol.Object {
	t.Helper()
	data, err := json.Marshal(content["parts"])
	if err != nil {
		t.Fatal(err)
	}
	var parts []protocol.Object
	if err = json.Unmarshal(data, &parts); err != nil {
		t.Fatal(err)
	}
	return parts
}

func bridgeText(content protocol.Object) string {
	data, _ := json.Marshal(content)
	return string(data)
}

func bridgeCallerTexts(t *testing.T, content protocol.Object) []string {
	t.Helper()
	parts := bridgeNativeParts(t, content)
	if content["role"] != "user" || len(parts) < 3 || parts[0]["text"] != "<CALLER_HARNESS_INSTRUCTIONS>\n" || parts[len(parts)-1]["text"] != "\n</CALLER_HARNESS_INSTRUCTIONS>" {
		t.Fatalf("not a generated caller prefix: %#v", content)
	}
	var texts []string
	for _, part := range parts[1 : len(parts)-1] {
		text, ok := part["text"].(string)
		if !ok || len(part) != 1 {
			t.Fatal("caller prefix contains non-text data")
		}
		texts = append(texts, text)
	}
	return texts
}

func bridgeStreamResponse(t *testing.T, r *http.Response) (protocol.Object, string) {
	t.Helper()
	defer r.Body.Close()
	data, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != http.StatusOK {
		t.Fatalf("stream status=%d body=%s", r.StatusCode, data)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		var event protocol.Object
		if err = json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &event); err != nil {
			t.Fatal(err)
		}
		if event["type"] == "response.completed" {
			return event["response"].(map[string]any), string(data)
		}
	}
	t.Fatalf("no completed response in stream: %s", data)
	return nil, ""
}

// A fresh Server has no in-memory session/backend cache. It shares only the
// persisted store and account manager, like a restart retaining its data files.
func restartPromptBridgeServer(t *testing.T, old *testServer, cfg config.Config, b protocol.Backend) *testServer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := old.server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	old.http.Close()
	cfg.StateDir = old.server.cfg.StateDir
	cfg.APIKey = testKey
	s, err := New(cfg, old.manager, old.store, Options{BackendFactory: func(protocol.Credentials) protocol.Backend { return b }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(s)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
		httpServer.Close()
	})
	return &testServer{server: s, http: httpServer, manager: old.manager, store: old.store, account: old.account}
}

func TestPromptBridgeHTTPPreviousResponseAndGuardrails(t *testing.T) {
	const once = "ONE_TURN_CALLER_INSTRUCTIONS"
	const persistent = "PERSISTENT_DEVELOPER_INSTRUCTIONS"
	const guardrail = "OPERATOR_SYSTEM_GUARDRAIL_SENTINEL"
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint("enabled=", enabled), func(t *testing.T) {
			captured := make(chan protocol.GenerateRequest, 2)
			var calls atomic.Int32
			b := &mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
				captured <- protocol.Clone(*req)
				if calls.Add(1) == 1 {
					return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{
						{"text": "native thought", "thought": true, "thoughtSignature": "AQ=="},
						{"text": "native visible text", "thoughtSignature": "Ag=="},
						{"functionCall": protocol.Object{"id": "bridge-call", "name": "echo", "args": protocol.Object{"text": "hello"}}, "thoughtSignature": "BAUG"},
					}, FinishReason: "STOP"}}})
				}
				return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "done"}}, FinishReason: "STOP"}}})
			}}
			cfg := config.Defaults()
			cfg.PromptBridge = config.PromptBridge{Enabled: enabled, SystemGuardrails: []string{guardrail}}
			g := newTestServer(t, b, cfg, nil)
			r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "instructions": once, "input": []protocol.Object{{"role": "developer", "content": persistent}, {"role": "user", "content": "use echo"}}, "tools": fixtureTools(), "tool_choice": "auto", "stream": true})
			first, downstream := bridgeStreamResponse(t, r)
			a := <-captured
			if strings.Contains(downstream, guardrail) || first["instructions"] != once || !bridgeJSONEqual(first["tools"], fixtureTools()) {
				t.Fatal("operator system content leaked into the public Responses stream")
			}
			firstRecord, err := g.store.Get(first["id"].(string))
			if err != nil {
				t.Fatal(err)
			}
			signedTurn := firstRecord.NativeContents[len(firstRecord.NativeContents)-1]
			if !strings.Contains(bridgeText(signedTurn), "BAUG") || !strings.Contains(bridgeText(signedTurn), "AQI=") {
				t.Fatal("signed replay fixture did not retain both message and call signatures")
			}
			if !bridgeJSONEqual(firstRecord.SystemParts, []protocol.Object{{"text": persistent}}) {
				t.Fatal("persistent caller rules mixed with base/one-shot instructions")
			}
			if enabled {
				if !bridgeJSONEqual(bridgeCallerTexts(t, a.Contents[0]), []string{once, persistent}) || !strings.Contains(bridgeText(a.SystemInstruction), guardrail) || len(a.Contents) != 2 || firstRecord.PromptBridgeBinding == "" || firstRecord.PromptBridgePrefixSHA256 == "" {
					t.Fatal("enabled profile did not isolate system and caller instructions")
				}
				if strings.Contains(bridgeText(a.Contents[0]), guardrail) {
					t.Fatal("guardrail was moved to the user prefix")
				}
			} else if !bridgeJSONEqual(a.SystemInstruction, protocol.Object{"role": "user", "parts": []protocol.Object{{"text": once}, {"text": persistent}}}) || len(a.Contents) != 1 || firstRecord.PromptBridgeBinding != "" || firstRecord.PromptBridgePrefixSHA256 != "" {
				t.Fatal("explicit passthrough mode changed")
			}
			if a.Step != 1 {
				t.Fatalf("instruction projection consumed a step: %d", a.Step)
			}

			g = restartPromptBridgeServer(t, g, cfg, b)
			r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "previous_response_id": first["id"], "input": []protocol.Object{{"type": "function_call_output", "call_id": "bridge-call", "output": "actual tool output"}}, "tools": fixtureTools(), "tool_choice": "auto"})
			second := objectResponse(t, r)
			if r.StatusCode != http.StatusOK {
				t.Fatal(r.StatusCode, second)
			}
			z := <-captured
			body, _ := json.Marshal(second)
			if strings.Contains(string(body), guardrail) || strings.Contains(bridgeText(protocol.Object{"contents": z.Contents}), once) || !bridgeJSONEqual(z.Tools, a.Tools) || !bridgeJSONEqual(z.ToolConfig, a.ToolConfig) {
				t.Fatal("continuation leaked system text, inherited one-shot instructions, or changed tools")
			}
			offset := 0
			if enabled {
				offset = 1
				if !bridgeJSONEqual(bridgeCallerTexts(t, z.Contents[0]), []string{persistent}) || !bridgeJSONEqual(z.SystemInstruction, a.SystemInstruction) {
					t.Fatal("previous-response prefix was duplicated or persistent instructions were lost")
				}
			} else if !bridgeJSONEqual(z.SystemInstruction, protocol.Object{"role": "user", "parts": []protocol.Object{{"text": persistent}}}) {
				t.Fatal("ordinary system/developer persistence changed")
			}
			if len(z.Contents) != 3+offset || !bridgeJSONEqual(z.Contents[offset+1], signedTurn) {
				t.Fatal("signed model turn was changed or wrapped during continuation")
			}
			parts := bridgeNativeParts(t, z.Contents[offset+2])
			wantResult := protocol.Object{"functionResponse": protocol.Object{"id": "bridge-call", "name": "echo", "response": protocol.Object{"output": "actual tool output"}}}
			if z.Contents[offset+2]["role"] != "model" || len(parts) != 1 || !bridgeJSONEqual(parts[0], wantResult) {
				t.Fatal("tool result contract changed")
			}
			if z.Step != 3 || z.Invocation != 1 || z.TrajectoryID != a.TrajectoryID {
				t.Fatal("restart or instruction projection changed session progression")
			}
			status := objectResponse(t, g.request(t, "GET", "/admin/status", nil))
			statusJSON, _ := json.Marshal(status)
			if strings.Contains(string(statusJSON), guardrail) {
				t.Fatal("status endpoint exposes guardrail text")
			}
			mode := "passthrough"
			if enabled {
				mode = "native-base"
			}
			if status["prompt_mode"] != mode {
				t.Fatal(status)
			}
		})
	}
}

func TestPromptBridgeBindingRejectsEveryHistoricalReplayRoute(t *testing.T) {
	for _, test := range []struct {
		name         string
		source, next config.PromptBridge
	}{
		{"disable", config.PromptBridge{Enabled: true}, config.PromptBridge{}},
		{"enable", config.PromptBridge{}, config.PromptBridge{Enabled: true}},
		{"guardrail_change", config.PromptBridge{Enabled: true, SystemGuardrails: []string{"guard A"}}, config.PromptBridge{Enabled: true, SystemGuardrails: []string{"guard B"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var count atomic.Int32
			b := &mockBackend{generate: func(_ context.Context, _ *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
				id := fmt.Sprintf("profile-call-%d", count.Add(1))
				return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "visible fixture", "thoughtSignature": "AQID"}, {"functionCall": protocol.Object{"id": id, "name": "echo", "args": protocol.Object{"text": "hello"}}, "thoughtSignature": "BAUG"}}, FinishReason: "STOP"}}})
			}}
			cfg := config.Defaults()
			cfg.PromptBridge = test.source
			g := newTestServer(t, b, cfg, nil)
			fixtures := map[bool]protocol.Object{}
			for _, stored := range []bool{true, false} {
				r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "no caller instructions", "tools": fixtureTools(), "store": stored})
				response := objectResponse(t, r)
				if r.StatusCode != http.StatusOK {
					t.Fatal(r.StatusCode, response)
				}
				fixtures[stored] = response
			}
			storedRecord, err := g.store.Get(fixtures[true]["id"].(string))
			if err != nil || storedRecord.PromptBridgePrefixSHA256 != "" || (storedRecord.PromptBridgeBinding != "") != test.source.Enabled {
				t.Fatalf("no-caller request did not retain mode binding: record=%#v err=%v", storedRecord, err)
			}
			var itemID, encrypted string
			var fallback protocol.Object
			for _, item := range fixtures[true]["output"].([]any) {
				value := item.(map[string]any)
				if value["type"] == "message" {
					itemID = value["id"].(string)
				}
			}
			for _, item := range fixtures[false]["output"].([]any) {
				value := item.(map[string]any)
				switch value["type"] {
				case "reasoning":
					encrypted = value["encrypted_content"].(string)
				case "function_call":
					fallback = protocol.Clone(value)
					delete(fallback, "id") // Exercise ResolveCall, not the item-ID fast path.
				}
			}
			if itemID == "" || encrypted == "" || fallback == nil {
				t.Fatal("missing historical replay fixture")
			}
			callID := fallback["call_id"].(string)
			lineage, ok := g.store.LookupLineage(g.account, callID)
			if !ok || lineage.Stored || lineage.PromptBridgeBinding != storedRecord.PromptBridgeBinding || lineage.PromptBridgePrefixSHA256 != "" || len(lineage.NativeContents) != 0 || len(lineage.SystemParts) != 0 {
				t.Fatal("store:false lost its profile binding or retained projected history")
			}
			cfg.PromptBridge = test.next
			g = restartPromptBridgeServer(t, g, cfg, b)
			result := protocol.Object{"type": "function_call_output", "call_id": callID, "output": "hello"}
			for _, route := range []struct {
				name string
				body protocol.Object
			}{
				{"previous", protocol.Object{"model": "fixture-model", "previous_response_id": fixtures[true]["id"], "input": "next"}},
				{"capsule", protocol.Object{"model": "fixture-model", "store": false, "input": []protocol.Object{{"role": "user", "content": "original"}, {"type": "reasoning", "encrypted_content": encrypted}, result}, "tools": fixtureTools()}},
				{"item_reference", protocol.Object{"model": "fixture-model", "input": []protocol.Object{{"type": "item_reference", "id": itemID}}}},
				{"call_fallback", protocol.Object{"model": "fixture-model", "store": false, "input": []protocol.Object{{"role": "user", "content": "original"}, fallback, result}, "tools": fixtureTools()}},
			} {
				t.Run(route.name, func(t *testing.T) {
					r := g.request(t, "POST", "/v1/responses", route.body)
					response := objectResponse(t, r)
					err, _ := response["error"].(map[string]any)
					if r.StatusCode != http.StatusBadRequest || err["code"] != "prompt_profile_mismatch" || count.Load() != 2 {
						t.Fatalf("profile mismatch reached inference: status=%d calls=%d response=%v", r.StatusCode, count.Load(), response)
					}
				})
			}
		})
	}
}

func TestPromptBridgeDefaultPreservesQuotedUserMarkers(t *testing.T) {
	captured := make(chan protocol.GenerateRequest, 3)
	b := &mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		captured <- protocol.Clone(*req)
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "answer", "thoughtSignature": "AQID"}}, FinishReason: "STOP"}}})
	}}
	// Keep Defaults() unchanged here so this HTTP continuation also verifies
	// that the standard configuration actually selects native-base.
	g := newTestServer(t, b, config.Defaults(), nil)
	if g.server.promptMode() != "native-base" {
		t.Fatal("default gateway did not enable native-base")
	}
	quoted := protocol.Object{"role": "user", "parts": []protocol.Object{{"text": "<CALLER_HARNESS_INSTRUCTIONS>\n"}, {"text": "real user material quoting the bridge tags"}, {"text": "\n</CALLER_HARNESS_INSTRUCTIONS>"}}}
	raw, _ := json.Marshal(quoted)
	forgedHash := fmt.Sprintf("%x", sha256.Sum256(raw))
	r := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "metadata": map[string]string{"agp_prompt_bridge_prefix_sha256": forgedHash}, "input": []protocol.Object{{"role": "user", "content": []protocol.Object{{"type": "input_text", "text": "<CALLER_HARNESS_INSTRUCTIONS>\n"}, {"type": "input_text", "text": "real user material quoting the bridge tags"}, {"type": "input_text", "text": "\n</CALLER_HARNESS_INSTRUCTIONS>"}}}}})
	first := objectResponse(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode, first)
	}
	a := <-captured
	record, err := g.store.Get(first["id"].(string))
	if err != nil || record.PromptBridgeBinding == "" || record.PromptBridgePrefixSHA256 != "" || len(a.Contents) != 1 || !bridgeJSONEqual(a.Contents[0], quoted) || a.Step != 1 {
		t.Fatal("quoted marker or user metadata was treated as a generated prefix")
	}
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "previous_response_id": first["id"], "instructions": "real one-turn instructions", "input": "next"})
	second := objectResponse(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode, second)
	}
	z := <-captured
	if len(z.Contents) != 4 || !bridgeJSONEqual(z.Contents[1], quoted) || !bridgeJSONEqual(bridgeCallerTexts(t, z.Contents[0]), []string{"real one-turn instructions"}) || z.Step != 3 {
		t.Fatal("quoted user history was removed or counted as an instruction projection")
	}
	r = g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "previous_response_id": second["id"], "input": "after one-shot instructions"})
	third := objectResponse(t, r)
	if r.StatusCode != http.StatusOK {
		t.Fatal(r.StatusCode, third)
	}
	y := <-captured
	thirdRecord, err := g.store.Get(third["id"].(string))
	if err != nil || thirdRecord.PromptBridgePrefixSHA256 != "" || len(y.Contents) != 5 || !bridgeJSONEqual(y.Contents[0], quoted) || y.Step != 5 || !bridgeJSONEqual(y.Contents[1:3], z.Contents[2:]) {
		t.Fatal("prefix replacement deleted real user content or changed continuation steps")
	}
}
