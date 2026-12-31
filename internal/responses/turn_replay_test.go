package responses

import (
	"fmt"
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
		ResolveTurn: func(id string) (NativeTurn, bool) {
			switch id {
			case "msg_turn_1", "fc_turn_1":
				return NativeTurn{ID: "resp_turn_1", Contents: turn, Items: []Object{message, call}}, true
			default:
				return NativeTurn{}, false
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
		ResolveTurn: func(id string) (NativeTurn, bool) {
			return NativeTurn{ID: "resp_turn_2", Contents: []Object{{"role": "model", "parts": []Object{{"text": "original", "thoughtSignature": "AQID"}}}}, Items: []Object{original}}, id == "msg_turn_2"
		},
	})
	if err == nil {
		t.Fatal("modified assistant output was accepted as a signed native turn")
	}
}

func replayFixture(t *testing.T, signed bool) (*Stream, []Object) {
	t.Helper()
	s := NewStream(testRequest(), StreamOptions{ID: "resp_replay_fixture", Codec: testCodec{}})
	text := Object{"text": "A"}
	call := Object{"functionCall": Object{"id": "call_replay", "name": "f", "args": Object{"x": 1}}}
	if signed {
		text["thoughtSignature"] = "AQID"
		call["thoughtSignature"] = "BAUG"
	}
	push(t, s, text, call, Object{"text": "B"})
	out, err := s.Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := objects(out["output"])
	return s, items
}

func visibleReplay(items []Object) []Object {
	out := []Object{}
	for _, item := range items {
		if visibleAssistantItem(item) {
			out = append(out, protocol.Clone(item))
		}
	}
	return out
}

func turnResolver(s *Stream, items []Object) func(string) (NativeTurn, bool) {
	return func(id string) (NativeTurn, bool) {
		for _, item := range items {
			if str(item["id"]) == id {
				return NativeTurn{ID: s.opts.ID, Contents: s.NativeOutput(), Items: items}, true
			}
		}
		return NativeTurn{}, false
	}
}

func TestCompletedCallProjectionReplay(t *testing.T) {
	for _, tc := range []struct {
		name      string
		original  Object
		projected string
	}{
		{"inline", Object{"mode": "inline", "inline_plan": "Example"}, `{"mode":"inline","plan":"Example"}`},
		{"file", Object{"mode": "file"}, `{"plan":"Reference to approved plan","_planFile":"plan.md"}`},
		{"defaults", Object{"query": "abc"}, `{"query":"abc","options":{"limit":3}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewStream(testRequest(), StreamOptions{ID: "resp_demo", Codec: testCodec{}})
			push(t, s, Object{"functionCall": Object{"id": "call_demo", "name": "arbitrary_tool", "args": tc.original}, "thoughtSignature": "AQID"})
			out, err := s.Finish(nil)
			if err != nil {
				t.Fatal(err)
			}
			items, _ := objects(out["output"])
			for _, route := range []string{"call", "capsule"} {
				t.Run(route, func(t *testing.T) {
					call := visibleReplay(items)[0]
					delete(call, "id")
					call["arguments"] = tc.projected
					input := []Object{call}
					opts := ConvertOptions{Model: testModel()}
					if route == "call" {
						opts.ResolveCall = func(id string) (Object, bool) { part, ok := s.Calls()[id]; return part, ok }
					} else {
						opts.Codec = testCodec{}
						input = append(input, items[0])
					}
					input = append(input, Object{"type": "function_call_output", "call_id": "call_demo", "output": "done"})
					got, err := Convert(Request{Model: testModel().ID, Input: input}, opts)
					if err != nil {
						t.Fatal(err)
					}
					if len(got.Native.Contents) != 2 || !schemasEqual(got.Native.Contents[0], s.NativeOutput()[0]) || !schemasEqual(got.Input, input) {
						t.Fatalf("native signature, arguments or visible history changed: %#v", got)
					}
					parts, _ := objects(got.Native.Contents[1]["parts"])
					args, _ := arguments(tc.projected, "arguments")
					want := Object{"id": "call_demo", "name": "arbitrary_tool", "response": Object{"output": "done", "client_arguments": args}}
					if !schemasEqual(parts[0]["functionResponse"], want) {
						t.Fatalf("wrong result: %#v", parts)
					}
				})
			}
		})
	}
}

func TestProjectedParallelCallWithStoredSibling(t *testing.T) {
	s, items := replayFixture(t, true)
	input := visibleReplay(items)
	delete(input[1], "id")
	input[1]["arguments"] = `{"resolved":1}`
	input = append(input, Object{"type": "function_call", "call_id": "other", "name": "f", "arguments": "{}"},
		Object{"type": "function_call_output", "call_id": "other", "output": "first"},
		Object{"type": "function_call_output", "call_id": "call_replay", "output": "second"})
	got, err := Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), ResolveTurn: turnResolver(s, items)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Native.Contents) != 4 || !schemasEqual(got.Native.Contents[0], s.NativeOutput()[0]) {
		t.Fatalf("lost native turn: %#v", got.Native.Contents)
	}
	for i, want := range []Object{{"output": "first"}, {"output": "second", "client_arguments": Object{"resolved": 1}}} {
		parts, _ := objects(got.Native.Contents[i+2]["parts"])
		result, _ := asObject(parts[0]["functionResponse"])
		if !schemasEqual(result["response"], want) {
			t.Fatalf("wrong result: %#v", result)
		}
	}
}

func TestCompletedCallProjectionRequiresUnambiguousPair(t *testing.T) {
	part := Object{"functionCall": Object{"id": "a", "name": "lookup", "args": Object{"key": "old"}}, "thoughtSignature": "AQID"}
	opts := ConvertOptions{Model: testModel(), ResolveCall: func(id string) (Object, bool) { return part, id == "a" }}
	call := Object{"type": "function_call", "call_id": "a", "name": "lookup", "arguments": `{"resolved":"value"}`}
	result := Object{"type": "function_call_output", "call_id": "a", "output": "ok"}
	for name, input := range map[string][]Object{
		"no result":          {call},
		"duplicate call":     {call, call, result},
		"duplicate result":   {call, result, result},
		"cross user":         {call, {"role": "user", "content": "other"}, result},
		"wrong name":         {{"type": "function_call", "call_id": "a", "name": "other", "arguments": call["arguments"]}, result},
		"changed shared key": {{"type": "function_call", "call_id": "a", "name": "lookup", "arguments": `{"key":"new","extra":1}`}, result},
		"item identity":      {{"type": "function_call", "id": "fc_1", "call_id": "a", "name": "lookup", "arguments": call["arguments"]}, result},
		"dropped key":        {{"type": "function_call", "call_id": "a", "name": "lookup", "arguments": "{}"}, result},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Convert(Request{Model: testModel().ID, Input: input}, opts); err == nil {
				t.Fatal("accepted conflicting replay")
			}
		})
	}
}

func TestStoredReplayValidatesCompleteTurnBeforeRestoring(t *testing.T) {
	for _, signed := range []bool{false, true} {
		s, items := replayFixture(t, signed)
		original := visibleReplay(items)
		if len(original) != 3 {
			t.Fatal("fixture must have text/call/text")
		}
		tests := []struct {
			name   string
			change func([]Object) []Object
		}{
			{"omit_text", func(v []Object) []Object { return v[1:] }},
			{"omit_call", func(v []Object) []Object { return []Object{v[0], v[2]} }},
			{"omit_trailing_text", func(v []Object) []Object { return v[:2] }},
			{"changed_text", func(v []Object) []Object { v[0]["content"] = "edited"; return v }},
			{"changed_role", func(v []Object) []Object { v[0]["role"] = "user"; return v }},
			{"changed_type", func(v []Object) []Object { v[0]["type"] = "reasoning"; return v }},
			{"changed_arguments", func(v []Object) []Object { v[1]["arguments"] = `{"x":2}`; return v }},
			{"changed_name", func(v []Object) []Object { v[1]["name"] = "other"; return v }},
			{"changed_call_id", func(v []Object) []Object { v[1]["call_id"] = "other"; return v }},
			{"duplicate", func(v []Object) []Object { return []Object{v[0], v[0], v[1], v[2]} }},
			{"reordered_text", func(v []Object) []Object { return []Object{v[2], v[1], v[0]} }},
			{"cross_user", func(v []Object) []Object { return []Object{v[0], {"role": "user", "content": "new task"}, v[1], v[2]} }},
			{"cross_tool_result", func(v []Object) []Object {
				return []Object{v[0], v[1], {"type": "function_call_output", "call_id": "call_replay", "output": "done"}, v[2]}
			}},
		}
		for _, tc := range tests {
			t.Run(fmt.Sprintf("signed=%t/%s", signed, tc.name), func(t *testing.T) {
				input := tc.change(protocol.Clone(original))
				_, err := Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), ResolveTurn: turnResolver(s, items)})
				if err == nil {
					t.Fatal("changed or incomplete native turn was restored")
				}
			})
		}
		converted, err := Convert(Request{Model: testModel().ID, Input: original}, ConvertOptions{Model: testModel(), ResolveTurn: turnResolver(s, items)})
		if err != nil || !schemasEqual(converted.Native.Contents, s.NativeOutput()) {
			t.Fatalf("complete interleaved output did not restore one native turn: %v %#v", err, converted)
		}
		// OpenCode's real SDK moves all message items before the function_call.
		// The native agent also canonicalizes text before calls, so preserve the
		// recorded native turn while retaining the order of text fragments.
		regrouped := []Object{original[0], original[2], original[1]}
		converted, err = Convert(Request{Model: testModel().ID, Input: regrouped}, ConvertOptions{Model: testModel(), ResolveTurn: turnResolver(s, items)})
		if err != nil || !schemasEqual(converted.Native.Contents, s.NativeOutput()) {
			t.Fatalf("OpenCode text/call grouping changed a complete native turn: %v %#v", err, converted)
		}
	}
}

func TestStoredReplayRejectsReorderedParallelCalls(t *testing.T) {
	s := NewStream(testRequest(), StreamOptions{ID: "resp_parallel", Codec: testCodec{}})
	push(t, s,
		Object{"functionCall": Object{"id": "first", "name": "f", "args": Object{"x": 1}}},
		Object{"functionCall": Object{"id": "second", "name": "f", "args": Object{"x": 2}}},
	)
	out, err := s.Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := objects(out["output"])
	visible := visibleReplay(items)
	_, err = Convert(Request{Model: testModel().ID, Input: []Object{visible[1], visible[0]}}, ConvertOptions{Model: testModel(), ResolveTurn: turnResolver(s, items)})
	if err == nil {
		t.Fatal("parallel call order was silently changed by stored turn restoration")
	}
}

func TestUnsignedTurnHasOpaqueStateWithoutInventedThoughts(t *testing.T) {
	s, items := replayFixture(t, false)
	var capsuleItem Object
	for _, item := range items {
		if itemKind(item) == "reasoning" {
			capsuleItem = item
		}
	}
	if capsuleItem == nil || str(capsuleItem["encrypted_content"]) == "" {
		t.Fatal("unsigned native turn has no opaque replay state")
	}
	summary, _ := objects(capsuleItem["summary"])
	if len(summary) != 0 {
		t.Fatal("unsigned replay state invented visible reasoning")
	}
	for _, part := range s.nativeParts {
		if truth(part["thought"]) || str(part["thoughtSignature"]) != "" {
			t.Fatal("unsigned native turn was modified")
		}
	}
	converted, err := Convert(Request{Model: testModel().ID, Input: items}, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if err != nil || !schemasEqual(converted.Native.Contents, s.NativeOutput()) {
		t.Fatalf("stateless unsigned replay changed native turn: %v %#v", err, converted)
	}
}

func TestDistinctIdenticalNativeTurnsAreNotCollapsed(t *testing.T) {
	var items []Object
	for _, id := range []string{"resp_identical_1", "resp_identical_2"} {
		s := NewStream(testRequest(), StreamOptions{ID: id, Codec: testCodec{}})
		push(t, s, Object{"text": "same"})
		out, err := s.Finish(nil)
		if err != nil {
			t.Fatal(err)
		}
		output, _ := objects(out["output"])
		items = append(items, output...)
	}
	converted, err := Convert(Request{Model: testModel().ID, Input: items}, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if err != nil || len(converted.Native.Contents) != 2 {
		t.Fatalf("distinct identical native turns collapsed: %v %#v", err, converted)
	}
}

func TestCapsuleReplayKeepsTurnBoundariesAndDeduplicatesIdentity(t *testing.T) {
	s, items := replayFixture(t, true)
	var reasoning Object
	for _, item := range items {
		if itemKind(item) == "reasoning" {
			reasoning = item
		}
	}
	visible := visibleReplay(items)
	for _, input := range [][]Object{
		append(append([]Object{}, visible...), reasoning),
		append([]Object{reasoning, reasoning}, visible...),
		{reasoning, visible[0], visible[2], visible[1]}, // OpenCode groups text before calls.
	} {
		converted, err := Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), Codec: testCodec{}})
		if err != nil || !schemasEqual(converted.Native.Contents, s.NativeOutput()) {
			t.Fatalf("within-turn capsule reorder/duplication changed native output: %v %#v", err, converted)
		}
	}
	input := append(append([]Object{}, visible...), Object{"role": "user", "content": "next turn"}, reasoning)
	if _, err := Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), Codec: testCodec{}}); err == nil {
		t.Fatal("capsule crossed a user message")
	}
}

func TestCapsuleVisibleProjectionCannotBeSilentlyEdited(t *testing.T) {
	_, items := replayFixture(t, true)
	tests := []struct {
		name   string
		change func([]Object) []Object
	}{
		{"text", func(v []Object) []Object { v[1]["content"] = "edited"; return v }},
		{"role", func(v []Object) []Object { v[1]["role"] = "user"; return v }},
		{"type", func(v []Object) []Object { v[1]["type"] = "reasoning"; return v }},
		{"arguments", func(v []Object) []Object { v[2]["arguments"] = `{"x":2}`; return v }},
		{"call_id", func(v []Object) []Object { v[2]["call_id"] = "changed"; return v }},
		{"reasoning_type", func(v []Object) []Object {
			v[0]["type"] = "message"
			v[0]["role"] = "user"
			v[0]["content"] = "injected"
			return v
		}},
		{"duplicate", func(v []Object) []Object { return []Object{v[0], v[1], v[1], v[2], v[3]} }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			input := tc.change(protocol.Clone(items))
			if _, err := Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), Codec: testCodec{}}); err == nil {
				t.Fatal("changed capsule projection was accepted")
			}
		})
	}
}

func TestExplicitCapsuleStillRepresentsWholeTurn(t *testing.T) {
	s, items := replayFixture(t, true)
	var capsule Object
	for _, item := range items {
		if itemKind(item) == "reasoning" {
			capsule = item
		}
	}
	// A capsule is itself an explicit complete-turn replay. The SDK may omit
	// its redundant visible projection; available visible items remain checked.
	for _, input := range [][]Object{{capsule}, {capsule, visibleReplay(items)[1]}} {
		converted, err := Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), Codec: testCodec{}})
		if err != nil || !schemasEqual(converted.Native.Contents, s.NativeOutput()) {
			t.Fatalf("explicit whole-turn capsule contract changed: %v %#v", err, converted)
		}
	}
}

func TestToolResultCannotUseAFunctionCallFromAFutureCapsule(t *testing.T) {
	_, items := replayFixture(t, false)
	var capsule Object
	for _, item := range items {
		if itemKind(item) == "reasoning" {
			capsule = item
		}
	}
	result := Object{"type": "function_call_output", "call_id": "call_replay", "output": "done"}
	opts := ConvertOptions{Model: testModel(), Codec: testCodec{}}
	if _, err := Convert(Request{Model: testModel().ID, Input: []Object{result, capsule}}, opts); err == nil {
		t.Fatal("tool result was paired with a call that appears later in native history")
	}
	converted, err := Convert(Request{Model: testModel().ID, Input: []Object{capsule, result}}, opts)
	if err != nil || len(converted.Native.Contents) != 2 {
		t.Fatalf("correctly ordered capsule/tool result failed: %v %#v", err, converted)
	}
}

func TestLegacyCapsulesKeepDistinctTurnIdentities(t *testing.T) {
	var input []Object
	for _, id := range []string{"resp_legacy_1", "resp_legacy_2"} {
		s := NewStream(testRequest(), StreamOptions{ID: id, Codec: testCodec{}})
		push(t, s, Object{"text": "same"})
		out, err := s.Finish(nil)
		if err != nil {
			t.Fatal(err)
		}
		items, _ := objects(out["output"])
		for _, item := range items {
			if itemKind(item) == "reasoning" {
				capsule, err := (testCodec{}).Decode(str(item["encrypted_content"]))
				if err != nil {
					t.Fatal(err)
				}
				capsule.TurnID = "" // Version 1 before the optional turn_id field.
				item["encrypted_content"], err = (testCodec{}).Encode(capsule)
				if err != nil {
					t.Fatal(err)
				}
			}
		}
		input = append(input, items...)
	}
	converted, err := Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if err != nil || len(converted.Native.Contents) != 2 {
		t.Fatalf("legacy distinct turns were collapsed: %v %#v", err, converted)
	}
}

func TestMultipleUnsignedToolRoundsReplayExactly(t *testing.T) {
	turns := map[string]NativeTurn{}
	full := []Object{{"role": "user", "content": "start"}}
	visible := protocol.Clone(full)
	want := []Object{{"role": "user", "parts": []Object{{"text": "start"}}}}
	for round := 1; round <= 2; round++ {
		id, callID := fmt.Sprintf("resp_round_%d", round), fmt.Sprintf("call_round_%d", round)
		s := NewStream(testRequest(), StreamOptions{ID: id, Codec: testCodec{}})
		push(t, s, Object{"text": "before"}, Object{"functionCall": Object{"id": callID, "name": "f", "args": Object{"round": round}}}, Object{"text": "after"})
		out, err := s.Finish(nil)
		if err != nil {
			t.Fatal(err)
		}
		items, _ := objects(out["output"])
		for _, item := range items {
			turns[str(item["id"])] = NativeTurn{ID: id, Contents: s.NativeOutput(), Items: items}
		}
		result := Object{"type": "function_call_output", "call_id": callID, "output": "done"}
		full = append(append(full, items...), result)
		visible = append(append(visible, visibleReplay(items)...), result)
		want = append(want, s.NativeOutput()...)
		want = append(want, Object{"role": "model", "parts": []Object{{"functionResponse": Object{"id": callID, "name": "f", "response": Object{"output": "done"}}}}})
	}
	for _, tc := range []struct {
		name  string
		input []Object
		opts  ConvertOptions
	}{
		{"stateless_capsules", full, ConvertOptions{Model: testModel(), Codec: testCodec{}}},
		{"server_state", visible, ConvertOptions{Model: testModel(), ResolveTurn: func(id string) (NativeTurn, bool) { turn, ok := turns[id]; return turn, ok }}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			converted, err := Convert(Request{Model: testModel().ID, Input: tc.input}, tc.opts)
			if err != nil || !schemasEqual(converted.Native.Contents, want) {
				t.Fatalf("multi-round native boundaries/order changed: %v %#v", err, converted)
			}
		})
	}
}

func TestNewAssistantPartsCannotMutateRestoredNativeTurns(t *testing.T) {
	s, items := replayFixture(t, true)
	for _, extra := range []Object{
		{"type": "reasoning", "summary": []Object{{"type": "summary_text", "text": "new reasoning"}}},
		{"type": "function_call", "call_id": "new_call", "name": "g", "arguments": `{}`},
	} {
		for _, tc := range []struct {
			name  string
			input []Object
			opts  ConvertOptions
		}{
			{"capsule", items, ConvertOptions{Model: testModel(), Codec: testCodec{}}},
			{"server_state", visibleReplay(items), ConvertOptions{Model: testModel(), ResolveTurn: turnResolver(s, items)}},
			{"native_history", nil, ConvertOptions{Model: testModel(), History: s.NativeOutput()}},
		} {
			t.Run(tc.name+"/"+itemKind(extra), func(t *testing.T) {
				input := append(protocol.Clone(tc.input), extra)
				converted, err := Convert(Request{Model: testModel().ID, Input: input}, tc.opts)
				if err != nil || len(converted.Native.Contents) != 2 || !schemasEqual(converted.Native.Contents[0], s.NativeOutput()[0]) {
					t.Fatalf("new assistant part modified a complete native turn: %v %#v", err, converted)
				}
			})
		}
	}
}
