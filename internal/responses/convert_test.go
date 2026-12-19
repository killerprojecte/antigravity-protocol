package responses

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func testModel() protocol.Model {
	return protocol.Model{ID: "gemini-native", Name: "Gemini", IsGemini: true, SupportsThinking: true, ThinkingBudget: 1024, MaxOutputTokens: 8192}
}
func testRequest() Request { return Request{Model: "gemini-native", Input: "hello"} }
func jsonRequest(t *testing.T, s string) Request {
	t.Helper()
	var r Request
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

type testCodec struct{}

func (testCodec) Encode(c Capsule) (string, error) {
	b, e := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b), e
}
func (testCodec) Decode(s string) (Capsule, error) {
	b, e := base64.RawURLEncoding.DecodeString(s)
	if e != nil {
		return Capsule{}, e
	}
	var c Capsule
	e = json.Unmarshal(b, &c)
	return c, e
}

func TestConvertInstructionsToolHistoryAndNativeDefaults(t *testing.T) {
	r := jsonRequest(t, `{"model":"gemini-native","instructions":"outer","input":[{"role":"developer","content":"rules"},{"role":"user","content":"read file"},{"type":"function_call","call_id":"native-1","name":"read_file","arguments":"{\"Path\":\"x\"}"},{"type":"function_call_output","call_id":"native-1","output":"file contents"}],"tools":[{"type":"function","name":"read_file","parameters":{"type":"object","properties":{"Path":{"type":"string"}},"required":["Path"],"additionalProperties":false},"strict":true}],"tool_choice":"auto"}`)
	c, e := Convert(r, ConvertOptions{Model: testModel()})
	if e != nil {
		t.Fatal(e)
	}
	if str(c.Native.SystemInstruction["role"]) != "user" {
		t.Fatal(c.Native.SystemInstruction)
	}
	parts, _ := objects(c.Native.SystemInstruction["parts"])
	if str(parts[0]["text"]) != "outer" || str(parts[1]["text"]) != "rules" {
		t.Fatal(parts)
	}
	if len(c.Native.Contents) != 3 {
		t.Fatal(c.Native.Contents)
	}
	last := c.Native.Contents[2]
	if str(last["role"]) != "model" {
		t.Fatalf("Native tool output role must be model: %#v", last)
	}
	responseParts, _ := objects(last["parts"])
	fr, _ := asObject(responseParts[0]["functionResponse"])
	if str(fr["id"]) != "native-1" || str(fr["name"]) != "read_file" {
		t.Fatal(fr)
	}
	want := Object{"maxOutputTokens": 8192, "thinkingConfig": Object{"includeThoughts": true, "thinkingBudget": 1024}}
	if !schemasEqual(c.Native.GenerationConfig, want) {
		t.Fatalf("generation got %v want %v", c.Native.GenerationConfig, want)
	}
	if c.Native.ToolConfig != nil {
		t.Fatalf("automatic tool selection must preserve native toolConfig omission: %#v", c.Native.ToolConfig)
	}
	decls, _ := objects(c.Native.Tools[0]["functionDeclarations"])
	schema, _ := asObject(decls[0]["parameters"])
	if schema["type"] != "OBJECT" {
		t.Fatal(schema)
	}
}

func TestSchemaFallbackRetainsAllConstraints(t *testing.T) {
	r := jsonRequest(t, `{"model":"gemini-native","input":"x","tools":[{"type":"function","name":"f","parameters":{"type":"object","properties":{"n":{"type":"integer","enum":[1,2],"exclusiveMinimum":0}},"unevaluatedProperties":false}}]}`)
	c, e := Convert(r, ConvertOptions{Model: testModel()})
	if e != nil {
		t.Fatal(e)
	}
	decls, _ := objects(c.Native.Tools[0]["functionDeclarations"])
	if _, ok := decls[0]["parameters"]; ok {
		t.Fatal("unsupported constraints must not be stripped")
	}
	if !schemasEqual(decls[0]["parametersJsonSchema"], r.Tools[0]["parameters"]) {
		t.Fatal(decls)
	}
}

func TestToolChoicesAndReasoningEffort(t *testing.T) {
	r := jsonRequest(t, `{"model":"gemini-native","input":"x","reasoning":{"effort":"xhigh","summary":"auto"},"tools":[{"type":"function","name":"f"}],"tool_choice":{"type":"function","name":"f"}}`)
	c, e := Convert(r, ConvertOptions{Model: testModel()})
	if e != nil {
		t.Fatal(e)
	}
	tc, _ := asObject(c.Native.GenerationConfig["thinkingConfig"])
	if tc["thinkingLevel"] != 7 {
		t.Fatal(tc)
	}
	if _, ok := tc["thinkingBudget"]; ok {
		t.Fatal(tc)
	}
	fcc, _ := asObject(c.Native.ToolConfig["functionCallingConfig"])
	if fcc["mode"] != "ANY" || !reflect.DeepEqual(fcc["allowedFunctionNames"], []string{"f"}) {
		t.Fatal(fcc)
	}
	r.Reasoning = Object{"effort": "none"}
	c, e = Convert(r, ConvertOptions{Model: testModel()})
	if e != nil {
		t.Fatal(e)
	}
	tc, _ = asObject(c.Native.GenerationConfig["thinkingConfig"])
	if tc["includeThoughts"] != false || tc["thinkingBudget"] != 0 {
		t.Fatal(tc)
	}
}

func TestToolChoiceWithoutFunctionToolsIsOmitted(t *testing.T) {
	for _, choice := range []any{"auto", "none", "required"} {
		t.Run(choice.(string), func(t *testing.T) {
			req := testRequest()
			req.ToolChoice = choice
			converted, err := Convert(req, ConvertOptions{Model: testModel()})
			if err != nil {
				t.Fatalf("tool_choice %q without tools should be a no-op: %v", choice, err)
			}
			if len(converted.Native.Tools) != 0 {
				t.Fatalf("unexpected native tools: %#v", converted.Native.Tools)
			}
			if converted.Native.ToolConfig != nil {
				t.Fatalf("tool config must be omitted without function declarations: %#v", converted.Native.ToolConfig)
			}
		})
	}
}

func TestNamedToolChoiceWithoutFunctionToolsStillFails(t *testing.T) {
	req := testRequest()
	req.ToolChoice = Object{"type": "function", "name": "missing"}
	_, err := Convert(req, ConvertOptions{Model: testModel()})
	var converted *Error
	if !errors.As(err, &converted) || converted.Param != "tool_choice.name" {
		t.Fatalf("named choice without a declared function must remain invalid, got %v", err)
	}
}

func TestUnsupportedConversationAndToolStructureFailClearly(t *testing.T) {
	cases := []string{
		`{"model":"gemini-native","input":[{"type":"function_call_output","call_id":"missing","output":"x"}]}`,
		`{"model":"gemini-native","input":[{"role":"user","content":[{"type":"input_image","file_id":"file_123"}]}]}`,
	}
	for _, body := range cases {
		t.Run(body, func(t *testing.T) {
			_, e := Convert(jsonRequest(t, body), ConvertOptions{Model: testModel()})
			var expected *Error
			if !errors.As(e, &expected) || expected.Param == "" {
				t.Fatalf("want actionable Error, got %v", e)
			}
		})
	}
}

func TestHostedToolsMappingAndDrop(t *testing.T) {
	// web_search and web_search_preview translate to native googleSearch, while
	// unsupported hosted tools like image_generation are dropped.
	r := jsonRequest(t, `{"model":"gemini-native","input":"hi","tools":[{"type":"image_generation"},{"type":"web_search"},{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}}]}`)
	c, e := Convert(r, ConvertOptions{Model: testModel()})
	if e != nil {
		t.Fatalf("unexpected error: %v", e)
	}
	if len(c.Native.Tools) != 2 {
		t.Fatalf("want 2 tool entries (functionDeclarations + googleSearch), got %d: %#v", len(c.Native.Tools), c.Native.Tools)
	}
	if _, ok := c.Native.Tools[0]["functionDeclarations"]; !ok {
		t.Fatalf("want functionDeclarations first, got %#v", c.Native.Tools[0])
	}
	if gs, ok := c.Native.Tools[1]["googleSearch"].(Object); !ok || len(gs) != 0 {
		t.Fatalf("want empty googleSearch object, got %#v", c.Native.Tools[1])
	}

	// Only unsupported hosted tools: tools and hosted/required tool_choice are omitted.
	r2 := jsonRequest(t, `{"model":"gemini-native","input":"hi","tools":[{"type":"image_generation"}],"tool_choice":{"type":"image_generation"}}`)
	c2, e := Convert(r2, ConvertOptions{Model: testModel()})
	if e != nil {
		t.Fatalf("unexpected error for dropped hosted tool: %v", e)
	}
	if len(c2.Native.Tools) != 0 {
		t.Fatalf("want no tools after dropping unsupported hosted tools, got %#v", c2.Native.Tools)
	}
	if c2.Native.ToolConfig != nil {
		t.Fatalf("want nil toolConfig when hosted tool_choice is dropped, got %#v", c2.Native.ToolConfig)
	}

	// web_search_preview with required tool_choice omits functionCallingConfig.
	r3 := jsonRequest(t, `{"model":"gemini-native","input":"hi","tools":[{"type":"web_search_preview"}],"tool_choice":"required"}`)
	c3, e := Convert(r3, ConvertOptions{Model: testModel()})
	if e != nil {
		t.Fatalf("unexpected error for web_search_preview: %v", e)
	}
	if len(c3.Native.Tools) != 1 || c3.Native.Tools[0]["googleSearch"] == nil {
		t.Fatalf("want single googleSearch tool, got %#v", c3.Native.Tools)
	}
	if c3.Native.ToolConfig != nil {
		t.Fatalf("want nil toolConfig without function declarations, got %#v", c3.Native.ToolConfig)
	}
}

func TestMediaMappingWithoutNetwork(t *testing.T) {
	r := jsonRequest(t, `{"model":"gemini-native","input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AQID","detail":"high"},{"type":"input_image","image_url":"https://example.invalid/photo.webp"},{"type":"input_file","filename":"document.pdf","file_data":"BAUG"}]}]}`)
	c, e := Convert(r, ConvertOptions{Model: testModel()})
	if e != nil {
		t.Fatal(e)
	}
	parts, _ := objects(c.Native.Contents[0]["parts"])
	inline, _ := asObject(parts[0]["inlineData"])
	if inline["mimeType"] != "image/png" || inline["data"] != "AQID" {
		t.Fatal(inline)
	}
	file, _ := asObject(parts[1]["fileData"])
	if file["fileUri"] != "https://example.invalid/photo.webp" {
		t.Fatal(file)
	}
	inline, _ = asObject(parts[2]["inlineData"])
	if inline["mimeType"] != "application/pdf" || inline["data"] != "BAUG" {
		t.Fatal(inline)
	}
	_, e = mediaPart("http://secret@example.invalid/a.png", "", true, "input")
	if e == nil {
		t.Fatal("credential URLs accepted")
	}
	_, e = mediaPart("data:image/png;base64,not base64!", "", true, "input")
	if e == nil {
		t.Fatal("invalid base64 accepted")
	}
}

func TestSignedCallRecoveryAndMutationRejection(t *testing.T) {
	part := Object{"functionCall": Object{"id": "call-signed", "name": "f", "args": Object{"x": 1}}, "thoughtSignature": "AQIDBA=="}
	opts := ConvertOptions{Model: testModel(), ResolveCall: func(id string) (Object, bool) { return part, id == "call-signed" }}
	r := jsonRequest(t, `{"model":"gemini-native","input":[{"role":"user","content":"x"},{"type":"function_call","call_id":"call-signed","name":"f","arguments":"{\"x\":1}"},{"type":"function_call_output","call_id":"call-signed","output":"ok"}]}`)
	c, e := Convert(r, opts)
	if e != nil {
		t.Fatal(e)
	}
	parts, _ := objects(c.Native.Contents[1]["parts"])
	if parts[0]["thoughtSignature"] != "AQIDBA==" {
		t.Fatal(parts)
	}
	items, _ := objects(r.Input)
	items[1]["arguments"] = `{"x":2}`
	r.Input = items
	_, e = Convert(r, opts)
	if e == nil || !strings.Contains(e.Error(), "modified") {
		t.Fatal(e)
	}
}

func TestItemReferenceUsesServerState(t *testing.T) {
	r := jsonRequest(t, `{"model":"gemini-native","input":[{"type":"item_reference","id":"msg_saved"}]}`)
	c, e := Convert(r, ConvertOptions{Model: testModel(), ResolveItem: func(id string) (Object, bool) {
		return Object{"type": "message", "role": "user", "content": "restored"}, id == "msg_saved"
	}})
	if e != nil {
		t.Fatal(e)
	}
	parts, _ := objects(c.Native.Contents[0]["parts"])
	if parts[0]["text"] != "restored" {
		t.Fatal(parts)
	}
}

func TestStructuredOutputAndExplicitSampling(t *testing.T) {
	r := jsonRequest(t, `{"model":"gemini-native","input":"x","temperature":0,"top_p":0.8,"text":{"format":{"type":"json_schema","name":"result","strict":true,"schema":{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}}}}`)
	c, e := Convert(r, ConvertOptions{Model: testModel()})
	if e != nil {
		t.Fatal(e)
	}
	g := c.Native.GenerationConfig
	if g["temperature"] != float64(0) || g["responseMimeType"] != "application/json" {
		t.Fatal(g)
	}
	if _, ok := g["responseSchema"]; !ok {
		t.Fatal(g)
	}
}

func TestPreviousHistoryIsNotMutated(t *testing.T) {
	history := []Object{{"role": "user", "parts": []Object{{"text": "old"}}}}
	before := protocol.Clone(history)
	_, e := Convert(testRequest(), ConvertOptions{Model: testModel(), History: history})
	if e != nil {
		t.Fatal(e)
	}
	if !schemasEqual(history, before) {
		t.Fatal("input history was mutated")
	}
}

func TestInputInstructionsPersistButTopLevelInstructionsDoNot(t *testing.T) {
	first := jsonRequest(t, `{"model":"gemini-native","instructions":"one turn only","input":[{"role":"developer","content":"persistent rule"},{"role":"user","content":"hello"}]}`)
	a, err := Convert(first, ConvertOptions{Model: testModel()})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Convert(testRequest(), ConvertOptions{Model: testModel(), History: a.Native.Contents, SystemParts: a.SystemParts})
	if err != nil {
		t.Fatal(err)
	}
	parts, _ := objects(b.Native.SystemInstruction["parts"])
	if len(parts) != 1 || str(parts[0]["text"]) != "persistent rule" {
		t.Fatal(parts)
	}
}

func TestSchemaReferencesAndNullRemainSemanticallyExact(t *testing.T) {
	schema := Object{"type": "object", "properties": Object{"child": Object{"$ref": "#/$defs/Node"}}, "$defs": Object{"Node": Object{"type": "null"}}}
	native, ok := nativeSchema(schema)
	if !ok {
		t.Fatal("root-local reference should be representable")
	}
	props, _ := asObject(native["properties"])
	child, _ := asObject(props["child"])
	if child["ref"] != "#/defs/Node" {
		t.Fatal(child)
	}
	defs, _ := asObject(native["defs"])
	node, _ := asObject(defs["Node"])
	if node["type"] != "NULL" {
		t.Fatal(node)
	}
	for _, unrepresentable := range []Object{
		{"$id": "https://example.invalid/schema", "type": "object"},
		{"$ref": "https://example.invalid/schema"},
		{"type": "object", "properties": Object{"nested": Object{"$defs": Object{"Node": Object{"type": "string"}}}}},
		{"type": []any{"string", "null"}, "enum": []any{"only-string"}},
	} {
		if _, ok := nativeSchema(unrepresentable); ok {
			t.Fatalf("schema semantics would change: %#v", unrepresentable)
		}
	}
}
