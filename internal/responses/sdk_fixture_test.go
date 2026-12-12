package responses

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

const sdkHarnessInstructions = "Use the supplied tools.\nAGENTS.md: keep project rules and local tool permissions."

// Export a fixture emitted by the real adapter for external SDK conformance
// checks. Set AGY_RESPONSES_SDK_FIXTURE to an output path; no network is used.
// AGY_RESPONSES_SDK_SCENARIO selects basic (default), interleaved, or
// unsigned-interleaved (an empty-summary capsule emitted at completion).
func TestSDKFixtureExport(t *testing.T) {
	path := os.Getenv("AGY_RESPONSES_SDK_FIXTURE")
	if path == "" {
		t.Skip("optional external SDK fixture export")
	}
	interleaved := sdkFixtureInterleaved(t)
	unsigned := os.Getenv("AGY_RESPONSES_SDK_SCENARIO") == "unsigned-interleaved"
	var events []Object
	s := NewStream(testRequest(), StreamOptions{ID: "resp_sdk_fixture", CreatedAt: 123, Codec: testCodec{}, Emit: func(e Object) error { events = append(events, e); return nil }})
	if interleaved {
		if !unsigned {
			push(t, s, Object{"text": "Inspect ", "thought": true, "thoughtSignature": "AQ=="})
		}
		push(t, s, Object{"text": "I will "})
	} else {
		push(t, s, Object{"text": "Inspect ", "thought": true}, Object{"text": "the file.", "thought": true}, Object{"text": "I will inspect it."})
	}
	call := Object{"functionCall": Object{"name": "read_file", "id": "native-sdk-call"}}
	if !unsigned {
		call["thoughtSignature"] = "AQIDBA=="
	}
	push(t, s, call)
	push(t, s, Object{"functionCall": Object{"partialArgs": []Object{{"stringValue": "{\"Path\":"}}}})
	push(t, s, Object{"functionCall": Object{"partialArgs": []Object{{"stringValue": "\"README.md\"}"}}}})
	if interleaved {
		if unsigned {
			push(t, s, Object{"text": "inspect it."})
		} else {
			push(t, s, Object{"text": "the file.", "thought": true})
			push(t, s, Object{"text": "inspect it.", "thoughtSignature": "Ag=="})
			// Three padded base64 fragments span thought/text/signature-only parts
			// and distinct upstream chunks. They must become bytes 01 02 03, not
			// a concatenation of the strings or the first fragment alone.
			push(t, s, Object{"thoughtSignature": "Aw=="})
		}
	}
	usage := &protocol.Usage{InputTokens: 20, CachedTokens: 5, OutputTokens: 9, ReasoningTokens: 3}
	if unsigned {
		usage.ReasoningTokens = 0
	}
	response, err := s.Finish(usage)
	if err != nil {
		t.Fatal(err)
	}
	if !schemasEqual(s.NativeOutput(), []Object{sdkExpectedNativeContent(interleaved, unsigned)}) {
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
	sdkReplayImport(t, "Pi", "AGY_PI_REPLAY_FIXTURE")
}

func TestOpenCodeSDKReplayImport(t *testing.T) {
	sdkReplayImport(t, "OpenCode", "AGY_OPENCODE_REPLAY_FIXTURE")
}

func TestOpenAISDKReplayImport(t *testing.T) {
	sdkReplayImport(t, "OpenAI", "AGY_OPENAI_REPLAY_FIXTURE")
}

// Run each real SDK's second request through both prompt modes. The bridge is
// request-side only: changing it must not alter the decoded signed turn, tool
// declarations, tool result, or original Responses input.
func sdkReplayImport(t *testing.T, client, env string) {
	t.Helper()
	path := os.Getenv(env)
	if path == "" {
		t.Skipf("optional external %s SDK replay import", client)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var request Request
	if err := json.Unmarshal(data, &request); err != nil {
		t.Fatal(err)
	}
	preserved, err := Convert(request, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if err != nil {
		t.Fatal(err)
	}
	callerParts, ok := objects(preserved.Native.SystemInstruction["parts"])
	if !ok {
		t.Fatalf("%s SDK did not send its system prompt: %#v", client, preserved.Native.SystemInstruction)
	}
	var callerText strings.Builder
	for _, part := range callerParts {
		callerText.WriteString(str(part["text"]))
	}
	if !strings.Contains(callerText.String(), sdkHarnessInstructions) {
		t.Fatalf("%s SDK changed or omitted its harness instructions: %q", client, callerText.String())
	}
	interleaved := sdkFixtureInterleaved(t)
	unsigned := os.Getenv("AGY_RESPONSES_SDK_SCENARIO") == "unsigned-interleaved"
	for _, mode := range []string{"preserve", "native-base"} {
		t.Run(mode, func(t *testing.T) {
			converted := preserved
			offset := 0
			if mode == "native-base" {
				baseParts := []Object{{"text": "fixture native base"}}
				converted, err = Convert(request, ConvertOptions{
					Model: testModel(), Codec: testCodec{},
					PromptBridge: &PromptBridgeOptions{SystemParts: baseParts, Binding: "sdk-fixture-native-base"},
				})
				if err != nil {
					t.Fatal(err)
				}
				if !schemasEqual(converted.Native.SystemInstruction, Object{"role": "user", "parts": baseParts}) {
					t.Fatalf("native base is not the only system instruction: %#v", converted.Native.SystemInstruction)
				}
				wantPrefixParts := []Object{{"text": "<CALLER_HARNESS_INSTRUCTIONS>\n"}}
				wantPrefixParts = append(wantPrefixParts, callerParts...)
				wantPrefixParts = append(wantPrefixParts, Object{"text": "\n</CALLER_HARNESS_INSTRUCTIONS>"})
				if len(converted.Native.Contents) == 0 || !schemasEqual(converted.Native.Contents[0], Object{"role": "user", "parts": wantPrefixParts}) {
					t.Fatalf("caller instructions were not preserved in one leading user content: %#v", converted.Native.Contents)
				}
				if converted.PromptBridgePrefix == nil || converted.PromptBridgePrefix.Binding != "sdk-fixture-native-base" || converted.PromptBridgePrefix.SHA256 == "" {
					t.Fatalf("missing trusted prompt prefix metadata: %#v", converted.PromptBridgePrefix)
				}
				if !schemasEqual(converted.Native.Contents[1:], preserved.Native.Contents) ||
					!schemasEqual(converted.Native.Tools, preserved.Native.Tools) ||
					!schemasEqual(converted.Input, preserved.Input) ||
					!schemasEqual(converted.SystemParts, preserved.SystemParts) {
					t.Fatal("prompt bridge changed conversation content, tools, original input, or persistent instructions")
				}
				offset = 1
			} else if converted.PromptBridgePrefix != nil {
				t.Fatalf("preserve mode created prompt bridge state: %#v", converted.PromptBridgePrefix)
			}
			if len(converted.Native.Contents) != 3+offset {
				t.Fatalf("duplicate or missing signed history: %#v", converted.Native.Contents)
			}
			if !schemasEqual(converted.Native.Contents[1+offset], sdkExpectedNativeContent(interleaved, unsigned)) {
				t.Fatalf("%s replay changed the complete native turn: %#v", client, converted.Native.Contents[1+offset])
			}
			resultParts, _ := objects(converted.Native.Contents[2+offset]["parts"])
			if len(resultParts) != 1 {
				t.Fatalf("unexpected tool result parts: %#v", resultParts)
			}
			result, _ := asObject(resultParts[0]["functionResponse"])
			if str(converted.Native.Contents[2+offset]["role"]) != "model" ||
				str(result["id"]) != "native-sdk-call" || str(result["name"]) != "read_file" ||
				!schemasEqual(result["response"], Object{"output": "file contents"}) {
				t.Fatal(converted.Native.Contents[2+offset])
			}
		})
	}
}

func sdkFixtureInterleaved(t *testing.T) bool {
	t.Helper()
	switch scenario := os.Getenv("AGY_RESPONSES_SDK_SCENARIO"); scenario {
	case "", "basic":
		return false
	case "interleaved", "unsigned-interleaved":
		return true
	default:
		t.Fatalf("unknown SDK fixture scenario %q", scenario)
		return false
	}
}

func sdkExpectedNativeContent(interleaved, unsigned bool) Object {
	text := Object{"text": "I will inspect it."}
	if interleaved && !unsigned {
		text["thoughtSignature"] = "AQID"
	}
	call := Object{"functionCall": Object{"id": "native-sdk-call", "name": "read_file", "args": Object{"Path": "README.md"}}}
	parts := []Object{}
	if !unsigned {
		parts = append(parts, Object{"text": "Inspect the file.", "thought": true})
		call["thoughtSignature"] = "AQIDBA=="
	}
	parts = append(parts, text, call)
	return Object{"role": "model", "parts": parts}
}
