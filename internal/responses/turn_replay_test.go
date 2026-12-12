package responses

import (
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func TestResolveNativeTurnWithoutReasoningCapsule(t *testing.T) {
	message := Object{
		"id": "msg_turn_1", "type": "message", "role": "assistant", "status": "completed",
		"content": []Object{{"type": "output_text", "text": "Visible answer"}},
	}
	call := Object{
		"id": "fc_turn_1", "type": "function_call", "status": "completed",
		"call_id": "native-call-1", "name": "lookup", "arguments": `{"query":"x"}`,
	}
	turn := []Object{{
		"role": "model",
		"parts": []Object{
			{"text": "Visible answer", "thoughtSignature": "AQID"},
			{"functionCall": Object{"id": "native-call-1", "name": "lookup", "args": Object{"query": "x"}}, "thoughtSignature": "BAUG"},
		},
	}}
	items := []any{
		Object{"role": "user", "content": "find x"},
		message,
		call,
		Object{"type": "function_call_output", "call_id": "native-call-1", "output": "found"},
	}
	req := Request{Model: "gemini-native", Input: items}
	opts := ConvertOptions{
		Model: testModel(),
		ResolveTurn: func(id string) (string, []Object, Object, bool) {
			switch id {
			case "msg_turn_1":
				return "resp_turn_1", turn, message, true
			case "fc_turn_1":
				return "resp_turn_1", turn, call, true
			default:
				return "", nil, nil, false
			}
		},
	}
	converted, err := Convert(req, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(converted.Native.Contents) != 3 {
		t.Fatalf("native turn was duplicated or tool result lost: %#v", converted.Native.Contents)
	}
	if !schemasEqual(converted.Native.Contents[1], turn[0]) {
		t.Fatalf("native turn/signatures were not restored: %#v", converted.Native.Contents[1])
	}
	parts, _ := objects(converted.Native.Contents[1]["parts"])
	if parts[0]["thoughtSignature"] != "AQID" || parts[1]["thoughtSignature"] != "BAUG" {
		t.Fatalf("native signatures were lost: %#v", parts)
	}
	response, _ := asObject(converted.Native.Contents[2]["parts"].([]Object)[0]["functionResponse"])
	if response["id"] != "native-call-1" || response["name"] != "lookup" {
		t.Fatalf("tool response was not paired with restored native call: %#v", response)
	}
}

func TestResolveNativeTurnRejectsModifiedVisibleOutput(t *testing.T) {
	original := Object{
		"id": "msg_turn_2", "type": "message", "role": "assistant", "status": "completed",
		"content": []Object{{"type": "output_text", "text": "original"}},
	}
	modified := protocol.Clone(original)
	modified["content"] = []Object{{"type": "output_text", "text": "modified"}}
	req := Request{Model: "gemini-native", Input: []any{modified}}
	_, err := Convert(req, ConvertOptions{
		Model: testModel(),
		ResolveTurn: func(id string) (string, []Object, Object, bool) {
			return "resp_turn_2", []Object{{"role": "model", "parts": []Object{{"text": "original", "thoughtSignature": "AQID"}}}}, original, id == "msg_turn_2"
		},
	})
	if err == nil {
		t.Fatal("modified assistant output was accepted as a signed native turn")
	}
}
