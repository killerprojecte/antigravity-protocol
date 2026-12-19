package responses

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type StreamOptions struct {
	ID        string
	CreatedAt int64
	// Model is the resolved native variant ID used to bind encrypted reasoning.
	// The public response model remains Request.Model.
	// If omitted Request.Model is used.
	Model string
	Codec Codec
	Emit  func(Object) error
	// OnUsage runs once per logical Generate or SearchWeb, even on failure.
	// A nil snapshot means the backend reported no usage for this call.
	OnUsage func(model string, usage *protocol.Usage)
}

type outputItem struct {
	object       Object
	index        int
	text         strings.Builder
	contentAdded bool
	contentDone  bool
	done         bool
	arguments    strings.Builder
	nativeIndex  int
	callClosed   bool
	hosted       bool
}

// Stream serially consumes native chunks. The gateway should call it from the
// same goroutine as Backend.Generate; callbacks may propagate cancellation.
type Stream struct {
	req              Request
	opts             StreamOptions
	response         Object
	items            []*outputItem
	seq              int
	started          bool
	finished         bool
	text             *outputItem
	reasoning        *outputItem
	openCall         *outputItem
	lastKind         string
	nativeParts      []Object
	nativeHistory    []Object
	searchName       string
	searchCalls      []Object
	searchIDs        map[string]bool
	calls            map[string]Object
	usage            *protocol.Usage
	finishReason     string
	pendingSignature []byte
	hasSignature     bool
	grounding        Object
	webSearch        *outputItem
}

func NewStream(req Request, opts StreamOptions) *Stream {
	req = req.responseOptions()
	if opts.ID == "" {
		opts.ID = newID("resp_")
	}
	if opts.CreatedAt == 0 {
		opts.CreatedAt = time.Now().Unix()
	}
	if opts.Model == "" {
		opts.Model = req.Model
	}
	store := true
	if req.Store != nil {
		store = *req.Store
	}
	tools := req.Tools
	if tools == nil {
		tools = []Object{}
	}
	toolChoice := req.ToolChoice
	if toolChoice == nil {
		toolChoice = "auto"
	}
	metadata := req.Metadata
	if metadata == nil {
		metadata = map[string]string{}
	}
	reasoning := req.Reasoning
	if reasoning == nil {
		reasoning = Object{"effort": nil, "summary": nil}
	}
	text := req.Text
	if text == nil {
		text = Object{"format": Object{"type": "text"}}
	}
	response := Object{
		"id": opts.ID, "object": "response", "created_at": opts.CreatedAt, "status": "in_progress", "background": req.Background,
		"error": nil, "incomplete_details": nil, "instructions": nil, "max_output_tokens": req.MaxOutputTokens,
		"model": req.Model, "output": []Object{}, "parallel_tool_calls": true, "previous_response_id": nil,
		"reasoning": reasoning, "store": store, "temperature": req.Temperature, "text": text, "tool_choice": toolChoice,
		"tools": tools, "top_p": req.TopP, "truncation": "disabled", "usage": nil, "metadata": metadata, "service_tier": "default",
	}
	if req.Instructions != "" {
		response["instructions"] = req.Instructions
	}
	if req.PreviousResponseID != "" {
		response["previous_response_id"] = req.PreviousResponseID
	}
	if req.User != "" {
		response["user"] = req.User
	}
	if req.PromptCacheKey != "" {
		response["prompt_cache_key"] = req.PromptCacheKey
	}
	if req.SafetyIdentifier != "" {
		response["safety_identifier"] = req.SafetyIdentifier
	}
	return &Stream{req: req, opts: opts, response: response, calls: map[string]Object{}}
}

func (s *Stream) emit(kind string, fields Object) error {
	if fields == nil {
		fields = Object{}
	}
	fields["type"] = kind
	fields["sequence_number"] = s.seq
	s.seq++
	if s.opts.Emit != nil {
		return s.opts.Emit(protocol.Clone(fields))
	}
	return nil
}

func (s *Stream) Start() error {
	if s.started {
		return nil
	}
	s.started = true
	if err := s.emit("response.created", Object{"response": s.snapshot()}); err != nil {
		return err
	}
	return s.emit("response.in_progress", Object{"response": s.snapshot()})
}

func (s *Stream) Push(chunk protocol.Chunk) error {
	if s.finished {
		return errors.New("response stream already finished")
	}
	if err := s.Start(); err != nil {
		return err
	}
	if chunk.Usage != nil {
		copy := *chunk.Usage
		s.usage = &copy
	}
	// The native executor checks cardinality, not the candidate's index. A
	// single candidate with index=1 is valid; two index=0 candidates are not.
	if len(chunk.Candidates) > 1 {
		return &protocol.Error{Status: 502, Code: "unsupported_candidate", Message: "Upstream returned multiple candidates for one Responses result"}
	}
	for _, candidate := range chunk.Candidates {
		if candidate.FinishReason != "" {
			s.finishReason = candidate.FinishReason
		}
		if len(candidate.GroundingMetadata) > 0 {
			if err := s.mergeGrounding(candidate.GroundingMetadata); err != nil {
				return err
			}
		}
		for _, part := range candidate.Parts {
			if err := s.pushPart(protocol.Clone(part)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Stream) pushPart(part Object) error {
	var signature []byte
	if encoded := str(part["thoughtSignature"]); encoded != "" {
		encoding := base64.StdEncoding
		if strings.ContainsAny(encoded, "-_") {
			encoding = base64.URLEncoding
		}
		if len(encoded)%4 != 0 {
			encoding = encoding.WithPadding(base64.NoPadding)
		}
		var err error
		signature, err = encoding.DecodeString(encoded)
		if err != nil {
			return &protocol.Error{Status: 502, Code: "invalid_upstream_signature", Message: "Upstream thought signature is not valid ProtoJSON base64"}
		}
		part["thoughtSignature"] = base64.StdEncoding.EncodeToString(signature)
		s.hasSignature = true
		if err := s.ensureReasoning(); err != nil {
			return err
		}
	}
	if fc, ok := asObject(part["functionCall"]); ok {
		return s.pushCall(part, fc)
	}
	if tc, ok := asObject(part["toolCall"]); ok {
		return s.pushServerToolCall(tc)
	}
	if _, ok := asObject(part["toolResponse"]); ok {
		return s.ensureWebSearch()
	}
	text, hasText := part["text"].(string)
	if hasText {
		if len(signature) > 0 {
			// CLI 1.5.28 consumes text signatures into message-level bytes,
			// including signatures delivered across parts or later SSE blocks.
			// The request-side attacher later selects visible text, then a call,
			// then the first part, without replacing a call's own signature.
			// Both original CCPA and AICode replay captures verify this behavior.
			s.pendingSignature = append(s.pendingSignature, signature...)
			delete(part, "thoughtSignature")
		}
		// Native 1.5.30 ignores empty text, including empty thought text,
		// while retaining its signature bytes. Do not create a visible output
		// item, split existing text, or close an in-flight partial tool call.
		if text == "" {
			return nil
		}
		if err := s.closeCall(); err != nil {
			return err
		}
		kind := "text"
		if truth(part["thought"]) {
			kind = "reasoning"
		}
		if kind == "reasoning" {
			if err := s.closeText(); err != nil {
				return err
			}
			if err := s.ensureReasoning(); err != nil {
				return err
			}
			if !s.reasoning.contentAdded {
				s.reasoning.contentAdded = true
				s.reasoning.object["summary"] = []Object{{"type": "summary_text", "text": ""}}
				if err := s.emit("response.reasoning_summary_part.added", Object{"item_id": s.reasoning.object["id"], "output_index": s.reasoning.index, "summary_index": 0, "part": Object{"type": "summary_text", "text": ""}}); err != nil {
					return err
				}
			}
			if text != "" {
				s.reasoning.text.WriteString(text)
				if err := s.emit("response.reasoning_summary_text.delta", Object{"item_id": s.reasoning.object["id"], "output_index": s.reasoning.index, "summary_index": 0, "delta": text}); err != nil {
					return err
				}
			}
		} else {
			if s.text == nil || s.lastKind != "text" {
				if err := s.ensureText(); err != nil {
					return err
				}
			}
			if text != "" {
				s.text.text.WriteString(text)
				if err := s.emit("response.output_text.delta", Object{"item_id": s.text.object["id"], "output_index": s.text.index, "content_index": 0, "delta": text, "logprobs": []any{}}); err != nil {
					return err
				}
			}
		}
		s.appendNativeText(part, kind)
		s.lastKind = kind
		return nil
	}
	if len(signature) > 0 {
		// Standalone signatures are message-level state in the original codec.
		// Attach at completion using its non-thought/text, call, first-part order.
		s.pendingSignature = append(s.pendingSignature, signature...)
		return nil
	}
	if len(part) == 0 {
		return nil
	}
	return &protocol.Error{Status: 502, Code: "unsupported_upstream_part", Message: "Upstream returned an output modality that cannot be represented by this text/function Responses gateway"}
}

func (s *Stream) appendNativeText(part Object, kind string) {
	if len(s.nativeParts) > 0 && s.lastKind == kind {
		last := s.nativeParts[len(s.nativeParts)-1]
		if previous, ok := last["text"].(string); ok && truth(last["thought"]) == truth(part["thought"]) {
			oldSig, newSig := str(last["thoughtSignature"]), str(part["thoughtSignature"])
			oldMetadata, newMetadata := protocol.Clone(last), protocol.Clone(part)
			for _, key := range []string{"text", "thought", "thoughtSignature"} {
				delete(oldMetadata, key)
				delete(newMetadata, key)
			}
			if (newSig == "" || oldSig == "" || oldSig == newSig) && schemasEqual(oldMetadata, newMetadata) {
				last["text"] = previous + str(part["text"])
				if newSig != "" {
					last["thoughtSignature"] = newSig
				}
				return
			}
		}
	}
	s.nativeParts = append(s.nativeParts, part)
}

func (s *Stream) addItem(object Object) (*outputItem, error) {
	i := &outputItem{object: object, index: len(s.items), nativeIndex: -1}
	s.items = append(s.items, i)
	if err := s.emit("response.output_item.added", Object{"output_index": i.index, "item": protocol.Clone(object)}); err != nil {
		return nil, err
	}
	return i, nil
}

func (s *Stream) ensureText() error {
	i, err := s.addItem(Object{"id": newID("msg_"), "type": "message", "status": "in_progress", "role": "assistant", "content": []Object{}})
	if err != nil {
		return err
	}
	s.text = i
	i.contentAdded = true
	return s.emit("response.content_part.added", Object{"item_id": i.object["id"], "output_index": i.index, "content_index": 0, "part": Object{"type": "output_text", "text": "", "annotations": []any{}, "logprobs": []any{}}})
}

func (s *Stream) ensureReasoning() error {
	if s.reasoning != nil {
		return nil
	}
	i, err := s.addItem(Object{"id": newID("rs_"), "type": "reasoning", "status": "in_progress", "summary": []Object{}})
	if err != nil {
		return err
	}
	s.reasoning = i
	return nil
}

func (s *Stream) pushServerToolCall(tc Object) error {
	if args, ok := asObject(tc["args"]); ok {
		if queries := stringSlice(args["queries"]); len(queries) > 0 {
			return s.mergeGrounding(Object{"webSearchQueries": queries})
		}
	}
	return s.ensureWebSearch()
}

func (s *Stream) mergeGrounding(gm Object) error {
	if s.grounding == nil {
		s.grounding = Object{}
	}
	if queries := stringSlice(gm["webSearchQueries"]); len(queries) > 0 {
		existing := stringSlice(s.grounding["webSearchQueries"])
		seen := map[string]bool{}
		for _, q := range existing {
			seen[q] = true
		}
		for _, q := range queries {
			if q != "" && !seen[q] {
				existing = append(existing, q)
				seen[q] = true
			}
		}
		s.grounding["webSearchQueries"] = existing
	}
	if chunks, ok := objects(gm["groundingChunks"]); ok && len(chunks) > 0 {
		prev, _ := objects(s.grounding["groundingChunks"])
		if len(chunks) >= len(prev) {
			s.grounding["groundingChunks"] = protocol.Clone(chunks)
		}
	}
	if supports, ok := objects(gm["groundingSupports"]); ok && len(supports) > 0 {
		prev, _ := objects(s.grounding["groundingSupports"])
		if len(supports) >= len(prev) {
			s.grounding["groundingSupports"] = protocol.Clone(supports)
		}
	}
	if len(stringSlice(s.grounding["webSearchQueries"])) > 0 || len(s.groundingChunks()) > 0 {
		return s.ensureWebSearch()
	}
	return nil
}

func (s *Stream) ensureWebSearch() error {
	if s.webSearch != nil {
		return nil
	}
	i, err := s.addItem(Object{"id": newID("ws_"), "type": "web_search_call", "status": "in_progress"})
	if err != nil {
		return err
	}
	s.webSearch = i
	if err := s.emit("response.web_search_call.in_progress", Object{"item_id": i.object["id"], "output_index": i.index}); err != nil {
		return err
	}
	return s.emit("response.web_search_call.searching", Object{"item_id": i.object["id"], "output_index": i.index})
}

func (s *Stream) groundingChunks() []Object {
	if s.grounding == nil {
		return nil
	}
	chunks, _ := objects(s.grounding["groundingChunks"])
	return chunks
}

func (s *Stream) groundingAction() Object {
	if s.grounding == nil {
		return nil
	}
	queries := stringSlice(s.grounding["webSearchQueries"])
	sources := []Object{}
	seenURL := map[string]bool{}
	for _, chunk := range s.groundingChunks() {
		web, _ := asObject(chunk["web"])
		uri := str(web["uri"])
		if uri == "" || seenURL[uri] {
			continue
		}
		seenURL[uri] = true
		sources = append(sources, Object{"type": "url", "url": uri})
	}
	if len(queries) == 0 && len(sources) == 0 {
		return nil
	}
	action := Object{"type": "search"}
	if len(queries) > 0 {
		action["query"] = queries[0]
		action["queries"] = queries
	}
	if len(sources) > 0 {
		action["sources"] = sources
	}
	return action
}

func (s *Stream) urlCitations() []Object {
	if s.grounding == nil {
		return nil
	}
	chunks := s.groundingChunks()
	if len(chunks) == 0 {
		return nil
	}
	annotations := []Object{}
	seen := map[string]bool{}
	add := func(idx int, start, end int) {
		if idx < 0 || idx >= len(chunks) {
			return
		}
		web, _ := asObject(chunks[idx]["web"])
		uri := str(web["uri"])
		if uri == "" {
			return
		}
		key := fmt.Sprintf("%s|%d|%d", uri, start, end)
		if seen[key] {
			return
		}
		seen[key] = true
		title := str(web["title"])
		if title == "" {
			title = str(web["domain"])
		}
		annotations = append(annotations, Object{
			"type":        "url_citation",
			"url":         uri,
			"title":       title,
			"start_index": start,
			"end_index":   end,
		})
	}
	if supports, ok := objects(s.grounding["groundingSupports"]); ok && len(supports) > 0 {
		for _, support := range supports {
			seg, _ := asObject(support["segment"])
			start := intFromAny(seg["startIndex"])
			end := intFromAny(seg["endIndex"])
			for _, rawIdx := range sliceAny(support["groundingChunkIndices"]) {
				add(intFromAny(rawIdx), start, end)
			}
		}
	}
	if len(annotations) == 0 {
		for i := range chunks {
			add(i, 0, 0)
		}
	}
	return annotations
}

func stringSlice(v any) []string {
	switch list := v.(type) {
	case []string:
		return append([]string(nil), list...)
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func sliceAny(v any) []any {
	switch list := v.(type) {
	case []any:
		return list
	case []int:
		out := make([]any, len(list))
		for i, n := range list {
			out[i] = n
		}
		return out
	default:
		return nil
	}
}

func intFromAny(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int32:
		return int(n)
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	default:
		return 0
	}
}

func (s *Stream) closeText() error {
	if s.text == nil || s.text.contentDone {
		return nil
	}
	i := s.text
	i.contentDone = true
	annotations := []any{}
	if citations := s.urlCitations(); len(citations) > 0 {
		annotations = make([]any, 0, len(citations))
		for idx, ann := range citations {
			annotations = append(annotations, ann)
			if err := s.emit("response.output_text.annotation.added", Object{
				"item_id":          i.object["id"],
				"output_index":     i.index,
				"content_index":    0,
				"annotation_index": idx,
				"annotation":       protocol.Clone(ann),
			}); err != nil {
				return err
			}
		}
	}
	part := Object{"type": "output_text", "text": i.text.String(), "annotations": annotations, "logprobs": []any{}}
	i.object["content"] = []Object{part}
	if err := s.emit("response.output_text.done", Object{"item_id": i.object["id"], "output_index": i.index, "content_index": 0, "text": i.text.String(), "logprobs": []any{}}); err != nil {
		return err
	}
	return s.emit("response.content_part.done", Object{"item_id": i.object["id"], "output_index": i.index, "content_index": 0, "part": part})
}

func (s *Stream) pushCall(part, fc Object) error {
	if partial, present := fc["partialArgs"]; present {
		if s.openCall == nil {
			return &protocol.Error{Status: 502, Code: "invalid_tool_delta", Message: "Partial tool arguments arrived without an open function call"}
		}
		_, hasArgs := fc["args"]
		if str(fc["id"]) != "" || str(fc["name"]) != "" || hasArgs || truth(fc["willContinue"]) || str(part["thoughtSignature"]) != "" {
			return &protocol.Error{Status: 502, Code: "unsupported_tool_delta", Message: "Unsupported native partialArgs continuation shape"}
		}
		fragments, ok := objects(partial)
		if !ok {
			return &protocol.Error{Status: 502, Code: "invalid_tool_delta", Message: "partialArgs must be an array"}
		}
		var delta strings.Builder
		for _, fragment := range fragments {
			value, ok := fragment["stringValue"].(string)
			if !ok || str(fragment["jsonPath"]) != "" || truth(fragment["willContinue"]) {
				return &protocol.Error{Status: 502, Code: "unsupported_tool_delta", Message: "Only native string partialArgs with an empty JSON path are supported"}
			}
			delta.WriteString(value)
		}
		if delta.Len() > 0 {
			s.openCall.arguments.WriteString(delta.String())
			if s.openCall.hosted {
				return nil
			}
			return s.emit("response.function_call_arguments.delta", Object{"item_id": s.openCall.object["id"], "output_index": s.openCall.index, "delta": delta.String()})
		}
		return nil
	}
	if truth(fc["willContinue"]) {
		return &protocol.Error{Status: 502, Code: "unsupported_tool_delta", Message: "Native functionCall.willContinue is unsupported by CLI 1.5.28"}
	}
	if err := s.closeCall(); err != nil {
		return err
	}
	if err := s.closeText(); err != nil {
		return err
	}
	id := str(fc["id"])
	if id == "" {
		id = newNativeCallID()
		fc["id"] = id
	}
	if _, exists := s.calls[id]; exists || s.searchIDs[id] {
		return &protocol.Error{Status: 502, Code: "duplicate_tool_call", Message: "Upstream reused a function call ID within one response"}
	}
	name := str(fc["name"])
	if name == "" {
		return &protocol.Error{Status: 502, Code: "invalid_tool_call", Message: "Upstream function call has no name"}
	}
	var i *outputItem
	if name == s.searchName {
		choice, _ := asObject(s.req.ToolChoice)
		if s.req.ToolChoice == "none" || str(choice["type"]) == "function" {
			return &protocol.Error{Status: 502, Code: "unexpected_tool_call", Message: "Upstream requested a search excluded by tool_choice"}
		}
		if err := s.ensureWebSearch(); err != nil {
			return err
		}
		i = &outputItem{hosted: true}
		s.searchIDs[id] = true
	} else {
		var err error
		i, err = s.addItem(Object{"id": newID("fc_"), "type": "function_call", "status": "in_progress", "call_id": id, "name": name, "arguments": ""})
		if err != nil {
			return err
		}
	}
	i.nativeIndex = len(s.nativeParts)
	s.nativeParts = append(s.nativeParts, part)
	s.openCall = i
	if !i.hosted {
		s.calls[id] = part
	}
	s.lastKind = "function_call"
	if args, present := fc["args"]; present {
		if _, ok := asObject(args); !ok {
			return &protocol.Error{Status: 502, Code: "invalid_tool_arguments", Message: "Upstream function arguments are not an object"}
		}
		data, err := json.Marshal(args)
		if err != nil {
			return err
		}
		i.arguments.Write(data)
		if i.hosted {
			return s.closeCall()
		}
		if err := s.emit("response.function_call_arguments.delta", Object{"item_id": i.object["id"], "output_index": i.index, "delta": string(data)}); err != nil {
			return err
		}
		return s.closeCall()
	}
	return nil
}

func (s *Stream) closeCall() error {
	if s.openCall == nil {
		return nil
	}
	i := s.openCall
	var args Object
	if err := json.Unmarshal([]byte(i.arguments.String()), &args); err != nil || args == nil {
		return &protocol.Error{Status: 502, Code: "invalid_tool_arguments", Message: "Upstream completed a function call with malformed JSON arguments"}
	}
	fc, _ := asObject(s.nativeParts[i.nativeIndex]["functionCall"])
	fc["args"] = args
	delete(fc, "partialArgs")
	delete(fc, "willContinue")
	if i.hosted {
		s.searchCalls = append(s.searchCalls, fc)
		s.openCall = nil
		return nil
	}
	i.object["arguments"] = i.arguments.String()
	i.callClosed = true
	s.openCall = nil
	return s.emit("response.function_call_arguments.done", Object{"item_id": i.object["id"], "output_index": i.index, "arguments": i.arguments.String()})
}

func (s *Stream) normalizeNativeHistory() {
	// The native agent collects one master message before rebuilding history.
	// Its replay has concatenated thought text, concatenated visible text, then
	// calls, even when the upstream SSE interleaved those parts. Keep downstream
	// Responses events in arrival order; only the native replay is normalized.
	var thought, text strings.Builder
	var calls []Object
	for _, part := range s.nativeParts {
		if _, ok := part["functionCall"]; ok {
			calls = append(calls, part)
		} else if truth(part["thought"]) {
			thought.WriteString(str(part["text"]))
		} else {
			text.WriteString(str(part["text"]))
		}
	}
	parts := make([]Object, 0, 2+len(calls))
	if thought.Len() > 0 {
		parts = append(parts, Object{"text": thought.String(), "thought": true})
	}
	if text.Len() > 0 {
		parts = append(parts, Object{"text": text.String()})
	}
	s.nativeParts = append(parts, calls...)
}

func (s *Stream) applyPendingSignatures() {
	if len(s.pendingSignature) == 0 {
		return
	}
	sig := base64.StdEncoding.EncodeToString(s.pendingSignature)
	s.pendingSignature = nil
	index := -1
	for i, part := range s.nativeParts {
		if !truth(part["thought"]) {
			if _, call := part["functionCall"]; !call {
				index = i
				break
			}
		}
	}
	if index < 0 {
		for i, part := range s.nativeParts {
			if _, ok := part["functionCall"]; ok {
				index = i
				break
			}
		}
	}
	if index < 0 && len(s.nativeParts) > 0 {
		index = 0
	}
	if index < 0 {
		s.nativeParts = append(s.nativeParts, Object{"thoughtSignature": sig})
		return
	}
	if str(s.nativeParts[index]["thoughtSignature"]) == "" {
		s.nativeParts[index]["thoughtSignature"] = sig
	}
}

func (s *Stream) Finish(usage *protocol.Usage) (Object, error) {
	if s.finished {
		return s.snapshot(), nil
	}
	if err := s.Start(); err != nil {
		return nil, err
	}
	if usage != nil {
		copy := *usage
		s.usage = &copy
	}
	if err := s.closeCall(); err != nil {
		return nil, err
	}
	if err := s.closeText(); err != nil {
		return nil, err
	}
	if s.webSearch != nil {
		if action := s.groundingAction(); action != nil {
			s.webSearch.object["action"] = action
		}
		if err := s.emit("response.web_search_call.completed", Object{"item_id": s.webSearch.object["id"], "output_index": s.webSearch.index}); err != nil {
			return nil, err
		}
	}
	s.normalizeNativeHistory()
	s.applyPendingSignatures()
	status := "completed"
	incomplete := ""
	// wire.ParseChunk resolves known enum numbers with the route's own
	// descriptor. CCPA and AICode assign different numbers from 10 onward;
	// numeric strings left here are unknown values, not interchangeable enums.
	switch s.finishReason {
	case "", "STOP":
	case "MAX_TOKENS":
		status = "incomplete"
		incomplete = "max_output_tokens"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "MODEL_ARMOR", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
		status = "incomplete"
		incomplete = "content_filter"
	case "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "TOO_MANY_TOOL_CALLS":
		return nil, &protocol.Error{Status: 502, Code: "upstream_tool_error", Message: "Upstream rejected or malformed a tool call"}
	case "CONTINUATION":
		return nil, &protocol.Error{Status: 502, Code: "continuation_exhausted", Message: "Native continuation ended before a final result"}
	default:
		return nil, &protocol.Error{Status: 502, Code: "upstream_finish_reason", Message: fmt.Sprintf("Upstream ended without a successful result (finish reason %s)", s.finishReason)}
	}
	// Even an unsigned text/function result has a native turn boundary. Preserve
	// it for store:false/full-transcript clients without inventing thought text.
	if s.opts.Codec != nil && (len(s.nativeParts) > 0 || len(s.nativeHistory) > 0) {
		if err := s.ensureReasoning(); err != nil {
			return nil, err
		}
	}
	if s.reasoning != nil {
		i := s.reasoning
		if i.contentAdded {
			part := Object{"type": "summary_text", "text": i.text.String()}
			i.object["summary"] = []Object{part}
			if err := s.emit("response.reasoning_summary_text.done", Object{"item_id": i.object["id"], "output_index": i.index, "summary_index": 0, "text": i.text.String()}); err != nil {
				return nil, err
			}
			if err := s.emit("response.reasoning_summary_part.done", Object{"item_id": i.object["id"], "output_index": i.index, "summary_index": 0, "part": part}); err != nil {
				return nil, err
			}
		}
		if s.opts.Codec != nil {
			capsule := Capsule{Version: 1, TurnID: s.opts.ID, Model: s.opts.Model, Contents: s.NativeOutput(), ItemContentHashes: map[string]string{}}
			for _, item := range s.items {
				capsule.ItemIDs = append(capsule.ItemIDs, str(item.object["id"]))
				if hash, err := semanticItemHash(item.object); err != nil {
					return nil, err
				} else if hash != "" {
					capsule.ItemContentHashes[str(item.object["id"])] = hash
				}
				if callID := str(item.object["call_id"]); callID != "" {
					capsule.CallIDs = append(capsule.CallIDs, callID)
				}
			}
			enc, err := s.opts.Codec.Encode(capsule)
			if err != nil {
				return nil, fmt.Errorf("encode reasoning state: %w", err)
			}
			i.object["encrypted_content"] = enc
		} else if s.hasSignature {
			return nil, errors.New("Cannot preserve native signatures without a reasoning state codec")
		}
	}
	for _, i := range s.items {
		i.object["status"] = status
		i.done = true
		if err := s.emit("response.output_item.done", Object{"output_index": i.index, "item": protocol.Clone(i.object)}); err != nil {
			return nil, err
		}
	}
	s.response["status"] = status
	s.response["completed_at"] = time.Now().Unix()
	if incomplete != "" {
		s.response["incomplete_details"] = Object{"reason": incomplete}
	}
	s.setUsage()
	s.finished = true
	if err := s.emit("response."+status, Object{"response": s.snapshot()}); err != nil {
		return nil, err
	}
	return s.snapshot(), nil
}

func (s *Stream) Fail(cause error) (Object, error) {
	if s.finished {
		return s.snapshot(), nil
	}
	if err := s.Start(); err != nil {
		return nil, err
	}
	code := "upstream_error"
	message := "Upstream inference failed"
	var pe *protocol.Error
	if errors.As(cause, &pe) {
		if pe.Code != "" {
			code = pe.Code
		}
		message = pe.Message
	} else if errors.Is(cause, context.DeadlineExceeded) {
		code = "upstream_timeout"
		message = "Upstream request timed out."
	} else if cause != nil {
		message = cause.Error()
	}
	for _, i := range s.items {
		if i.object["type"] == "message" && i.contentAdded {
			i.object["content"] = []Object{{"type": "output_text", "text": i.text.String(), "annotations": []any{}, "logprobs": []any{}}}
		}
		if i.object["type"] == "reasoning" && i.contentAdded {
			i.object["summary"] = []Object{{"type": "summary_text", "text": i.text.String()}}
		}
		i.object["status"] = "incomplete"
	}
	s.response["status"] = "failed"
	s.response["error"] = Object{"code": code, "message": message}
	s.setUsage()
	s.finished = true
	if err := s.emit("response.failed", Object{"response": s.snapshot()}); err != nil {
		return nil, err
	}
	return s.snapshot(), nil
}

func (s *Stream) setUsage() {
	if s.usage == nil {
		return
	}
	u := *s.usage
	if u.InputTokens < 0 {
		u.InputTokens = 0
	}
	if u.CachedTokens < 0 {
		u.CachedTokens = 0
	}
	if u.CachedTokens > u.InputTokens {
		u.CachedTokens = u.InputTokens
	}
	if u.OutputTokens < 0 {
		u.OutputTokens = 0
	}
	if u.ReasoningTokens < 0 {
		u.ReasoningTokens = 0
	}
	if u.ReasoningTokens > u.OutputTokens {
		u.ReasoningTokens = u.OutputTokens
	}
	s.response["usage"] = Object{"input_tokens": u.InputTokens, "input_tokens_details": Object{"cached_tokens": u.CachedTokens}, "output_tokens": u.OutputTokens, "output_tokens_details": Object{"reasoning_tokens": u.ReasoningTokens}, "total_tokens": u.InputTokens + u.OutputTokens}
}

func (s *Stream) snapshot() Object {
	response := protocol.Clone(s.response)
	output := make([]Object, 0, len(s.items))
	for _, item := range s.items {
		output = append(output, protocol.Clone(item.object))
	}
	response["output"] = output
	return response
}

func (s *Stream) Response() Object { return s.snapshot() }
func (s *Stream) NativeOutput() []Object {
	out := make([]Object, 0, len(s.nativeHistory)+1)
	out = append(out, s.nativeHistory...)
	if len(s.nativeParts) != 0 {
		out = append(out, Object{"role": "model", "parts": s.nativeParts})
	}
	return protocol.Clone(out)
}
func (s *Stream) Calls() map[string]Object { return protocol.Clone(s.calls) }

func newID(prefix string) string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		panic("crypto/rand unavailable")
	}
	return prefix + hex.EncodeToString(bytes[:])
}

// Unlike the gateway's Responses item IDs, a missing native functionCall ID is
// filled with an RFC 4122 UUID v4 by both audited CLI inference routes.
func newNativeCallID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		panic("crypto/rand unavailable")
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:])
}
