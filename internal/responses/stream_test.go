package responses

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func push(t *testing.T, s *Stream, parts ...Object) {
	t.Helper()
	if e := s.Push(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: parts}}}); e != nil {
		t.Fatal(e)
	}
}
func eventKinds(events []Object) map[string]int {
	m := map[string]int{}
	for _, event := range events {
		m[str(event["type"])]++
	}
	return m
}

// Native 1.5.28's candidate-second-index and candidate-two captures establish
// that cardinality, rather than the numeric index, selects a Responses result.
func TestNativeCandidateCardinality(t *testing.T) {
	for _, index := range []int{0, 1} {
		s := NewStream(testRequest(), StreamOptions{})
		if err := s.Push(protocol.Chunk{Candidates: []protocol.Candidate{{Index: index, Parts: []Object{{"text": "INDEX_ONE"}}, FinishReason: "STOP"}}}); err != nil {
			t.Fatalf("single candidate index=%d: %v", index, err)
		}
		response, err := s.Finish(nil)
		if err != nil {
			t.Fatal(err)
		}
		items, _ := objects(response["output"])
		parts, _ := objects(items[0]["content"])
		if parts[0]["text"] != "INDEX_ONE" {
			t.Fatalf("candidate index=%d lost text: %#v", index, response)
		}
	}
	for _, secondIndex := range []int{0, 1} {
		s := NewStream(testRequest(), StreamOptions{})
		err := s.Push(protocol.Chunk{Candidates: []protocol.Candidate{{Index: 0, Parts: []Object{{"text": "one"}}}, {Index: secondIndex, Parts: []Object{{"text": "two"}}}}})
		var protocolErr *protocol.Error
		if !errors.As(err, &protocolErr) || protocolErr.Code != "unsupported_candidate" || protocolErr.Status != 502 {
			t.Fatalf("multiple candidates (second index=%d) accepted: %v", secondIndex, err)
		}
	}
}

func TestNativeFinishReasonsDoNotReportFalseSuccess(t *testing.T) {
	cases := []struct {
		reason, status, incomplete, errorCode string
	}{
		{"STOP", "completed", "", ""},
		{"MAX_TOKENS", "incomplete", "max_output_tokens", ""},
	}
	for _, reason := range []string{"SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "MODEL_ARMOR", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION"} {
		cases = append(cases, struct{ reason, status, incomplete, errorCode string }{reason, "incomplete", "content_filter", ""})
	}
	for _, reason := range []string{"MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "TOO_MANY_TOOL_CALLS"} {
		cases = append(cases, struct{ reason, status, incomplete, errorCode string }{reason, "", "", "upstream_tool_error"})
	}
	for _, reason := range []string{"FINISH_REASON_UNSPECIFIED", "OTHER", "IMAGE_OTHER", "NO_IMAGE", "MALFORMED_RESPONSE", "111", "FUTURE_UNKNOWN_REASON"} {
		cases = append(cases, struct{ reason, status, incomplete, errorCode string }{reason, "", "", "upstream_finish_reason"})
	}
	cases = append(cases, struct{ reason, status, incomplete, errorCode string }{"CONTINUATION", "", "", "continuation_exhausted"})
	for _, tc := range cases {
		t.Run(tc.reason, func(t *testing.T) {
			s := NewStream(testRequest(), StreamOptions{})
			if err := s.Push(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []Object{{"text": "partial output"}}, FinishReason: tc.reason}}}); err != nil {
				t.Fatal(err)
			}
			out, err := s.Finish(nil)
			if tc.errorCode != "" {
				var upstream *protocol.Error
				if !errors.As(err, &upstream) || upstream.Status != 502 || upstream.Code != tc.errorCode {
					t.Fatalf("incorrect error: %v", err)
				}
				out, err = s.Fail(err)
				if err != nil || out["status"] != "failed" {
					t.Fatalf("error became a success: %v %v", out, err)
				}
				return
			}
			if err != nil || out["status"] != tc.status {
				t.Fatalf("incorrect terminal state: %v %v", out, err)
			}
			if tc.incomplete != "" {
				details, _ := asObject(out["incomplete_details"])
				if details["reason"] != tc.incomplete {
					t.Fatalf("incorrect incomplete reason: %v", details)
				}
			}
		})
	}
}

func TestTextLifecycleAndCumulativeUsage(t *testing.T) {
	var events []Object
	s := NewStream(testRequest(), StreamOptions{ID: "resp_test", CreatedAt: 123, Emit: func(e Object) error { events = append(events, e); return nil }})
	push(t, s, Object{"text": "hello "})
	if e := s.Push(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []Object{{"text": "world"}}, FinishReason: "STOP"}}, Usage: &protocol.Usage{InputTokens: 10, OutputTokens: 2, CachedTokens: 3}}); e != nil {
		t.Fatal(e)
	}
	response, e := s.Finish(&protocol.Usage{InputTokens: 10, OutputTokens: 4, CachedTokens: 3, ReasoningTokens: 2})
	if e != nil {
		t.Fatal(e)
	}
	if response["status"] != "completed" || response["id"] != "resp_test" {
		t.Fatal(response)
	}
	items, _ := objects(response["output"])
	content, _ := objects(items[0]["content"])
	if content[0]["text"] != "hello world" {
		t.Fatal(content)
	}
	usage, _ := asObject(response["usage"])
	if usage["total_tokens"] != float64(14) {
		t.Fatalf("usage snapshots were added: %#v", usage)
	}
	for i, event := range events {
		if event["sequence_number"] != float64(i) {
			t.Fatalf("sequence %d: %#v", i, event)
		}
	}
	kinds := eventKinds(events)
	for _, kind := range []string{"response.created", "response.in_progress", "response.output_item.added", "response.content_part.added", "response.output_text.done", "response.content_part.done", "response.output_item.done", "response.completed"} {
		if kinds[kind] != 1 {
			t.Fatalf("%s count %d", kind, kinds[kind])
		}
	}
	if kinds["response.output_text.delta"] != 2 {
		t.Fatal(kinds)
	}
}

func TestOpaqueReasoningRoundTripPreservesSignedNativeTurn(t *testing.T) {
	s := NewStream(testRequest(), StreamOptions{Codec: testCodec{}, Model: testModel().ID})
	push(t, s, Object{"text": "consider ", "thought": true}, Object{"text": "the file", "thought": true}, Object{"functionCall": Object{"id": "original-id", "name": "read_file", "args": Object{"Path": "x"}}, "thoughtSignature": "AQIDBA=="})
	out, e := s.Finish(nil)
	if e != nil {
		t.Fatal(e)
	}
	output, _ := objects(out["output"])
	if len(output) != 2 || output[0]["type"] != "reasoning" || output[0]["encrypted_content"] == nil {
		t.Fatal(output)
	}
	items := []Object{{"type": "message", "role": "user", "content": "hello"}}
	items = append(items, output...)
	items = append(items, Object{"type": "function_call_output", "call_id": "original-id", "output": "contents"})
	r := Request{Model: testModel().ID, Input: items}
	c, e := Convert(r, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if e != nil {
		t.Fatal(e)
	}
	if len(c.Native.Contents) != 3 {
		t.Fatalf("capsule + visible call duplicated native contents: %#v", c.Native.Contents)
	}
	if !schemasEqual(c.Native.Contents[1], s.NativeOutput()[0]) {
		t.Fatalf("signed turn changed: got %#v want %#v", c.Native.Contents[1], s.NativeOutput()[0])
	}
	parts, _ := objects(c.Native.Contents[1]["parts"])
	if len(parts) != 2 || parts[1]["thoughtSignature"] != "AQIDBA==" {
		t.Fatal(parts)
	}
	wrong := testModel()
	wrong.ID = "another-model"
	degraded, e := Convert(r, ConvertOptions{Model: wrong, Codec: testCodec{}})
	if e != nil {
		t.Fatalf("cross-model capsule should degrade without failing: %v", e)
	}
	rawDegraded, err := json.Marshal(degraded.Native.Contents)
	if err != nil || strings.Contains(string(rawDegraded), "thoughtSignature") {
		t.Fatalf("cross-model degraded contents must strip thoughtSignature: contents=%s err=%v", rawDegraded, err)
	}
	if !strings.Contains(string(rawDegraded), "functionCall") || !strings.Contains(string(rawDegraded), "functionResponse") {
		t.Fatalf("cross-model degraded contents should retain visible tool exchange: %s", rawDegraded)
	}
}

func TestGroundingMetadataTranslatesToWebSearchCallAndCitations(t *testing.T) {
	var events []Object
	s := NewStream(testRequest(), StreamOptions{Model: testModel().ID, Emit: func(e Object) error {
		events = append(events, e)
		return nil
	}})
	err := s.Push(protocol.Chunk{Candidates: []protocol.Candidate{{
		Parts: []Object{
			{"toolCall": Object{"toolType": "GOOGLE_SEARCH_WEB", "args": Object{"queries": []any{"go 1.24 release date"}}}},
			{"toolResponse": Object{"toolType": "GOOGLE_SEARCH_WEB", "response": Object{}}},
			{"text": "Go 1.24 was released in February 2025."},
		},
		GroundingMetadata: Object{
			"webSearchQueries": []any{"go 1.24 release date"},
			"groundingChunks": []any{
				Object{"web": Object{"uri": "https://go.dev/doc/go1.24", "title": "Go 1.24 Release Notes"}},
			},
			"groundingSupports": []any{
				Object{
					"segment":               Object{"startIndex": 0, "endIndex": 38, "text": "Go 1.24 was released in February 2025."},
					"groundingChunkIndices": []any{0},
				},
			},
		},
		FinishReason: "STOP",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := s.Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	output, _ := objects(resp["output"])
	var wsItem, msgItem Object
	for _, item := range output {
		switch item["type"] {
		case "web_search_call":
			wsItem = item
		case "message":
			msgItem = item
		}
	}
	if wsItem == nil {
		t.Fatalf("expected web_search_call item in output: %#v", output)
	}
	if wsItem["status"] != "completed" {
		t.Fatalf("expected completed web_search_call, got %#v", wsItem)
	}
	action, _ := asObject(wsItem["action"])
	if action["type"] != "search" || action["query"] != "go 1.24 release date" {
		t.Fatalf("unexpected web_search_call action: %#v", action)
	}
	sources, _ := objects(action["sources"])
	if len(sources) != 1 || sources[0]["url"] != "https://go.dev/doc/go1.24" {
		t.Fatalf("unexpected web_search_call sources: %#v", sources)
	}
	if msgItem == nil {
		t.Fatalf("expected message item in output: %#v", output)
	}
	content, _ := objects(msgItem["content"])
	annotations, _ := objects(content[0]["annotations"])
	if len(annotations) != 1 {
		t.Fatalf("expected 1 url_citation annotation, got %#v", annotations)
	}
	ann := annotations[0]
	if ann["type"] != "url_citation" || ann["url"] != "https://go.dev/doc/go1.24" || ann["title"] != "Go 1.24 Release Notes" || intFromAny(ann["start_index"]) != 0 || intFromAny(ann["end_index"]) != 38 {
		t.Fatalf("unexpected annotation: %#v", ann)
	}
	wantEvents := map[string]bool{
		"response.web_search_call.in_progress":  false,
		"response.web_search_call.searching":    false,
		"response.web_search_call.completed":    false,
		"response.output_text.annotation.added": false,
	}
	for _, ev := range events {
		if typ, ok := ev["type"].(string); ok {
			if _, tracked := wantEvents[typ]; tracked {
				wantEvents[typ] = true
			}
		}
	}
	for typ, seen := range wantEvents {
		if !seen {
			t.Fatalf("missing expected SSE event %s", typ)
		}
	}
	// Multi-turn replay echoing web_search_call must succeed.
	next := Request{
		Model: testModel().ID,
		Input: []any{
			map[string]any{"type": "web_search_call", "id": wsItem["id"], "status": "completed", "action": action},
			map[string]any{"role": "user", "content": "tell me more"},
		},
	}
	if _, err := Convert(next, ConvertOptions{Model: testModel()}); err != nil {
		t.Fatalf("echoed web_search_call should be accepted on next turn: %v", err)
	}
}

// An isolated CLI 1.5.30 capture with empty text/thought parts around a
// read_file call emitted no text_delta and replayed only the signed call. Empty
// text can still carry message-level signature bytes, which must survive.
// Reproduction fixtures: testdata/native-empty-parts-1.5.30.json.
func TestEmptyTextPartsDoNotEmitMessagesOrLoseSignatures(t *testing.T) {
	var events []Object
	s := NewStream(testRequest(), StreamOptions{Codec: testCodec{}, Model: testModel().ID, Emit: func(e Object) error {
		events = append(events, e)
		return nil
	}})
	push(t, s,
		Object{"text": "", "thought": true},
		Object{"text": "", "thoughtSignature": "AQID"},
		Object{"functionCall": Object{"id": "empty-text-call", "name": "read_file", "args": Object{"Path": "/work/fixture.txt"}}},
		Object{"text": ""},
	)
	out, err := s.Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := objects(out["output"])
	if len(items) != 2 || items[0]["type"] != "reasoning" || items[1]["type"] != "function_call" {
		t.Fatalf("empty native text created visible output: %#v", items)
	}
	for _, event := range events {
		switch event["type"] {
		case "response.content_part.added", "response.content_part.done", "response.output_text.done", "response.output_text.delta", "response.reasoning_summary_part.added":
			t.Fatalf("empty native text created a text lifecycle: %#v", event)
		}
	}
	parts, _ := objects(s.NativeOutput()[0]["parts"])
	if len(parts) != 1 || parts[0]["functionCall"] == nil || parts[0]["thoughtSignature"] != "AQID" {
		t.Fatalf("empty text lost or misplaced native signature: %#v", parts)
	}
	input := append([]Object{{"role": "user", "content": "Read the file."}}, items...)
	input = append(input, Object{"type": "function_call_output", "call_id": "empty-text-call", "output": "FIXTURE_FILE_CONTENT"})
	converted, err := Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(converted.Native.Contents) != 3 || !schemasEqual(converted.Native.Contents[1], s.NativeOutput()[0]) {
		t.Fatalf("signed native turn did not round trip: %#v", converted.Native.Contents)
	}
}

func TestEmptyTextDoesNotSplitVisibleOutput(t *testing.T) {
	s := NewStream(testRequest(), StreamOptions{})
	push(t, s, Object{"text": ""}, Object{"text": "hello"}, Object{"text": "", "thought": true}, Object{"text": ""}, Object{"text": " \n"}, Object{"text": "world"}, Object{"text": ""})
	out, err := s.Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := objects(out["output"])
	if len(items) != 1 || items[0]["type"] != "message" {
		t.Fatalf("empty text split a visible message: %#v", items)
	}
	content, _ := objects(items[0]["content"])
	if len(content) != 1 || content[0]["text"] != "hello \nworld" {
		t.Fatalf("visible text or whitespace changed: %#v", content)
	}
}

func TestPartialArgumentsAndNativeIDAreStable(t *testing.T) {
	var events []Object
	s := NewStream(testRequest(), StreamOptions{Emit: func(e Object) error { events = append(events, e); return nil }})
	push(t, s, Object{"functionCall": Object{"id": "native-id", "name": "search"}})
	// CLI 1.5.30 ignores empty text between a call header and partialArgs;
	// it must not prematurely close an incomplete JSON argument stream.
	push(t, s, Object{"text": ""})
	push(t, s, Object{"functionCall": Object{"partialArgs": []Object{{"stringValue": "{\"query\":"}}}})
	push(t, s, Object{"text": "", "thought": true})
	push(t, s, Object{"functionCall": Object{"partialArgs": []Object{{"stringValue": "\"needle\"}"}}}})
	out, e := s.Finish(nil)
	if e != nil {
		t.Fatal(e)
	}
	items, _ := objects(out["output"])
	if items[0]["call_id"] != "native-id" || items[0]["arguments"] != `{"query":"needle"}` {
		t.Fatal(items)
	}
	if eventKinds(events)["response.function_call_arguments.delta"] != 2 || eventKinds(events)["response.function_call_arguments.done"] != 1 {
		t.Fatal(events)
	}
	fc, _ := asObject(s.Calls()["native-id"]["functionCall"])
	if !schemasEqual(fc["args"], Object{"query": "needle"}) {
		t.Fatal(fc)
	}
}

func TestUnsupportedPartialArgsCannotBecomeExecutableTool(t *testing.T) {
	cases := []Object{
		{"functionCall": Object{"partialArgs": []Object{{"stringValue": "{}", "jsonPath": "$.x"}}}},
		{"functionCall": Object{"partialArgs": []Object{{"numberValue": 1}}}},
		{"functionCall": Object{"partialArgs": []Object{{"stringValue": "{}"}}}, "thoughtSignature": "AQ=="},
	}
	for _, part := range cases {
		s := NewStream(testRequest(), StreamOptions{})
		push(t, s, Object{"functionCall": Object{"id": "call", "name": "f"}})
		e := s.Push(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []Object{part}}}})
		if e == nil {
			t.Fatal("unsupported native delta accepted", part)
		}
	}
	s := NewStream(testRequest(), StreamOptions{})
	push(t, s, Object{"functionCall": Object{"name": "f"}})
	if _, e := s.Finish(nil); e == nil {
		t.Fatal("unfinished arguments completed")
	}
}

func TestStandaloneSignatureAttachmentMatchesOriginalPriority(t *testing.T) {
	s := NewStream(testRequest(), StreamOptions{Codec: testCodec{}})
	push(t, s, Object{"text": "thought", "thought": true}, Object{"functionCall": Object{"id": "id", "name": "f", "args": Object{}}}, Object{"text": "visible"}, Object{"thoughtSignature": "AAECAw=="})
	if _, e := s.Finish(nil); e != nil {
		t.Fatal(e)
	}
	parts, _ := objects(s.NativeOutput()[0]["parts"])
	if parts[1]["text"] != "visible" || parts[1]["thoughtSignature"] != "AAECAw==" {
		t.Fatal(parts)
	}
	if _, ok := parts[2]["thoughtSignature"]; ok {
		t.Fatal("signature wrongly preferred function call over visible text")
	}
}

func TestIncompleteAndFailureEvents(t *testing.T) {
	var events []Object
	s := NewStream(testRequest(), StreamOptions{Emit: func(e Object) error { events = append(events, e); return nil }})
	if e := s.Push(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []Object{{"text": "partial"}}, FinishReason: "MAX_TOKENS"}}}); e != nil {
		t.Fatal(e)
	}
	r, e := s.Finish(nil)
	if e != nil {
		t.Fatal(e)
	}
	if r["status"] != "incomplete" || eventKinds(events)["response.incomplete"] != 1 {
		t.Fatal(r, events)
	}
	s = NewStream(testRequest(), StreamOptions{})
	push(t, s, Object{"text": "partial"})
	r, e = s.Fail(errors.New("socket closed"))
	if e != nil || r["status"] != "failed" {
		t.Fatal(r, e)
	}
}

func TestStreamPropagatesConsumerCancellation(t *testing.T) {
	want := errors.New("client disconnected")
	s := NewStream(testRequest(), StreamOptions{Emit: func(e Object) error {
		if e["type"] == "response.output_text.delta" {
			return want
		}
		return nil
	}})
	e := s.Push(protocol.Chunk{Candidates: []protocol.Candidate{{Parts: []Object{{"text": "hello"}}}}})
	if !errors.Is(e, want) {
		t.Fatal(e)
	}
}

func TestEncryptedReplayRejectsEditedVisibleItems(t *testing.T) {
	s := NewStream(testRequest(), StreamOptions{Codec: testCodec{}})
	push(t, s, Object{"text": "analysis", "thought": true}, Object{"text": "original"}, Object{"functionCall": Object{"id": "stable", "name": "f", "args": Object{"x": 1}}, "thoughtSignature": "AQID"})
	result, err := s.Finish(nil)
	if err != nil {
		t.Fatal(err)
	}
	items, _ := objects(result["output"])
	input := append([]Object{{"role": "user", "content": "hello"}}, protocol.Clone(items)...)
	input[2]["content"] = []Object{{"type": "output_text", "text": "edited"}}
	_, err = Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if err == nil {
		t.Fatal("edited signed history was silently replaced")
	}
	input = append([]Object{{"role": "user", "content": "hello"}}, protocol.Clone(items)...)
	delete(input[3], "id")
	input[3]["arguments"] = `{"x":2}`
	_, err = Convert(Request{Model: testModel().ID, Input: input}, ConvertOptions{Model: testModel(), Codec: testCodec{}})
	if err == nil {
		t.Fatal("edited signed call without item id was silently replaced")
	}
}
