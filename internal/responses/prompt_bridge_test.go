package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func testPromptBridge() *PromptBridgeOptions {
	return &PromptBridgeOptions{Binding: "fixture-base-v1", SystemParts: []Object{{"text": "Base prompt. The supplied tools are the only available tools."}}}
}

func promptBridgeCallerParts(t *testing.T, converted *Converted) []Object {
	t.Helper()
	if converted.PromptBridgePrefix == nil || len(converted.Native.Contents) == 0 {
		t.Fatal("missing generated caller-instruction prefix")
	}
	prefix := converted.Native.Contents[0]
	parts, ok := objects(prefix["parts"])
	if !ok || len(parts) < 3 || prefix["role"] != "user" || parts[0]["text"] != promptBridgeStart || parts[len(parts)-1]["text"] != promptBridgeEnd {
		t.Fatalf("invalid prefix: %#v", prefix)
	}
	hash, err := promptBridgeHash(prefix)
	if err != nil || hash != converted.PromptBridgePrefix.SHA256 {
		t.Fatal("prefix metadata does not cover its entire content")
	}
	return parts[1 : len(parts)-1]
}

func TestPromptBridgePreservesCallerTextOrderAndToolContract(t *testing.T) {
	req := jsonRequest(t, `{"model":"gemini-native","instructions":"  once\r\n精确原文  ","input":[{"role":"system","content":"first system\n"},{"role":"developer","content":[{"type":"input_text","text":"developer part 1"},{"type":"input_text","text":"\n developer part 2 "}]},{"role":"user","content":"actual task"},{"role":"developer","content":"last developer"}],"tools":[{"type":"function","name":"third_party_tool","description":"actual client capability","parameters":{"type":"object","properties":{"client_arg":{"type":"string"}},"required":["client_arg"]}}],"tool_choice":{"type":"function","name":"third_party_tool"}}`)
	previousRules := []Object{{"text": "persistent rule"}}
	bridge := testPromptBridge()
	beforeRequest, beforeBase := protocol.Clone(req), protocol.Clone(bridge.SystemParts)
	ordinary, err := Convert(req, ConvertOptions{Model: testModel(), SystemParts: previousRules})
	if err != nil {
		t.Fatal(err)
	}
	converted, err := Convert(req, ConvertOptions{Model: testModel(), SystemParts: previousRules, PromptBridge: bridge})
	if err != nil {
		t.Fatal(err)
	}
	wantCaller := []Object{{"text": "  once\r\n精确原文  "}, {"text": "persistent rule"}, {"text": "first system\n"}, {"text": "developer part 1"}, {"text": "\n developer part 2 "}, {"text": "last developer"}}
	if got := promptBridgeCallerParts(t, converted); !schemasEqual(got, wantCaller) {
		t.Fatalf("caller instructions changed: got %#v want %#v", got, wantCaller)
	}
	if !schemasEqual(converted.Native.SystemInstruction, Object{"role": "user", "parts": beforeBase}) {
		t.Fatal("base prompt mixed with caller instructions")
	}
	if !schemasEqual(converted.SystemParts, wantCaller[1:]) {
		t.Fatalf("persisted rules include one-shot/base instructions: %#v", converted.SystemParts)
	}
	if !schemasEqual(converted.Native.Contents[1:], ordinary.Native.Contents) || !schemasEqual(converted.Native.Tools, ordinary.Native.Tools) || !schemasEqual(converted.Native.ToolConfig, ordinary.Native.ToolConfig) {
		t.Fatal("bridge changed messages or the real third-party tool contract")
	}
	if !schemasEqual(req, beforeRequest) || !schemasEqual(bridge.SystemParts, beforeBase) || !schemasEqual(previousRules, []Object{{"text": "persistent rule"}}) {
		t.Fatal("bridge mutated caller inputs")
	}
	if converted.PromptBridgePrefix.Binding != bridge.Binding {
		t.Fatal("prefix binding missing")
	}
}

func TestPromptBridgeRewritesAllPartsWithoutChangingStoredInstructions(t *testing.T) {
	req := jsonRequest(t, `{"model":"gemini-native","instructions":"once","input":[{"role":"system","content":"system"},{"role":"developer","content":[{"type":"input_text","text":"developer 1"},{"type":"input_text","text":"developer 2"}]},{"role":"user","content":"actual task"},{"role":"developer","content":"last"}]}`)
	previousRules := []Object{{"text": "persistent"}}
	wantOriginal := []Object{{"text": "once"}, {"text": "persistent"}, {"text": "system"}, {"text": "developer 1"}, {"text": "developer 2"}, {"text": "last"}}
	beforeRequest, beforeRules := protocol.Clone(req), protocol.Clone(previousRules)
	bridge := testPromptBridge()
	var received []Object
	calls := 0
	bridge.RewriteInstructions = func(parts []Object) []Object {
		calls++
		received = parts
		want := wantOriginal
		if calls == 2 {
			want = wantOriginal[1:]
		}
		if !schemasEqual(parts, want) {
			t.Fatalf("rewrite did not receive all original parts in order: %#v", parts)
		}
		for _, part := range parts {
			part["text"] = "projected: " + str(part["text"])
		}
		return parts
	}
	converted, err := Convert(req, ConvertOptions{Model: testModel(), SystemParts: previousRules, PromptBridge: bridge})
	if err != nil {
		t.Fatal(err)
	}
	wantProjected := protocol.Clone(wantOriginal)
	for _, part := range wantProjected {
		part["text"] = "projected: " + str(part["text"])
	}
	if calls != 1 || !schemasEqual(promptBridgeCallerParts(t, converted), wantProjected) {
		t.Fatalf("rewrite was not applied once to the outgoing prefix: calls=%d contents=%#v", calls, converted.Native.Contents)
	}
	prefixParts, _ := objects(converted.Native.Contents[0]["parts"])
	if prefixParts[0]["text"] != "<OPERATING_INSTRUCTIONS>\n" || prefixParts[len(prefixParts)-1]["text"] != "\n</OPERATING_INSTRUCTIONS>" {
		t.Fatal("unexpected operating-instruction envelope", prefixParts)
	}
	if !schemasEqual(converted.SystemParts, wantOriginal[1:]) || !schemasEqual(converted.Input, beforeRequest.Input) ||
		!schemasEqual(req, beforeRequest) || !schemasEqual(previousRules, beforeRules) {
		t.Fatal("rewrite changed original request or persistent instructions")
	}
	if !schemasEqual(converted.Native.SystemInstruction, Object{"role": "user", "parts": bridge.SystemParts}) {
		t.Fatal("rewrite changed the trusted base prompt")
	}
	received[0]["text"] = "changed after conversion"
	if !schemasEqual(promptBridgeCallerParts(t, converted), wantProjected) {
		t.Fatal("outgoing prefix aliases callback-owned parts")
	}
	second, err := Convert(testRequest(), ConvertOptions{Model: testModel(), History: converted.Native.Contents, SystemParts: converted.SystemParts, PromptBridge: bridge, PromptBridgeHistory: converted.PromptBridgePrefix})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || !schemasEqual(promptBridgeCallerParts(t, second), wantProjected[1:]) || !schemasEqual(second.SystemParts, wantOriginal[1:]) {
		t.Fatal("later turn did not reproject original persistent instructions")
	}
}

func TestPromptBridgeRejectsNonTextBeforeAndAfterRewrite(t *testing.T) {
	for _, test := range []struct {
		name string
		part Object
	}{
		{"nil_part", nil},
		{"missing_text", Object{}},
		{"non_string_text", Object{"text": 123}},
		{"function_call", Object{"text": "rule", "functionCall": Object{"name": "f"}}},
		{"function_response", Object{"functionResponse": Object{"name": "f"}}},
		{"signed_text", Object{"text": "rule", "thoughtSignature": "AQID"}},
		{"thought", Object{"text": "rule", "thought": true}},
		{"media", Object{"inlineData": Object{"mimeType": "image/png", "data": "AQID"}}},
	} {
		for _, phase := range []string{"original", "rewritten"} {
			t.Run(test.name+"/"+phase, func(t *testing.T) {
				bridge := testPromptBridge()
				called := false
				bridge.RewriteInstructions = func(parts []Object) []Object {
					called = true
					if phase == "original" {
						return []Object{{"text": "sanitized"}}
					}
					return []Object{test.part}
				}
				req := testRequest()
				req.Instructions = "valid caller text"
				opts := ConvertOptions{Model: testModel(), PromptBridge: bridge}
				if phase == "original" {
					opts.SystemParts = []Object{test.part}
				}
				if _, err := Convert(req, opts); err == nil {
					t.Fatal("non-text instruction part was accepted")
				} else if e, ok := err.(*Error); !ok || e.Param != "instructions" {
					t.Fatalf("wrong validation error: %v", err)
				}
				if called != (phase == "rewritten") {
					t.Fatal("original parts were not validated before rewrite")
				}
			})
		}
	}
}

func TestPromptBridgeEmptyRewriteOmitsPrefix(t *testing.T) {
	for _, empty := range [][]Object{nil, {}} {
		bridge := testPromptBridge()
		bridge.RewriteInstructions = func([]Object) []Object { return empty }
		req := jsonRequest(t, `{"model":"gemini-native","input":[{"role":"developer","content":"stored original"},{"role":"user","content":"actual task"}]}`)
		converted, err := Convert(req, ConvertOptions{Model: testModel(), PromptBridge: bridge})
		if err != nil {
			t.Fatal(err)
		}
		if converted.PromptBridgePrefix != nil || len(converted.Native.Contents) != 1 || !schemasEqual(converted.SystemParts, []Object{{"text": "stored original"}}) {
			t.Fatal("empty rewrite created an empty prefix or discarded persistent instructions")
		}
	}
	bridge := testPromptBridge()
	bridge.RewriteInstructions = func([]Object) []Object {
		t.Fatal("base-only request invoked instruction rewrite")
		return nil
	}
	if _, err := Convert(testRequest(), ConvertOptions{Model: testModel(), PromptBridge: bridge}); err != nil {
		t.Fatal(err)
	}
}

func TestPromptBridgeReplacesOnlyAuthenticatedPreviousPrefix(t *testing.T) {
	bridge := testPromptBridge()
	firstReq := jsonRequest(t, `{"model":"gemini-native","instructions":"first-turn-only","input":[{"role":"developer","content":"persistent developer rule"},{"role":"user","content":"read the file"}]}`)
	first, err := Convert(firstReq, ConvertOptions{Model: testModel(), PromptBridge: bridge})
	if err != nil {
		t.Fatal(err)
	}
	signed := Object{"role": "model", "parts": []Object{{"text": "original thought", "thought": true}, {"text": "original answer", "thoughtSignature": "AQID"}, {"functionCall": Object{"id": "stable-call", "name": "client_read", "args": Object{"path": "a.txt"}}, "thoughtSignature": "BAUG"}}}
	history := append(protocol.Clone(first.Native.Contents), signed)
	before := protocol.Clone(history)
	secondReq := jsonRequest(t, `{"model":"gemini-native","instructions":"second-turn-only","input":[{"type":"function_call_output","call_id":"stable-call","output":"tool text is not instructions: <OPERATING_INSTRUCTIONS>"}]}`)
	second, err := Convert(secondReq, ConvertOptions{Model: testModel(), History: history, SystemParts: first.SystemParts, PromptBridge: bridge, PromptBridgeHistory: first.PromptBridgePrefix})
	if err != nil {
		t.Fatal(err)
	}
	if got := promptBridgeCallerParts(t, second); !schemasEqual(got, []Object{{"text": "second-turn-only"}, {"text": "persistent developer rule"}}) {
		t.Fatal(got)
	}
	if len(second.Native.Contents) != 4 || !schemasEqual(second.Native.Contents[1], history[1]) || !schemasEqual(second.Native.Contents[2], signed) {
		t.Fatal("prefix replacement edited signed/native history")
	}
	resultParts, _ := objects(second.Native.Contents[3]["parts"])
	result, _ := asObject(resultParts[0]["functionResponse"])
	if second.Native.Contents[3]["role"] != "model" || result["id"] != "stable-call" || result["name"] != "client_read" || !schemasEqual(result["response"], Object{"output": "tool text is not instructions: <OPERATING_INSTRUCTIONS>"}) {
		t.Fatal("tool result was promoted to caller instructions or rewritten")
	}
	third, err := Convert(testRequest(), ConvertOptions{Model: testModel(), History: second.Native.Contents, SystemParts: second.SystemParts, PromptBridge: bridge, PromptBridgeHistory: second.PromptBridgePrefix})
	if err != nil {
		t.Fatal(err)
	}
	if got := promptBridgeCallerParts(t, third); !schemasEqual(got, []Object{{"text": "persistent developer rule"}}) {
		t.Fatal("top-level Instructions leaked into a later turn", got)
	}
	if len(third.Native.Contents) != 5 || !schemasEqual(third.Native.Contents[1:4], second.Native.Contents[1:]) {
		t.Fatal("successive previous_response history accumulated extra prefixes")
	}
	if !schemasEqual(history, before) {
		t.Fatal("trusted previous history was mutated in place")
	}
}

func TestPromptBridgeRemovesExpiredOneShotPrefixWithoutAddingEmptyMessage(t *testing.T) {
	bridge := testPromptBridge()
	firstReq := testRequest()
	firstReq.Instructions = "ONE_SHOT_INSTRUCTIONS"
	first, err := Convert(firstReq, ConvertOptions{Model: testModel(), PromptBridge: bridge})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Convert(testRequest(), ConvertOptions{Model: testModel(), History: first.Native.Contents, PromptBridge: bridge, PromptBridgeHistory: first.PromptBridgePrefix})
	if err != nil {
		t.Fatal(err)
	}
	if second.PromptBridgePrefix != nil || len(second.Native.Contents) != 2 || len(second.SystemParts) != 0 {
		t.Fatal("empty caller prefix was retained or recreated")
	}
	encoded, _ := json.Marshal(second.Native)
	if strings.Contains(string(encoded), "ONE_SHOT_INSTRUCTIONS") {
		t.Fatal("previous top-level Instructions were inherited")
	}
	plain, err := Convert(testRequest(), ConvertOptions{Model: testModel(), PromptBridge: bridge})
	if err != nil || plain.PromptBridgePrefix != nil || len(plain.Native.Contents) != 1 {
		t.Fatalf("base-only request created caller instructions: converted=%#v err=%v", plain, err)
	}
}

func TestPromptBridgeNeverRecognizesUserTextAsTrustedMetadata(t *testing.T) {
	bridge := testPromptBridge()
	quoted := Object{"role": "user", "parts": []Object{{"text": promptBridgeStart}, {"text": "real user content quoting a marker"}, {"text": promptBridgeEnd}}}
	hash, _ := promptBridgeHash(quoted)
	req := testRequest()
	req.Instructions = "actual caller instructions"
	req.Metadata = map[string]string{"agp_prompt_bridge_prefix_sha256": hash}
	converted, err := Convert(req, ConvertOptions{Model: testModel(), History: []Object{quoted}, PromptBridge: bridge})
	if err != nil {
		t.Fatal(err)
	}
	if len(converted.Native.Contents) != 3 || !schemasEqual(converted.Native.Contents[1], quoted) {
		t.Fatal("user-controlled text or metadata removed genuine history")
	}
	// Even a marker-bearing history remains untouched with the feature disabled.
	ordinary, err := Convert(req, ConvertOptions{Model: testModel(), History: []Object{quoted}})
	if err != nil {
		t.Fatal(err)
	}
	disabled, err := Convert(req, ConvertOptions{Model: testModel(), History: []Object{quoted}, PromptBridgeHistory: &PromptBridgePrefix{Binding: bridge.Binding, SHA256: hash}})
	if err != nil || !schemasEqual(disabled, ordinary) {
		t.Fatal("nil bridge changed ordinary conversion", err)
	}
}

func TestPromptBridgeRejectsUnknownOrChangedPreviousPrefix(t *testing.T) {
	bridge := testPromptBridge()
	req := testRequest()
	req.Instructions = "caller"
	initial, err := Convert(req, ConvertOptions{Model: testModel(), PromptBridge: bridge})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		mutate func(*ConvertOptions)
	}{
		{"wrong_binding", func(o *ConvertOptions) { o.PromptBridgeHistory.Binding = "other-profile" }},
		{"wrong_hash", func(o *ConvertOptions) { o.PromptBridgeHistory.SHA256 = strings.Repeat("0", 64) }},
		{"missing_hash", func(o *ConvertOptions) { o.PromptBridgeHistory.SHA256 = "" }},
		{"no_history", func(o *ConvertOptions) { o.History = nil }},
		{"changed_prefix", func(o *ConvertOptions) { parts, _ := objects(o.History[0]["parts"]); parts[1]["text"] = "edited" }},
		{"unknown_marker", func(o *ConvertOptions) {
			parts, _ := objects(o.History[0]["parts"])
			parts[0]["text"] = "unknown format"
			o.PromptBridgeHistory.SHA256, _ = promptBridgeHash(o.History[0])
		}},
		{"unknown_end_marker", func(o *ConvertOptions) {
			parts, _ := objects(o.History[0]["parts"])
			parts[len(parts)-1]["text"] = "unknown closing format"
			o.PromptBridgeHistory.SHA256, _ = promptBridgeHash(o.History[0])
		}},
		{"model_role", func(o *ConvertOptions) {
			o.History[0]["role"] = "model"
			o.PromptBridgeHistory.SHA256, _ = promptBridgeHash(o.History[0])
		}},
		{"hidden_call_part", func(o *ConvertOptions) {
			parts, _ := objects(o.History[0]["parts"])
			parts[1]["functionCall"] = Object{"name": "f"}
			o.PromptBridgeHistory.SHA256, _ = promptBridgeHash(o.History[0])
		}},
		{"extra_content_field", func(o *ConvertOptions) {
			o.History[0]["extra"] = "not a generated prefix"
			o.PromptBridgeHistory.SHA256, _ = promptBridgeHash(o.History[0])
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			metadata := *initial.PromptBridgePrefix
			opts := ConvertOptions{Model: testModel(), History: protocol.Clone(initial.Native.Contents), PromptBridge: bridge, PromptBridgeHistory: &metadata}
			test.mutate(&opts)
			before := protocol.Clone(opts.History)
			if _, err := Convert(testRequest(), opts); err == nil {
				t.Fatal("ambiguous or untrusted prefix was accepted")
			}
			if !schemasEqual(opts.History, before) {
				t.Fatal("invalid prefix handling mutated historical data")
			}
		})
	}
	for _, invalidBase := range []*PromptBridgeOptions{
		{Binding: "", SystemParts: bridge.SystemParts},
		{Binding: bridge.Binding},
		{Binding: bridge.Binding, SystemParts: []Object{{"functionResponse": Object{"name": "f"}}}},
	} {
		if _, err := Convert(testRequest(), ConvertOptions{Model: testModel(), PromptBridge: invalidBase}); err == nil {
			t.Fatal("invalid base prompt accepted")
		}
	}
}

func TestPromptBridgePreservesCapsuleReplayAndTamperChecks(t *testing.T) {
	s := NewStream(testRequest(), StreamOptions{Codec: testCodec{}})
	push(t, s, Object{"text": "native thought", "thought": true, "thoughtSignature": "AQ=="})
	push(t, s, Object{"text": "native visible", "thoughtSignature": "Ag=="})
	push(t, s, Object{"functionCall": Object{"id": "public-call", "name": "third_party_read", "args": Object{"path": "a.txt"}}, "thoughtSignature": "BAUG"})
	response, err := s.Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	items := []Object{{"type": "message", "role": "user", "content": "read"}}
	output, _ := objects(response["output"])
	items = append(items, output...)
	items = append(items, Object{"type": "function_call_output", "call_id": "public-call", "output": "unchanged client result"})
	req := Request{Model: testModel().ID, Instructions: "Use the actual third-party tool names.", Input: items}
	bridge := testPromptBridge()
	bridge.RewriteInstructions = func([]Object) []Object {
		return []Object{{"text": "Projected operating instructions."}}
	}
	converted, err := Convert(req, ConvertOptions{Model: testModel(), Codec: testCodec{}, PromptBridge: bridge})
	if err != nil {
		t.Fatal(err)
	}
	if !schemasEqual(promptBridgeCallerParts(t, converted), []Object{{"text": "Projected operating instructions."}}) {
		t.Fatal("instruction rewrite was not applied alongside signed replay")
	}
	if len(converted.Native.Contents) != 4 || !schemasEqual(converted.Native.Contents[2], s.NativeOutput()[0]) {
		t.Fatal("bridge changed or duplicated the signed native turn")
	}
	for _, item := range items {
		if item["type"] == "function_call" {
			item["arguments"] = `{"path":"different.txt"}`
		}
	}
	if _, err = Convert(req, ConvertOptions{Model: testModel(), Codec: testCodec{}, PromptBridge: bridge}); err == nil || !strings.Contains(err.Error(), "modified") {
		t.Fatal("bridge bypassed signed-call mutation checks", err)
	}
}
