package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// Exercise the public HTTP decoder, stored history, and native serialization:
// accepting an extension must not forward it to the inference provider.
func TestResponsesUnmappedParametersDroppedBeforeNativeHTTP(t *testing.T) {
	nativeRequests := make(chan []byte, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1internal:listExperiments":
			fmt.Fprint(w, `{}`)
		case "/v1internal:loadCodeAssist":
			fmt.Fprint(w, `{"cloudaicompanionProject":"fixture-project","currentTier":{"id":"standard-tier"},"paidTier":{"id":"standard-tier"}}`)
		case "/v1internal:fetchAvailableModels":
			fmt.Fprint(w, `{"models":{"fixture-model-high":{"displayName":"Fixture","supportsThinking":true,"thinkingLevel":3,"maxOutputTokens":1024,"maxTokens":100000}},"agentModelSorts":[{"displayName":"Fixture","groups":[{"displayName":"Fixture","modelIds":["fixture-model-high"]}]}]}`)
		case "/v1internal:streamGenerateContent":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				http.Error(w, "cannot read request", http.StatusBadRequest)
				return
			}
			select {
			case nativeRequests <- body:
			default:
				t.Error("unexpected extra native inference request")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"fixture reply\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":2,\"totalTokenCount\":12}}}\n\n")
		default:
			t.Errorf("unexpected native endpoint %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	cfg := config.Defaults()
	cfg.CloudCodeURL = upstream.URL
	g := newTestServer(t, nil, cfg, nil)
	tools := fixtureTools()
	tools[0]["strict"] = false
	tools[0]["future_tool"] = "UNMAPPED_REQUEST_SENTINEL_TOOL"

	first := hydrogenStreamResult(t, g.request(t, http.MethodPost, "/v1/responses", protocol.Object{
		"model": "fixture-model", "input": "first user turn", "instructions": "mapped instruction",
		"stream": true, "store": true,
		"temperature": 0.25, "top_p": 0.9, "max_output_tokens": 128,
		"tools": tools, "parallel_tool_calls": false, "truncation": "auto", "service_tier": "priority",
		"reasoning":              protocol.Object{"effort": "high", "summary": "detailed", "future_reasoning": "UNMAPPED_REQUEST_SENTINEL_REASONING"},
		"text":                   protocol.Object{"format": protocol.Object{"type": "text"}, "verbosity": "low", "future_text": "UNMAPPED_REQUEST_SENTINEL_TEXT"},
		"metadata":               protocol.Object{"fixture": "retained metadata"},
		"conversation":           protocol.Object{"id": "UNMAPPED_REQUEST_SENTINEL_CONVERSATION"},
		"prompt_cache_retention": "24h", "include": []string{"UNMAPPED_REQUEST_SENTINEL_INCLUDE"},
		"stream_options":  protocol.Object{"future_option": "UNMAPPED_REQUEST_SENTINEL_STREAM"},
		"client_metadata": protocol.Object{"caller": "UNMAPPED_REQUEST_SENTINEL_METADATA"},
		"future_optional": protocol.Object{"nested": []any{true, 123, "UNMAPPED_REQUEST_SENTINEL_FUTURE"}},
	}))
	if first["status"] != "completed" || first["model"] != "fixture-model" {
		t.Fatalf("supported response fields changed: %#v", first)
	}
	metadata, _ := first["metadata"].(map[string]any)
	if metadata["fixture"] != "retained metadata" {
		t.Fatalf("mapped local metadata was dropped: %#v", first["metadata"])
	}
	if first["parallel_tool_calls"] != true || first["truncation"] != "disabled" || first["service_tier"] != "default" {
		t.Fatalf("response claimed discarded options took effect: %#v", first)
	}
	responseJSON, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(responseJSON, []byte("UNMAPPED_REQUEST_SENTINEL_")) {
		t.Fatal("response echoed discarded parameter data")
	}
	responseReasoning, _ := first["reasoning"].(map[string]any)
	responseText, _ := first["text"].(map[string]any)
	if responseReasoning["effort"] != "high" || responseReasoning["summary"] != nil || responseText["verbosity"] != nil {
		t.Fatalf("nested response options were not normalized: reasoning=%#v text=%#v", responseReasoning, responseText)
	}
	id, _ := first["id"].(string)
	if id == "" {
		t.Fatal("streaming response did not return a stored response ID")
	}
	secondHTTP := g.request(t, http.MethodPost, "/v1/responses", protocol.Object{
		"model": "fixture-model", "previous_response_id": id, "input": "second user turn",
		"conversation":    protocol.Object{"id": "UNMAPPED_REQUEST_SENTINEL_CONVERSATION"},
		"client_metadata": "UNMAPPED_REQUEST_SENTINEL_FOLLOWUP", "future_optional": []any{"UNMAPPED_REQUEST_SENTINEL_FUTURE"},
	})
	second := objectResponse(t, secondHTTP)
	if secondHTTP.StatusCode != http.StatusOK || second["status"] != "completed" {
		t.Fatalf("stored followup failed: status=%d body=%#v", secondHTTP.StatusCode, second)
	}

	bodies := make([][]byte, 2)
	requests := make([]protocol.Object, 2)
	for i := range bodies {
		select {
		case bodies[i] = <-nativeRequests:
		default:
			t.Fatalf("native inference request %d was not made", i+1)
		}
		for _, forbidden := range []string{"client_metadata", "future_optional", "future_reasoning", "future_text", "future_tool", "UNMAPPED_REQUEST_SENTINEL_"} {
			if bytes.Contains(bodies[i], []byte(forbidden)) {
				t.Errorf("native request %d leaked unmapped data %q", i+1, forbidden)
			}
		}
		var envelope protocol.Object
		if err := json.Unmarshal(bodies[i], &envelope); err != nil {
			t.Fatal(err)
		}
		requests[i], _ = envelope["request"].(map[string]any)
		if envelope["model"] != "fixture-model-high" || requests[i] == nil {
			t.Fatalf("invalid native envelope: %#v", envelope)
		}
	}
	generation, _ := requests[0]["generationConfig"].(map[string]any)
	if generation["temperature"] != 0.25 || generation["topP"] != 0.9 || generation["maxOutputTokens"] != float64(128) {
		t.Fatalf("mapped generation options were lost: %#v", generation)
	}
	thinking, _ := generation["thinkingConfig"].(map[string]any)
	if thinking["thinkingLevel"] != "HIGH" {
		t.Fatalf("mapped reasoning effort was lost: %#v", thinking)
	}
	if !bytes.Contains(bodies[0], []byte(`"functionDeclarations"`)) || !bytes.Contains(bodies[0], []byte(`"name":"echo"`)) {
		t.Error("mapped function tool was dropped")
	}
	for _, text := range []string{"first user turn", "mapped instruction"} {
		if !bytes.Contains(bodies[0], []byte(text)) {
			t.Errorf("first native request lost %q", text)
		}
	}
	for _, text := range []string{"first user turn", "fixture reply", "second user turn"} {
		if !bytes.Contains(bodies[1], []byte(text)) {
			t.Errorf("stored native history lost %q", text)
		}
	}
	if bytes.Contains(bodies[1], []byte("mapped instruction")) {
		t.Error("one-turn instructions incorrectly persisted into followup")
	}
	if requests[0]["sessionId"] == nil || requests[0]["sessionId"] != requests[1]["sessionId"] {
		t.Error("native session changed across the stored followup")
	}
}

func TestResponsesUnmappedParametersDoNotBypassMappedValidation(t *testing.T) {
	var calls atomic.Int32
	backend := &mockBackend{generate: func(context.Context, *protocol.GenerateRequest, func(protocol.Chunk) error) (*protocol.Usage, error) {
		calls.Add(1)
		return nil, nil
	}}
	g := newTestServer(t, backend, config.Defaults(), nil)
	for _, tc := range []struct {
		name  string
		field string
		value any
	}{
		{"temperature_type", "temperature", "warm"},
		{"max_output_tokens_type", "max_output_tokens", protocol.Object{"value": 128}},
		{"stream_type", "stream", "true"},
		{"temperature_range", "temperature", 3},
		{"top_p_range", "top_p", 2},
		{"max_output_tokens_range", "max_output_tokens", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := protocol.Object{
				"model": "fixture-model", "input": "hello",
				"client_metadata": protocol.Object{"caller": "fixture"}, "future_optional": true,
			}
			req[tc.field] = tc.value
			r := g.request(t, http.MethodPost, "/v1/responses", req)
			body := objectResponse(t, r)
			errorBody, _ := body["error"].(map[string]any)
			message, _ := errorBody["message"].(string)
			if r.StatusCode != http.StatusBadRequest || !strings.Contains(message, tc.field) || calls.Load() != 0 {
				t.Fatalf("mapped validation changed: status=%d calls=%d response=%#v", r.StatusCode, calls.Load(), body)
			}
		})
	}
}
