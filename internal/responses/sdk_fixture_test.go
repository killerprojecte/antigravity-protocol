package responses

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// Export a fixture emitted by the real adapter for external SDK conformance
// checks. Set AGY_RESPONSES_SDK_FIXTURE to an output path; no network is used.
func TestSDKFixtureExport(t *testing.T) {
	path := os.Getenv("AGY_RESPONSES_SDK_FIXTURE")
	if path == "" {
		t.Skip("optional external SDK fixture export")
	}
	var events []Object
	s := NewStream(testRequest(), StreamOptions{ID: "resp_sdk_fixture", CreatedAt: 123, Codec: testCodec{}, Emit: func(e Object) error { events = append(events, e); return nil }})
	push(t, s, Object{"text": "Inspect ", "thought": true}, Object{"text": "the file.", "thought": true}, Object{"text": "I will inspect it."}, Object{"functionCall": Object{"name": "read_file", "id": "native-sdk-call"}, "thoughtSignature": "AQIDBA=="})
	push(t, s, Object{"functionCall": Object{"partialArgs": []Object{{"stringValue": "{\"Path\":"}}}})
	push(t, s, Object{"functionCall": Object{"partialArgs": []Object{{"stringValue": "\"README.md\"}"}}}})
	if _, err := s.Finish(&protocol.Usage{InputTokens: 20, CachedTokens: 5, OutputTokens: 9, ReasoningTokens: 3}); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(events, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

// Verify the actual Pi-generated second-turn payload against the same adapter
// and state codec used to produce the first-turn SDK fixture.
func TestPiSDKReplayImport(t *testing.T) {
	path := os.Getenv("AGY_PI_REPLAY_FIXTURE")
	if path == "" {
		t.Skip("optional external Pi SDK replay import")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var request Request
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	converted, err := Convert(request, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(converted.Native.Contents) != 3 {
		t.Fatalf("duplicate or missing signed history: %#v", converted.Native.Contents)
	}
	parts, _ := objects(converted.Native.Contents[1]["parts"])
	call, _ := asObject(parts[len(parts)-1]["functionCall"])
	if str(call["id"]) != "native-sdk-call" || parts[len(parts)-1]["thoughtSignature"] != "AQIDBA==" {
		t.Fatal(parts)
	}
	resultParts, _ := objects(converted.Native.Contents[2]["parts"])
	result, _ := asObject(resultParts[0]["functionResponse"])
	if str(converted.Native.Contents[2]["role"]) != "model" || str(result["id"]) != "native-sdk-call" {
		t.Fatal(converted.Native.Contents[2])
	}
}

func TestOpenCodeSDKReplayImport(t *testing.T) {
	path := os.Getenv("AGY_OPENCODE_REPLAY_FIXTURE")
	if path == "" {
		t.Skip("optional external OpenCode SDK replay import")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var request Request
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	converted, err := Convert(request, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(converted.Native.Contents) != 3 {
		t.Fatalf("duplicate or missing signed history: %#v", converted.Native.Contents)
	}
	parts, _ := objects(converted.Native.Contents[1]["parts"])
	call, _ := asObject(parts[len(parts)-1]["functionCall"])
	if str(call["id"]) != "native-sdk-call" || parts[len(parts)-1]["thoughtSignature"] != "AQIDBA==" {
		t.Fatal(parts)
	}
	resultParts, _ := objects(converted.Native.Contents[2]["parts"])
	result, _ := asObject(resultParts[0]["functionResponse"])
	if str(converted.Native.Contents[2]["role"]) != "model" || str(result["id"]) != "native-sdk-call" {
		t.Fatal(converted.Native.Contents[2])
	}
}
