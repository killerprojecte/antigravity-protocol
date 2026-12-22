package gateway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/wire"
)

func TestMixedWebSearchNativeRoundTrip(t *testing.T) {
	raw, err := os.ReadFile("../wire/testdata/native-web-search-" + wire.Version + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []protocol.Object `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ route, kind string }{
		{"ccpa", "web_search"}, {"aicode", "web_search_preview"},
		{"ccpa", "functions-only"}, {"aicode", "functions-only"},
	} {
		route := tc.route
		t.Run(route+"/"+tc.kind, func(t *testing.T) {
			var cases []protocol.Object
			for _, row := range fixture.Cases {
				if row["route"] == route {
					cases = append(cases, row)
				}
			}
			if len(cases) != 3 {
				t.Fatal("expected three captured legs")
			}
			var legs atomic.Int32
			searchBody := make(chan []byte, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1internal:loadCodeAssist":
					fmt.Fprint(w, `{"cloudaicompanionProject":"fixture-project","currentTier":{"id":"standard-tier"},"paidTier":{"id":"standard-tier"}}`)
					return
				case "/v1alpha:fetchLicenses":
					fmt.Fprint(w, `{"licenses":[{"userTier":"paid-tier"}]}`)
					return
				case "/v1internal:listExperiments":
					fmt.Fprint(w, `{}`)
					return
				case "/v1internal:fetchAvailableModels":
					fmt.Fprint(w, `{"webSearchModelIds":["gemini-2.5-flash"],"models":{"fixture-model":{"displayName":"Fixture","maxOutputTokens":1024}},"agentModelSorts":[{"groups":[{"modelIds":["fixture-model"]}]}]}`)
					return
				}
				i := int(legs.Add(1)) - 1
				if i >= 3 || r.URL.RequestURI() != cases[i]["path"] {
					t.Errorf("unexpected leg %d: %s", i, r.URL)
					http.Error(w, "unexpected", 400)
					return
				}
				var body protocol.Object
				requestBytes, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				if i == 1 {
					searchBody <- requestBytes
				}
				if err := json.Unmarshal(requestBytes, &body); err != nil {
					t.Error(err)
					return
				}
				inner := body
				if route == "ccpa" {
					inner, _ = body["request"].(protocol.Object)
				}
				if _, present := inner["toolConfig"]; present != cases[i]["tool_config_present"] {
					t.Errorf("leg %d: unexpected toolConfig: %v", i, inner["toolConfig"])
				}
				tools, _ := inner["tools"].([]any)
				if len(tools) != 1 {
					t.Errorf("mixed tool payload: %v", tools)
					http.Error(w, "Please enable tool_config.include_server_side_tool_invocations to use Built-in tools with Function calling.", 400)
					return
				}
				if i == 1 {
					if !reflect.DeepEqual(tools, cases[i]["tools"]) || !reflect.DeepEqual(inner["contents"], cases[i]["contents"]) || !reflect.DeepEqual(inner["generationConfig"], cases[i]["generation_config"]) || body["model"] != cases[i]["model"] || body["requestType"] != cases[i]["request_type"] || inner["labels"] != nil {
						t.Errorf("search request differs from CLI: %#v", body)
					}
				} else {
					decls, _ := tools[0].(protocol.Object)["functionDeclarations"].([]any)
					if len(decls) != 2 || decls[0].(protocol.Object)["name"] != "echo" || !reflect.DeepEqual(decls[1], cases[0]["function"]) {
						t.Errorf("wrong declarations: %v", decls)
					}
					if i == 2 {
						contents, _ := inner["contents"].([]any)
						if len(contents) != 3 || !reflect.DeepEqual(contents[2], cases[i]["result"]) {
							t.Errorf("wrong search history: %v", contents)
						}
					}
				}
				part := protocol.Object{"text": "answer"}
				if i == 0 {
					part = protocol.Object{"functionCall": protocol.Object{"name": "search_web", "id": "fixture-search", "args": protocol.Object{"query": "fixture query", "domain": "example.org"}}}
				}
				if i == 1 {
					part = protocol.Object{"text": "SYNTHETIC_SEARCH_RESULT"}
				}
				payload := protocol.Object{"candidates": []protocol.Object{{"content": protocol.Object{"role": "model", "parts": []protocol.Object{part}}, "finishReason": "STOP"}}, "usageMetadata": protocol.Object{"promptTokenCount": 7, "candidatesTokenCount": 2}}
				if i == 1 {
					payload["modelVersion"] = "search-version-fixture"
				}
				if route == "ccpa" {
					payload = protocol.Object{"response": payload}
				}
				if i == 1 {
					json.NewEncoder(w).Encode(payload)
					return
				}
				data, _ := json.Marshal(payload)
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: %s\n\n", data)
			}))
			defer upstream.Close()
			cfg := config.Defaults()
			cfg.CloudCodeURL = upstream.URL
			cfg.AICodeURL = upstream.URL
			cfg.Route = route
			g := newTestServer(t, nil, cfg, nil)
			var logBuffer bytes.Buffer
			g.server.logger = slog.New(slog.NewJSONHandler(&logBuffer, nil))
			started := objectResponse(t, g.request(t, http.MethodPost, "/admin/trace/start", nil))
			tools := fixtureTools()
			if tc.kind != "functions-only" {
				tools = append(tools, protocol.Object{"type": tc.kind})
			}
			result := objectResponse(t, g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "hi", "tools": tools, "tool_choice": "auto"}))
			if !bridgeJSONEqual(result["tools"], tools) {
				t.Fatalf("gateway changed the client tool list: %v", result["tools"])
			}
			encoded, _ := json.Marshal(result["output"])
			if result["status"] != "completed" || legs.Load() != 3 || !strings.Contains(string(encoded), `"type":"web_search_call"`) || strings.Contains(string(encoded), `"type":"function_call"`) || !strings.Contains(string(encoded), `"text":"answer"`) || result["usage"].(protocol.Object)["total_tokens"] != float64(27) {
				t.Fatalf("legs=%d, response=%v", legs.Load(), result)
			}
			objectResponse(t, g.request(t, http.MethodPost, "/admin/trace/stop", nil))
			connections, _ := traceEvents(t, downloadTrace(t, g, started["session_id"].(string)))
			var searches []capturedTraceEvent
			for _, event := range connections["000000.jsonl"] {
				if event.Direction == "gemini_request" && event.Metadata["search_mode"] != nil {
					searches = append(searches, event)
				}
			}
			if len(searches) != 1 || searches[0].Metadata["search_mode"] != "standalone" || !bytes.Equal(traceBody(t, searches, "gemini_request"), <-searchBody) {
				t.Fatalf("expected exactly one standalone search request in trace: %v", searches)
			}
			// The HTTP response can arrive before the final summary is logged.
			g.server.wg.Wait()
			logs := logBuffer.Bytes()
			if !bytes.Contains(logs, []byte(`"hosted_search_tool":"search_web"`)) {
				t.Fatalf("missing hosted search declaration: %s", logs)
			}
			var entry protocol.Object
			if err := json.NewDecoder(bytes.NewReader(logs)).Decode(&entry); err != nil {
				t.Fatal(err)
			}
			if bytes.Count(logs, []byte("web search request")) != 1 || entry["msg"] != "web search request" || entry["response_id"] != result["id"] || entry["search_mode"] != "standalone" || entry["route"] != route || entry["model_version"] != "search-version-fixture" ||
				entry["input_tokens"] != float64(7) || entry["output_tokens"] != float64(2) || entry["total_tokens"] != float64(9) {
				t.Fatalf("incorrect search log: %s", logs)
			}
			if route == "ccpa" && entry["model"] != "gemini-2.5-flash" || route == "aicode" && (entry["experience"] != "chat-gemini-3.1-pro-low" || entry["catalog_model"] != "gemini-2.5-flash" || entry["model"] != nil) {
				t.Fatalf("wrong search model: %v", entry)
			}
			for _, private := range []string{"fixture query", "SYNTHETIC_SEARCH_RESULT", "fixture-access", "fixture-project"} {
				if strings.Contains(string(logs), private) {
					t.Fatal("private search data in server log")
				}
			}
		})
	}
}
