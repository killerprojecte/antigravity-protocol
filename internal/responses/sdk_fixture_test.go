package responses

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// Export a fixture emitted by the real adapter for external SDK conformance
// checks. Set AGY_RESPONSES_SDK_FIXTURE to an output path; no network is used.
// AGY_RESPONSES_SDK_SCENARIO selects basic (default) or interleaved.
func TestSDKFixtureExport(t *testing.T) {
	path := os.Getenv("AGY_RESPONSES_SDK_FIXTURE")
	if path == "" {
		t.Skip("optional external SDK fixture export")
	}
	interleaved := sdkFixtureInterleaved(t)
	var events []Object
	s := NewStream(testRequest(), StreamOptions{ID: "resp_sdk_fixture", CreatedAt: 123, Codec: testCodec{}, Emit: func(e Object) error { events = append(events, e); return nil }})
	if interleaved {
		push(t, s, Object{"text": "Inspect ", "thought": true, "thoughtSignature": "AQ=="})
		push(t, s, Object{"text": "I will "})
	} else {
		push(t, s, Object{"text": "Inspect ", "thought": true}, Object{"text": "the file.", "thought": true}, Object{"text": "I will inspect it."})
	}
	push(t, s, Object{"functionCall": Object{"name": "read_file", "id": "native-sdk-call"}, "thoughtSignature": "AQIDBA=="})
	push(t, s, Object{"functionCall": Object{"partialArgs": []Object{{"stringValue": "{\"Path\":"}}}})
	push(t, s, Object{"functionCall": Object{"partialArgs": []Object{{"stringValue": "\"README.md\"}"}}}})
	if interleaved {
		push(t, s, Object{"text": "the file.", "thought": true})
		push(t, s, Object{"text": "inspect it.", "thoughtSignature": "Ag=="})
		// Three padded base64 fragments span thought/text/signature-only parts
		// and distinct upstream chunks. They must become bytes 01 02 03, not
		// a concatenation of the strings or the first fragment alone.
		push(t, s, Object{"thoughtSignature": "Aw=="})
	}
	response, err := s.Finish(&protocol.Usage{InputTokens: 20, CachedTokens: 5, OutputTokens: 9, ReasoningTokens: 3})
	if err != nil {
		t.Fatal(err)
	}
	if !schemasEqual(s.NativeOutput(), []Object{sdkExpectedNativeContent(interleaved)}) {
		t.Fatalf("SDK export contains incorrect native history: %#v", s.NativeOutput())
	}
	items, _ := objects(response["output"])
	expectedItems := 3
	if interleaved {
		expectedItems = 4
	}
	if len(items) != expectedItems {
		t.Fatalf("SDK export output item count: got %d want %d", len(items), expectedItems)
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
	if !schemasEqual(converted.Native.Contents[1], sdkExpectedNativeContent(sdkFixtureInterleaved(t))) {
		t.Fatalf("Pi replay changed the complete native turn: %#v", converted.Native.Contents[1])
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
	if !schemasEqual(converted.Native.Contents[1], sdkExpectedNativeContent(sdkFixtureInterleaved(t))) {
		t.Fatalf("OpenCode replay changed the complete native turn: %#v", converted.Native.Contents[1])
	}
	resultParts, _ := objects(converted.Native.Contents[2]["parts"])
	result, _ := asObject(resultParts[0]["functionResponse"])
	if str(converted.Native.Contents[2]["role"]) != "model" || str(result["id"]) != "native-sdk-call" {
		t.Fatal(converted.Native.Contents[2])
	}
}

func sdkFixtureInterleaved(t *testing.T) bool {
	t.Helper()
	switch scenario := os.Getenv("AGY_RESPONSES_SDK_SCENARIO"); scenario {
	case "", "basic":
		return false
	case "interleaved":
		return true
	default:
		t.Fatalf("unknown SDK fixture scenario %q", scenario)
		return false
	}
}

func sdkExpectedNativeContent(interleaved bool) Object {
	text := Object{"text": "I will inspect it."}
	if interleaved {
		text["thoughtSignature"] = "AQID"
	}
	return Object{"role": "model", "parts": []Object{
		{"text": "Inspect the file.", "thought": true},
		text,
		{"functionCall": Object{"id": "native-sdk-call", "name": "read_file", "args": Object{"Path": "README.md"}}, "thoughtSignature": "AQIDBA=="},
	}}
}
