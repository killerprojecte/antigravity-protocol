package gateway

import (
	"context"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func TestStatelessReplaySeparatesResolvedArgumentsFromSignedCall(t *testing.T) {
	requests := make(chan protocol.GenerateRequest, 2)
	original := protocol.Object{"functionCall": protocol.Object{"id": "call_resolved", "name": "submit", "args": protocol.Object{"mode": "file"}}, "thoughtSignature": "BAUG"}
	backend := &mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		requests <- protocol.Clone(*req)
		part := protocol.Object{"text": "done"}
		if len(req.Contents) == 1 {
			part = protocol.Clone(original)
		}
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{part}, FinishReason: "STOP"}}})
	}}
	g := newTestServer(t, backend, config.Defaults(), nil)
	first := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": "submit", "store": false})
	if body := objectResponse(t, first); first.StatusCode != 200 {
		t.Fatalf("initial call: %#v", body)
	}
	<-requests
	input := []protocol.Object{
		{"role": "user", "content": "submit"},
		{"type": "function_call", "call_id": "call_resolved", "name": "submit", "arguments": `{"reference":"plan.md"}`},
		{"type": "function_call_output", "call_id": "call_resolved", "output": "approved"},
	}
	second := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": input, "store": false})
	if body := objectResponse(t, second); second.StatusCode != 200 {
		t.Fatalf("replay: %#v", body)
	}
	replay := <-requests
	if len(replay.Contents) != 3 || !bridgeJSONEqual(bridgeNativeParts(t, replay.Contents[1])[0], original) {
		t.Fatalf("signed call changed: %#v", replay.Contents)
	}
	result := bridgeNativeParts(t, replay.Contents[2])[0]["functionResponse"]
	want := protocol.Object{"id": "call_resolved", "name": "submit", "response": protocol.Object{"output": "approved", "client_arguments": protocol.Object{"reference": "plan.md"}}}
	if !bridgeJSONEqual(result, want) {
		t.Fatalf("tool result: %#v", result)
	}
}

func TestStatelessReplayRestoresNativeTurnWhenReasoningCapsuleIsOmitted(t *testing.T) {
	requests := make(chan protocol.GenerateRequest, 2)
	var call int
	backend := &mockBackend{generate: func(_ context.Context, req *protocol.GenerateRequest, emit func(protocol.Chunk) error) (*protocol.Usage, error) {
		requests <- protocol.Clone(*req)
		call++
		if call == 1 {
			return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{
				{"text": "visible answer", "thoughtSignature": "AQID"},
				{"functionCall": protocol.Object{"id": "native-call-restore", "name": "lookup", "args": protocol.Object{"query": "x"}}, "thoughtSignature": "BAUG"},
			}, FinishReason: "STOP"}}})
		}
		return nil, emit(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []protocol.Object{{"text": "next turn"}}, FinishReason: "STOP"}}})
	}}
	g := newTestServer(t, backend, config.Defaults(), nil)
	firstInput := []any{protocol.Object{"role": "user", "content": "find x"}}
	firstHTTP := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": firstInput})
	first := objectResponse(t, firstHTTP)
	if firstHTTP.StatusCode != 200 || first["status"] != "completed" {
		t.Fatalf("first response failed: %d %#v", firstHTTP.StatusCode, first)
	}
	<-requests
	output, _ := first["output"].([]any)
	var visible []any
	foundCapsule, foundMessage, foundCall := false, false, false
	for _, value := range output {
		item, _ := value.(map[string]any)
		switch item["type"] {
		case "reasoning":
			if item["encrypted_content"] != nil {
				foundCapsule = true
			}
		case "message":
			visible = append(visible, item)
			foundMessage = true
		case "function_call":
			visible = append(visible, item)
			foundCall = true
		}
	}
	if !foundCapsule || !foundMessage || !foundCall {
		t.Fatalf("fixture did not produce expected output items: %#v", output)
	}
	// Simulate a generic Responses client that preserves ordinary output items
	// but omits the opaque reasoning item from its stateless transcript.
	input := []any{protocol.Object{"role": "user", "content": "find x"}}
	input = append(input, visible...)
	input = append(input,
		protocol.Object{"type": "function_call_output", "call_id": "native-call-restore", "output": "found"},
		protocol.Object{"role": "user", "content": "continue"},
	)
	secondHTTP := g.request(t, "POST", "/v1/responses", protocol.Object{"model": "fixture-model", "input": input})
	second := objectResponse(t, secondHTTP)
	if secondHTTP.StatusCode != 200 || second["status"] != "completed" {
		t.Fatalf("stateless replay failed: %d %#v", secondHTTP.StatusCode, second)
	}
	secondNative := <-requests
	var restored *protocol.Object
	for _, content := range secondNative.Contents {
		if content["role"] != "model" {
			continue
		}
		rawParts, _ := content["parts"].([]any)
		if len(rawParts) == 0 {
			continue
		}
		first, _ := rawParts[0].(map[string]any)
		if first["text"] != nil || first["functionCall"] != nil {
			copy := protocol.Clone(content)
			restored = &copy
			break
		}
	}
	if restored == nil {
		t.Fatalf("native assistant turn was not restored: %#v", secondNative.Contents)
	}
	rawParts, _ := (*restored)["parts"].([]any)
	if len(rawParts) != 2 {
		t.Fatalf("restored native turn has unexpected parts: %#v", rawParts)
	}
	firstPart, _ := rawParts[0].(map[string]any)
	secondPart, _ := rawParts[1].(map[string]any)
	if firstPart["thoughtSignature"] != "AQID" || secondPart["thoughtSignature"] != "BAUG" {
		t.Fatalf("native signatures were not restored: %#v", rawParts)
	}
}
