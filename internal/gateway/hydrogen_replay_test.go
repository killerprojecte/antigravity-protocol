package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type hydrogenReplayBackend struct{ mockBackend }

func (*hydrogenReplayBackend) Models(context.Context) ([]protocol.Model, error) {
	variants := protocol.Object{}
	for _, variant := range []struct {
		effort string
		enum   string
		level  int
	}{
		{"low", "MODEL_PLACEHOLDER_M527", 1},
		{"medium", "MODEL_PLACEHOLDER_M526", 2},
		{"high", "MODEL_PLACEHOLDER_M525", 3},
		{"xhigh", "MODEL_PLACEHOLDER_M528", 100},
	} {
		variants[variant.effort] = protocol.Object{
			"id": "gemini-4-hydrogen-" + variant.effort, "model_enum": variant.enum,
			"supports_thinking": true, "thinking_level": variant.level, "is_gemini": true,
			"max_output_tokens": 262144, "max_input_tokens": 1048576,
			"raw": protocol.Object{"model": variant.enum, "modelProvider": "MODEL_PROVIDER_GOOGLE", "apiProvider": "API_PROVIDER_GOOGLE_GEMINI"},
		}
	}
	return []protocol.Model{{
		ID: "gemini-4-hydrogen", IsGemini: true, SupportsThinking: true, ThinkingLevel: 3,
		MaxOutputTokens: 262144, MaxInputTokens: 1048576,
		Raw: protocol.Object{"_agpThinkingVariants": variants, "_agpThinkingEffort": "high", "_agpNativeModelID": "gemini-4-hydrogen-high"},
	}}, nil
}

func TestHydrogenUnsupportedEffortRejectedBeforeInference(t *testing.T) {
	var calls atomic.Int32
	backend := &hydrogenReplayBackend{mockBackend{generate: func(context.Context, *protocol.GenerateRequest, func(protocol.Chunk) error) (*protocol.Usage, error) {
		calls.Add(1)
		return nil, nil
	}}}
	g := newTestServer(t, backend, config.Defaults(), nil)
	for _, effort := range []string{"none", "max", "minimal", "extra_high", "auto", "unknown"} {
		t.Run(effort, func(t *testing.T) {
			r := g.request(t, "POST", "/v1/responses", protocol.Object{
				"model": "gemini-4-hydrogen", "reasoning": protocol.Object{"effort": effort}, "input": "hello",
			})
			response := objectResponse(t, r)
			errorBody, _ := response["error"].(map[string]any)
			if r.StatusCode != http.StatusBadRequest || errorBody["param"] != "reasoning.effort" || calls.Load() != 0 {
				t.Fatalf("unsupported effort reached inference or lost its parameter error: status=%d calls=%d response=%#v", r.StatusCode, calls.Load(), response)
			}
		})
	}
}

func hydrogenStreamResult(t *testing.T, r *http.Response) protocol.Object {
	t.Helper()
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("stream status %d: %#v", r.StatusCode, objectResponse(t, r))
	}
	scanner := bufio.NewScanner(r.Body)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	for scanner.Scan() {
		if !strings.HasPrefix(scanner.Text(), "data: ") {
			continue
		}
		var event protocol.Object
		if err := json.Unmarshal([]byte(strings.TrimPrefix(scanner.Text(), "data: ")), &event); err != nil {
			t.Fatal(err)
		}
		switch event["type"] {
		case "response.failed", "response.incomplete":
			t.Fatalf("stream did not complete: %#v", event)
		case "response.completed":
			return event["response"].(map[string]any)
		}
	}
	t.Fatalf("missing completion event: %v", scanner.Err())
	return nil
}

// Exercise public-model routing and all native-history paths through HTTP, so
// the public response model cannot accidentally become the signature binding.
func TestHydrogenNativeModelBindsHTTPReplay(t *testing.T) {
	for _, mode := range []string{"capsule", "previous", "call_fallback", "item_reference"} {
		for _, efforts := range [][2]string{{"low", "low"}, {"medium", "medium"}, {"high", "high"}, {"xhigh", "xhigh"}, {"high", "xhigh"}, {"xhigh", "high"}} {
			t.Run(mode+"/"+efforts[0]+"_to_"+efforts[1], func(t *testing.T) {
				const publicModel = "gemini-4-hydrogen"
				const callID = "hydrogen-call"
				const signature = "aHlkcm9nZW4tc2lnbmF0dXJl"
				var count atomic.Int32
				requests := make(chan protocol.GenerateRequest, 2)
				backend := &hydrogenReplayBackend{mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
					requests <- protocol.Clone(*req)
					parts := []protocol.Object{{"text": "done"}}
					if count.Add(1) == 1 {
						parts = []protocol.Object{{"text": "Use the tool", "thought": true}, {"functionCall": protocol.Object{"id": callID, "name": "echo", "args": protocol.Object{"text": "hello"}}, "thoughtSignature": signature}}
					}
					return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: parts, FinishReason: "STOP"}}})
				}}}
				g := newTestServer(t, backend, config.Defaults(), nil)
				stored := mode == "previous" || mode == "item_reference"
				first := hydrogenStreamResult(t, g.request(t, "POST", "/v1/responses", protocol.Object{
					"model": publicModel, "reasoning": protocol.Object{"effort": efforts[0]},
					"input": "Use echo", "tools": fixtureTools(), "store": stored, "stream": true,
					"include": []string{"reasoning.encrypted_content"},
				}))
				native := <-requests
				wantNative := publicModel + "-" + efforts[0]
				if native.Model.ID != wantNative || first["model"] != publicModel {
					t.Fatalf("native/public model identities: native=%q response=%v", native.Model.ID, first["model"])
				}
				lineage, ok := g.store.LookupLineage(g.account, callID)
				if !ok || lineage.ModelID != wantNative {
					t.Fatalf("native model binding missing from stored lineage: %#v", lineage)
				}
				var call protocol.Object
				foundCapsule := false
				for _, item := range first["output"].([]any) {
					value := item.(map[string]any)
					switch value["type"] {
					case "function_call":
						call = value
					case "reasoning":
						codec := &capsuleCodec{store: g.store, account: g.account, promptBinding: g.server.promptBridgeBinding()}
						capsule, err := codec.Decode(value["encrypted_content"].(string))
						if err != nil || capsule.Model != wantNative {
							t.Fatalf("capsule native model binding: model=%q error=%v", capsule.Model, err)
						}
						foundCapsule = true
					}
				}
				if call == nil || !foundCapsule {
					t.Fatal("missing signed tool or reasoning fixture")
				}
				input := []any{protocol.Object{"role": "user", "content": "Use echo"}}
				next := protocol.Object{"model": publicModel, "reasoning": protocol.Object{"effort": efforts[1]}, "tools": fixtureTools(), "store": stored}
				switch mode {
				case "capsule":
					input = append(input, first["output"].([]any)...)
				case "previous":
					next["previous_response_id"] = first["id"]
					input = nil
				case "call_fallback":
					call = protocol.Clone(call)
					delete(call, "id")
					input = append(input, call)
				case "item_reference":
					input = append(input, protocol.Object{"type": "item_reference", "id": call["id"]})
				}
				next["input"] = append(input, protocol.Object{"type": "function_call_output", "call_id": callID, "output": "hello"})
				r := g.request(t, "POST", "/v1/responses", next)
				second := objectResponse(t, r)
				if efforts[0] != efforts[1] {
					if r.StatusCode != http.StatusOK || count.Load() != 2 || second["model"] != publicModel {
						t.Fatalf("cross-variant replay should degrade and succeed: status=%d calls=%d response=%#v", r.StatusCode, count.Load(), second)
					}
					replay := <-requests
					raw, err := json.Marshal(replay.Contents)
					if err != nil || strings.Contains(string(raw), signature) || !strings.Contains(string(raw), "functionResponse") {
						t.Fatalf("cross-variant replay must strip foreign signature while keeping tool response: contents=%s error=%v", raw, err)
					}
					return
				}
				if r.StatusCode != http.StatusOK || count.Load() != 2 || second["model"] != publicModel {
					t.Fatalf("same-variant replay failed: status=%d calls=%d response=%#v", r.StatusCode, count.Load(), second)
				}
				replay := <-requests
				if replay.Model.ID != wantNative {
					t.Fatalf("replay routed to %q, want %q", replay.Model.ID, wantNative)
				}
				raw, err := json.Marshal(replay.Contents)
				if err != nil || !strings.Contains(string(raw), signature) || !strings.Contains(string(raw), "functionResponse") {
					t.Fatalf("native signature or tool response was lost: contents=%s error=%v", raw, err)
				}
			})
		}
	}
}
