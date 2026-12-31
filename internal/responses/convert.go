package responses

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"net/url"
	"path"
	"strings"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func Convert(req Request, opts ConvertOptions) (*Converted, error) {
	if err := validate(req); err != nil {
		return nil, err
	}
	items, err := normalizeInput(req.Input)
	if err != nil {
		return nil, err
	}
	for i, item := range items {
		if str(item["type"]) == "item_reference" {
			id := str(item["id"])
			if id == "" || opts.ResolveItem == nil {
				return nil, invalid(fmt.Sprintf("input[%d]", i), "Input item reference is unavailable")
			}
			resolved, ok := opts.ResolveItem(id)
			if !ok {
				return nil, invalid(fmt.Sprintf("input[%d].id", i), "Input item reference %q was not found", id)
			}
			if str(resolved["type"]) == "item_reference" {
				return nil, invalid("input", "Recursive item references are not supported")
			}
			items[i] = protocol.Clone(resolved)
		}
	}
	contents, err := promptBridgeContents(opts)
	if err != nil {
		return nil, err
	}
	// Existing native contents and restored turns are complete snapshots. New
	// unsigned assistant parts must never be appended to one of those turns.
	sealedContents := len(contents)
	calls := map[string]Object{}
	indexCalls(contents, calls)
	// Decode first so repeated visible items are skipped even when a caller has
	// reordered the reasoning item relative to its accompanying function calls.
	capsules := map[int]Capsule{}
	capsuleNativeCalls := map[string]Object{}
	skipItems := map[string]bool{}
	skipCalls := map[string]bool{}
	itemHashes := map[string]string{}
	for i, item := range items {
		if str(item["type"]) != "reasoning" {
			if str(item["encrypted_content"]) != "" {
				return nil, invalid(fmt.Sprintf("input[%d].encrypted_content", i), "Encrypted native state must be carried by a reasoning item")
			}
			continue
		}
		enc := str(item["encrypted_content"])
		if enc == "" {
			continue
		}
		if opts.Codec == nil {
			return nil, invalid(fmt.Sprintf("input[%d].encrypted_content", i), "Reasoning state cannot be decoded by this gateway")
		}
		capsule, err := opts.Codec.Decode(enc)
		if err != nil {
			return nil, invalid(fmt.Sprintf("input[%d].encrypted_content", i), "Invalid or expired reasoning state")
		}
		if capsule.Version != 1 {
			return nil, invalid("input", "Unsupported reasoning state version")
		}
		if capsule.Model != opts.Model.ID {
			// Cross-model replay cannot reuse another model's encrypted native
			// signatures. Drop the capsule and let visible messages and unsigned
			// tool items in the transcript continue normally.
			continue
		}
		capsules[i] = capsule
		indexCalls(capsule.Contents, capsuleNativeCalls)
		for _, id := range capsule.ItemIDs {
			skipItems[id] = true
		}
		for _, id := range capsule.CallIDs {
			skipCalls[id] = true
		}
		for id, hash := range capsule.ItemContentHashes {
			itemHashes[id] = hash
		}
	}
	if err := validateCapsuleBoundaries(items, capsules); err != nil {
		return nil, err
	}
	pairs := indexCallReplays(items)
	replay, err := prepareNativeTurnReplay(items, opts.ResolveTurn, skipItems, skipCalls, pairs)
	if err != nil {
		return nil, err
	}
	restoredCapsules := map[string]bool{}
	persistentSystem := protocol.Clone(opts.SystemParts)
	systemParts := []Object{}
	if req.Instructions != "" {
		systemParts = append(systemParts, Object{"text": req.Instructions})
	}
	systemParts = append(systemParts, persistentSystem...)
	for i, item := range items {
		param := fmt.Sprintf("input[%d]", i)
		kind := str(item["type"])
		if kind == "" {
			kind = "message"
		}
		if turn, ok := replay.at[i]; ok {
			contents = append(contents, protocol.Clone(turn)...)
			sealedContents = len(contents)
			indexCalls(turn, calls)
		}
		if replay.skip[i] {
			continue
		}
		if skipItems[str(item["id"])] || (kind == "function_call" && skipCalls[str(item["call_id"])]) {
			if expected := itemHashes[str(item["id"])]; expected != "" {
				actual, err := semanticItemHash(item)
				if err != nil {
					return nil, err
				}
				if actual != expected {
					return nil, invalid(param, "A visible output item paired with encrypted reasoning was modified")
				}
			}
			if kind == "function_call" {
				id := str(item["call_id"])
				part, ok := capsuleNativeCalls[id]
				if !ok {
					return nil, invalid(param, "A signed function call ID was modified")
				}
				fc, _ := asObject(part["functionCall"])
				args, err := arguments(item["arguments"], param+".arguments")
				if err != nil {
					return nil, err
				}
				if !pairs[id].matchCall(item, fc, args) {
					return nil, invalid(param, "A signed function call's name or arguments were modified")
				}
			}
			// The capsule itself must still be inserted at its position. A
			// redundant visible reasoning item is already represented by it.
			if _, hasCapsule := capsules[i]; !hasCapsule {
				continue
			}
		}
		switch kind {
		case "message":
			role := str(item["role"])
			parts, err := contentParts(item["content"], param+".content")
			if err != nil {
				return nil, err
			}
			switch role {
			case "system", "developer":
				for _, part := range parts {
					if _, ok := part["text"]; !ok {
						return nil, unsupported(param+".content", "System and developer instructions must be text")
					}
				}
				systemParts = append(systemParts, parts...)
				persistentSystem = append(persistentSystem, protocol.Clone(parts)...)
			case "user", "assistant":
				if role == "assistant" {
					role = "model"
				}
				if len(parts) > 0 {
					contents = append(contents, Object{"role": role, "parts": parts})
				}
			default:
				return nil, invalid(param+".role", "Unsupported message role %q", role)
			}
		case "reasoning":
			if capsule, ok := capsules[i]; ok {
				key := capsuleTurnKey(capsule)
				if !restoredCapsules[key] {
					contents = append(contents, protocol.Clone(capsule.Contents)...)
					sealedContents = len(contents)
					indexCalls(capsule.Contents, calls)
					restoredCapsules[key] = true
				}
				continue
			}
			// Visible summaries are not signed reasoning. Preserve their text as
			// thought parts, but never synthesize Google's signature sentinel.
			var parts []Object
			for _, key := range []string{"summary", "content"} {
				if list, ok := objects(item[key]); ok {
					for _, p := range list {
						if text := str(p["text"]); text != "" {
							parts = append(parts, Object{"text": text, "thought": true})
						}
					}
				}
			}
			if len(parts) > 0 {
				appendAssistant(&contents, sealedContents, parts...)
			}
		case "function_call":
			id, name := str(item["call_id"]), str(item["name"])
			if id == "" || name == "" {
				return nil, invalid(param, "A function_call requires call_id and name")
			}
			args, err := arguments(item["arguments"], param+".arguments")
			if err != nil {
				return nil, err
			}
			part := Object{"functionCall": Object{"id": id, "name": name, "args": args}}
			if opts.ResolveCall != nil {
				if old, ok := opts.ResolveCall(id); ok {
					fc, _ := asObject(old["functionCall"])
					pair := pairs[id]
					if str(old["thoughtSignature"]) == "" {
						pair = nil // Unsigned calls can use client arguments directly.
					}
					if pair.matchCall(item, fc, args) {
						part = protocol.Clone(old)
					} else if str(old["thoughtSignature"]) != "" {
						return nil, invalid(param, "Signed function call %q was modified; its original arguments and name must be retained", id)
					}
				}
			}
			calls[id] = part
			appendAssistant(&contents, sealedContents, part)
		case "function_call_output":
			id := str(item["call_id"])
			if id == "" {
				return nil, invalid(param+".call_id", "A function_call_output requires call_id")
			}
			part, ok := calls[id]
			if !ok {
				return nil, invalid(param+".call_id", "No matching function call for %q; return the function_call item or previous_response_id", id)
			}
			fc, _ := asObject(part["functionCall"])
			name := str(fc["name"])
			if name == "" {
				return nil, invalid(param, "Function call %q has no name", id)
			}
			response, media, err := toolOutput(item["output"], param+".output")
			if err != nil {
				return nil, err
			}
			if pair := pairs[id]; pair != nil && pair.clientArgs != nil {
				response["client_arguments"] = pair.clientArgs
			}
			fr := Object{"id": id, "name": name, "response": response}
			if len(media) > 0 {
				fr["parts"] = media
			}
			// This is intentionally model, matching original CLI 1.5.28.
			contents = append(contents, Object{"role": "model", "parts": []Object{{"functionResponse": fr}}})
		case "web_search_call":
			// Hosted googleSearch/web_search execution is server-side; ignore
			// echoed web_search_call items on subsequent turns so multi-turn
			// transcripts continue cleanly.
			continue
		default:
			return nil, unsupported(param+".type", "Input item type %q is not implemented; use client-executed function tools", kind)
		}
	}
	if len(contents) == 0 {
		return nil, invalid("input", "Input must contain at least one user message, tool result, or prior conversation item")
	}
	autoChoice := req.ToolChoice == nil || req.ToolChoice == "" || req.ToolChoice == "auto"
	tools, searchName, err := convertTools(req.Tools, opts.OfferWebSearch && autoChoice)
	if err != nil {
		return nil, err
	}
	toolConfig, err := convertToolChoice(req.ToolChoice, req.Tools)
	if err != nil {
		return nil, err
	}
	generation, err := generationConfig(req, opts.Model)
	if err != nil {
		return nil, err
	}
	native := &protocol.GenerateRequest{Model: opts.Model, Contents: contents, Tools: tools, HostedSearchName: searchName, ToolConfig: toolConfig, GenerationConfig: generation, RequestType: "agent"}
	if len(systemParts) > 0 {
		native.SystemInstruction = Object{"role": "user", "parts": systemParts}
	}
	converted := &Converted{Native: native, Input: items, SystemParts: persistentSystem}
	if opts.PromptBridge != nil {
		native.SystemInstruction = Object{"role": "user", "parts": protocol.Clone(opts.PromptBridge.SystemParts)}
		if len(systemParts) > 0 {
			if err := promptBridgeTextParts(systemParts, "instructions"); err != nil {
				return nil, err
			}
			instructions := protocol.Clone(systemParts)
			if opts.PromptBridge.RewriteInstructions != nil {
				instructions = opts.PromptBridge.RewriteInstructions(instructions)
				if err := promptBridgeTextParts(instructions, "instructions"); err != nil {
					return nil, err
				}
			}
			if len(instructions) > 0 {
				parts := []Object{{"text": promptBridgeStart}}
				parts = append(parts, protocol.Clone(instructions)...)
				parts = append(parts, Object{"text": promptBridgeEnd})
				prefix := Object{"role": "user", "parts": parts}
				hash, err := promptBridgeHash(prefix)
				if err != nil {
					return nil, err
				}
				native.Contents = append([]Object{prefix}, native.Contents...)
				converted.PromptBridgePrefix = &PromptBridgePrefix{Binding: opts.PromptBridge.Binding, SHA256: hash}
			}
		}
	}
	return converted, nil
}

const (
	promptBridgeStart = "<OPERATING_INSTRUCTIONS>\n"
	promptBridgeEnd   = "\n</OPERATING_INSTRUCTIONS>"
)

func promptBridgeTextParts(parts []Object, param string) error {
	for i, part := range parts {
		if _, ok := part["text"].(string); !ok || len(part) != 1 {
			return invalid(param, "Prompt bridge part %d must contain only text; tool results and signed parts cannot become caller instructions", i)
		}
	}
	return nil
}

func promptBridgeHash(content Object) (string, error) {
	data, err := json.Marshal(content)
	if err != nil {
		return "", invalid("previous_response_id", "Prompt bridge history cannot be encoded")
	}
	digest := sha256.Sum256(data)
	return fmt.Sprintf("%x", digest), nil
}

func promptBridgeContents(opts ConvertOptions) ([]Object, error) {
	contents := protocol.Clone(opts.History)
	if contents == nil {
		contents = []Object{}
	}
	if opts.PromptBridge == nil {
		return contents, nil
	}
	if opts.PromptBridge.Binding == "" || len(opts.PromptBridge.SystemParts) == 0 {
		return nil, invalid("prompt_bridge", "Prompt bridge requires a nonempty binding and a base system prompt")
	}
	if err := promptBridgeTextParts(opts.PromptBridge.SystemParts, "prompt_bridge"); err != nil {
		return nil, err
	}
	prior := opts.PromptBridgeHistory
	if prior == nil {
		// A user may quote the same textual marker. Without trusted metadata it
		// remains ordinary history and must never be stripped heuristically.
		return contents, nil
	}
	if prior.Binding == "" || prior.Binding != opts.PromptBridge.Binding || len(prior.SHA256) != 64 {
		return nil, invalid("previous_response_id", "Prompt bridge history belongs to another profile or has no valid prefix identity; start a new conversation")
	}
	if len(contents) == 0 || str(contents[0]["role"]) != "user" || len(contents[0]) != 2 {
		return nil, invalid("previous_response_id", "Prompt bridge history has no matching gateway-created user prefix")
	}
	parts, ok := objects(contents[0]["parts"])
	if !ok || len(parts) < 3 || str(parts[0]["text"]) != promptBridgeStart || str(parts[len(parts)-1]["text"]) != promptBridgeEnd {
		return nil, invalid("previous_response_id", "Prompt bridge history has an unknown prefix format")
	}
	if err := promptBridgeTextParts(parts, "previous_response_id"); err != nil {
		return nil, err
	}
	hash, err := promptBridgeHash(contents[0])
	if err != nil {
		return nil, err
	}
	if hash != prior.SHA256 {
		return nil, invalid("previous_response_id", "Prompt bridge history prefix differs from its authenticated metadata")
	}
	return contents[1:], nil
}

func validate(req Request) error {
	if req.Model == "" {
		return invalid("model", "model is required")
	}
	if len(req.Metadata) > 16 {
		return invalid("metadata", "metadata allows at most 16 entries")
	}
	for k, v := range req.Metadata {
		if len(k) > 64 || len(v) > 512 {
			return invalid("metadata", "metadata keys and values exceed their size limits")
		}
	}
	return nil
}

func normalizeInput(input any) ([]Object, error) {
	if input == nil {
		return []Object{}, nil
	}
	if s, ok := input.(string); ok {
		return []Object{{"role": "user", "type": "message", "content": []Object{{"type": "input_text", "text": s}}}}, nil
	}
	if raw, ok := input.(json.RawMessage); ok {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, invalid("input", "input contains invalid JSON")
		}
		return normalizeInput(value)
	}
	if list, ok := objects(input); ok {
		return protocol.Clone(list), nil
	}
	return nil, invalid("input", "input must be a string or an array of Responses items")
}

func indexCalls(contents []Object, dst map[string]Object) {
	for _, content := range contents {
		parts, _ := objects(content["parts"])
		for _, part := range parts {
			if fc, ok := asObject(part["functionCall"]); ok {
				if id := str(fc["id"]); id != "" {
					dst[id] = protocol.Clone(part)
				}
			}
			// A restored hosted call already has its result. Only outstanding
			// calls can receive a new function_call_output from the client.
			if result, ok := asObject(part["functionResponse"]); ok {
				delete(dst, str(result["id"]))
			}
		}
	}
}

func appendAssistant(contents *[]Object, sealedContents int, parts ...Object) {
	if len(*contents) > sealedContents {
		last := (*contents)[len(*contents)-1]
		if str(last["role"]) == "model" {
			existing, _ := objects(last["parts"])
			hasResponse := false
			for _, p := range existing {
				if _, ok := p["functionResponse"]; ok {
					hasResponse = true
					break
				}
			}
			if !hasResponse {
				last["parts"] = append(existing, parts...)
				return
			}
		}
	}
	*contents = append(*contents, Object{"role": "model", "parts": parts})
}

func arguments(input any, param string) (Object, error) {
	s, ok := input.(string)
	if !ok {
		return nil, invalid(param, "Function arguments must be a JSON object encoded as a string")
	}
	var args Object
	if err := json.Unmarshal([]byte(s), &args); err != nil || args == nil {
		return nil, invalid(param, "Function arguments must contain a valid JSON object")
	}
	return args, nil
}

func contentParts(content any, param string) ([]Object, error) {
	if s, ok := content.(string); ok {
		return []Object{{"text": s}}, nil
	}
	list, ok := objects(content)
	if !ok {
		return nil, invalid(param, "Message content must be a string or an array of content parts")
	}
	parts := make([]Object, 0, len(list))
	for i, p := range list {
		position := fmt.Sprintf("%s[%d]", param, i)
		switch str(p["type"]) {
		case "input_text", "output_text", "text":
			s, ok := p["text"].(string)
			if !ok {
				return nil, invalid(position+".text", "Text content must be a string")
			}
			parts = append(parts, Object{"text": s})
		case "refusal":
			parts = append(parts, Object{"text": str(p["refusal"])})
		case "input_image":
			if str(p["file_id"]) != "" {
				return nil, unsupported(position+".file_id", "OpenAI file IDs are not valid Antigravity media references; send image_url or a data URL")
			}
			part, err := mediaPart(str(p["image_url"]), "", true, position+".image_url")
			if err != nil {
				return nil, err
			}
			switch detail := str(p["detail"]); detail {
			case "", "auto":
			case "low":
				part["mediaResolution"] = Object{"level": "MEDIA_RESOLUTION_LOW"}
			case "high":
				part["mediaResolution"] = Object{"level": "MEDIA_RESOLUTION_HIGH"}
			case "original":
				part["mediaResolution"] = Object{"level": "MEDIA_RESOLUTION_ULTRA_HIGH"}
			default:
				return nil, invalid(position+".detail", "Unknown image detail %q", detail)
			}
			parts = append(parts, part)
		case "input_file":
			if str(p["file_id"]) != "" {
				return nil, unsupported(position+".file_id", "OpenAI file IDs are not shared with Antigravity; send file_data or file_url")
			}
			reference := str(p["file_data"])
			if reference == "" {
				reference = str(p["file_url"])
			}
			kind := mime.TypeByExtension(strings.ToLower(path.Ext(str(p["filename"]))))
			if kind == "" {
				kind = "application/octet-stream"
			}
			if reference != "" && !strings.HasPrefix(reference, "data:") && !strings.Contains(reference, "://") {
				reference = "data:" + kind + ";base64," + reference
			}
			part, err := mediaPart(reference, kind, false, position)
			if err != nil {
				return nil, err
			}
			parts = append(parts, part)
		case "input_audio":
			audio, ok := asObject(p["input_audio"])
			if !ok {
				return nil, invalid(position, "input_audio must be an object")
			}
			format := str(audio["format"])
			kind := "audio/" + format
			if format == "mp3" {
				kind = "audio/mpeg"
			}
			if format != "mp3" && format != "wav" {
				return nil, unsupported(position, "Audio format %q is not supported", format)
			}
			part, err := mediaPart("data:"+kind+";base64,"+str(audio["data"]), kind, false, position)
			if err != nil {
				return nil, err
			}
			parts = append(parts, part)
		default:
			return nil, unsupported(position+".type", "Content type %q has no implemented native mapping", str(p["type"]))
		}
	}
	return parts, nil
}

func mediaPart(reference, defaultMIME string, image bool, param string) (Object, error) {
	if reference == "" {
		return nil, invalid(param, "Media reference is empty")
	}
	if strings.HasPrefix(reference, "data:") {
		head, data, ok := strings.Cut(strings.TrimPrefix(reference, "data:"), ",")
		if !ok || !strings.HasSuffix(head, ";base64") {
			return nil, invalid(param, "Media data URLs must use base64 encoding")
		}
		kind := strings.TrimSuffix(head, ";base64")
		mediaType, _, err := mime.ParseMediaType(kind)
		if err != nil {
			return nil, invalid(param, "Media data URL has an invalid MIME type")
		}
		decoded, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(data)
		}
		if err != nil {
			return nil, invalid(param, "Media data URL contains invalid base64")
		}
		if image && !strings.HasPrefix(mediaType, "image/") {
			return nil, invalid(param, "Image input must use an image MIME type")
		}
		return Object{"inlineData": Object{"mimeType": mediaType, "data": base64.StdEncoding.EncodeToString(decoded)}}, nil
	}
	u, err := url.Parse(reference)
	if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "gs") {
		return nil, invalid(param, "Media URLs must be HTTP(S) or gs:// URLs without credentials")
	}
	kind := defaultMIME
	if kind == "" || kind == "application/octet-stream" {
		if inferred := mime.TypeByExtension(strings.ToLower(path.Ext(u.Path))); inferred != "" {
			kind = inferred
		}
	}
	if kind == "" {
		if image {
			kind = "image/jpeg"
		} else {
			kind = "application/octet-stream"
		}
	}
	if parsed, _, err := mime.ParseMediaType(kind); err == nil {
		kind = parsed
	}
	if image && !strings.HasPrefix(kind, "image/") {
		return nil, invalid(param, "The image URL extension does not identify an image")
	}
	// No network request occurs here. The provider resolves fileData according
	// to its own URL policies, so a gateway client cannot cause local SSRF.
	return Object{"fileData": Object{"mimeType": kind, "fileUri": reference}}, nil
}

func toolOutput(output any, param string) (Object, []Object, error) {
	if text, ok := output.(string); ok {
		return Object{"output": text}, nil, nil
	}
	if output == nil {
		return nil, nil, invalid(param, "A function_call_output requires output")
	}
	parts, err := contentParts(output, param)
	if err != nil {
		return nil, nil, err
	}
	textParts := []string{}
	media := []Object{}
	for _, p := range parts {
		if text, ok := p["text"].(string); ok {
			textParts = append(textParts, text)
		} else {
			media = append(media, p)
		}
	}
	return Object{"output": strings.Join(textParts, "\n")}, media, nil
}

func convertTools(tools []Object, offerSearch bool) ([]Object, string, error) {
	if len(tools) == 0 {
		return nil, "", nil
	}
	decls := make([]Object, 0, len(tools))
	seen := map[string]bool{}
	hasGoogleSearch := false
	for i, t := range tools {
		param := fmt.Sprintf("tools[%d]", i)
		switch str(t["type"]) {
		case "function":
		case "web_search", "web_search_preview":
			hasGoogleSearch = true
			continue
		default:
			// Drop unsupported hosted tools (e.g. image_generation) rather than
			// failing the entire request.
			continue
		}
		name := str(t["name"])
		if name == "" {
			return nil, "", invalid(param+".name", "Function name is required")
		}
		if seen[name] {
			return nil, "", invalid(param+".name", "Duplicate function name %q", name)
		}
		seen[name] = true
		decl := Object{"name": name}
		if desc := str(t["description"]); desc != "" {
			decl["description"] = desc
		}
		parameters := t["parameters"]
		if parameters == nil {
			parameters = Object{"type": "object", "properties": Object{}}
		}
		parameters = normalizeJSONSchema(parameters)
		if native, ok := nativeSchema(parameters); ok {
			decl["parameters"] = native
		} else {
			decl["parametersJsonSchema"] = parameters
		}
		// Unmapped declaration options (including OpenAI strict) are ignored.
		// The actual JSON Schema constraints above are preserved in full.
		decls = append(decls, decl)
	}
	if len(decls) == 0 {
		if hasGoogleSearch {
			return []Object{{"googleSearch": Object{}}}, "", nil
		}
		return nil, "", nil
	}
	// CLI 1.6.7 declares search_web alongside local functions. Only the
	// separate search request carries googleSearch, never the agent request.
	searchName := ""
	// Never compete with a harness's own search implementation. An explicit
	// hosted tool is independent and still gets a unique name on collision.
	if offerSearch && !seen["search_web"] && !seen["web_search"] {
		hasGoogleSearch = true
	}
	if hasGoogleSearch {
		searchName = "search_web"
		for n := 2; seen[searchName]; n++ {
			searchName = fmt.Sprintf("search_web_%d", n)
		}
		decls = append(decls, searchDeclaration(searchName))
	}
	return []Object{{"functionDeclarations": decls}}, searchName, nil
}

func convertToolChoice(choice any, tools []Object) (Object, error) {
	if choice == nil || choice == "" {
		return nil, nil
	}
	mode := ""
	names := []string{}
	switch c := choice.(type) {
	case string:
		switch c {
		case "none":
			mode = "NONE"
		case "required":
			mode = "ANY"
		case "auto":
			// The original CLI omits toolConfig for ordinary agent requests,
			// including requests with tools and tool-result continuations.
			// Responses clients commonly send auto explicitly as their default.
			// Keep that equivalent to omission; do not strengthen it to
			// VALIDATED or add a route-specific empty configuration.
			return nil, nil
		default:
			return nil, unsupported("tool_choice", "Unsupported tool_choice %q", c)
		}
	case map[string]any:
		if str(c["type"]) != "function" {
			// Hosted tool_choice entries (e.g. image_generation, web_search)
			// cannot force a native function call; omit toolConfig (auto).
			return nil, nil
		}
		name := str(c["name"])
		if name == "" {
			return nil, invalid("tool_choice.name", "Tool choice function name is required")
		}
		found := false
		for _, t := range tools {
			if str(t["name"]) == name {
				found = true
				break
			}
		}
		if !found {
			return nil, invalid("tool_choice.name", "Selected function %q is not defined in tools", name)
		}
		mode = "ANY"
		names = append(names, name)
	default:
		return nil, invalid("tool_choice", "tool_choice must be a string or a function selection object")
	}
	// OpenAI clients may send a default tool_choice even when no function
	// tools are available (or after unsupported hosted tools are dropped).
	// With no function declarations, native functionCallingConfig has no effect
	// and must be omitted. Named choices were validated above and still fail
	// when the selected function is not declared.
	hasFunction := false
	for _, t := range tools {
		if str(t["type"]) == "function" {
			hasFunction = true
			break
		}
	}
	if !hasFunction {
		return nil, nil
	}
	config := Object{"mode": mode}
	if len(names) > 0 {
		config["allowedFunctionNames"] = names
	}
	return Object{"functionCallingConfig": config}, nil
}

func generationConfig(req Request, model protocol.Model) (Object, error) {
	config := Object{}
	maxTokens := model.MaxOutputTokens
	if req.MaxOutputTokens != nil {
		if *req.MaxOutputTokens <= 0 || int64(*req.MaxOutputTokens) > math.MaxInt32 {
			return nil, invalid("max_output_tokens", "max_output_tokens must be a positive int32")
		}
		maxTokens = *req.MaxOutputTokens
	}
	if maxTokens != 0 {
		config["maxOutputTokens"] = maxTokens
	}
	thinking := Object{"includeThoughts": model.SupportsThinking}
	level := model.ThinkingLevel
	budget := model.MinimumThinkingBudget
	if model.SupportsThinking {
		budget = model.ThinkingBudget
	}
	effort := ""
	if value := req.Reasoning["effort"]; value != nil {
		var ok bool
		effort, ok = value.(string)
		if !ok {
			return nil, invalid("reasoning.effort", "reasoning.effort must be a string")
		}
	}
	// Selection and scalar configuration are distinct native paths. A catalog
	// variant (including a none variant) must retain all of its own defaults.
	// Do not first apply the generic effort map and then restore only the level.
	if selectedEffort := str(model.Raw["_agpThinkingEffort"]); selectedEffort != "" {
		if effort != "" && effort != selectedEffort {
			return nil, invalid("reasoning.effort", "reasoning.effort conflicts with the selected native model variant")
		}
	} else if effort != "" {
		if model.Raw["model"] != nil {
			return nil, unsupported("reasoning.effort", "Selected native catalog model does not advertise adjustable effort")
		}
		levels := map[string]int{"minimal": 4, "low": 1, "medium": 2, "high": 3, "extra_high": 5, "max": 6, "xhigh": 7}
		if effort == "none" {
			level = 0
			budget = 0
			thinking["includeThoughts"] = false
		} else if override, ok := levels[effort]; ok {
			if !model.SupportsThinking {
				return nil, unsupported("reasoning.effort", "Selected model does not advertise thinking support")
			}
			level = override
		} else {
			return nil, invalid("reasoning.effort", "Unknown reasoning effort %q", effort)
		}
	}
	if level != 0 {
		thinking["thinkingLevel"] = level
	} else {
		thinking["thinkingBudget"] = budget
	}
	config["thinkingConfig"] = thinking
	// Native defaults omit sampling controls. Explicit client values are honored
	// as documented protocol extensions instead of inventing defaults.
	if req.Temperature != nil {
		if math.IsNaN(*req.Temperature) || *req.Temperature < 0 || *req.Temperature > 2 {
			return nil, invalid("temperature", "temperature must be between 0 and 2")
		}
		config["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		if math.IsNaN(*req.TopP) || *req.TopP < 0 || *req.TopP > 1 {
			return nil, invalid("top_p", "top_p must be between 0 and 1")
		}
		config["topP"] = *req.TopP
	}
	if format, ok := asObject(req.Text["format"]); ok {
		switch kind := str(format["type"]); kind {
		case "", "text":
		case "json_object":
			config["responseMimeType"] = "application/json"
		case "json_schema":
			schema, ok := format["schema"]
			if !ok {
				return nil, invalid("text.format.schema", "A json_schema format requires schema")
			}
			schema = normalizeJSONSchema(schema)
			config["responseMimeType"] = "application/json"
			if converted, ok := nativeSchema(schema); ok {
				config["responseSchema"] = converted
			} else {
				config["responseJsonSchema"] = schema
			}
		default:
			return nil, unsupported("text.format.type", "Unknown response text format %q", kind)
		}
	}
	return config, nil
}
