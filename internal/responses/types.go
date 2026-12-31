// Package responses translates the OpenAI Responses wire format without running
// tools. Tool execution and subagent orchestration remain with the calling agent.
package responses

import (
	"fmt"
	"iter"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type Object = protocol.Object

// Request contains the Responses fields implemented by the converter or gateway.
// Other optional fields are deliberately absent: encoding/json discards them
// without imposing types on options that this gateway does not implement.
type Request struct {
	Model              string            `json:"model"`
	Input              any               `json:"input,omitempty"`
	Instructions       string            `json:"instructions,omitempty"`
	PreviousResponseID string            `json:"previous_response_id,omitempty"`
	Stream             bool              `json:"stream,omitempty"`
	Store              *bool             `json:"store,omitempty"`
	Background         bool              `json:"background,omitempty"`
	Metadata           map[string]string `json:"metadata,omitempty"`
	Tools              []Object          `json:"tools,omitempty"`
	ToolChoice         any               `json:"tool_choice,omitempty"`
	Reasoning          Object            `json:"reasoning,omitempty"`
	Text               Object            `json:"text,omitempty"`
	MaxOutputTokens    *int              `json:"max_output_tokens,omitempty"`
	Temperature        *float64          `json:"temperature,omitempty"`
	TopP               *float64          `json:"top_p,omitempty"`
	PromptCacheKey     string            `json:"prompt_cache_key,omitempty"`
	User               string            `json:"user,omitempty"`
	SafetyIdentifier   string            `json:"safety_identifier,omitempty"`
}

// InstructionTexts yields only explicit caller instructions. It does not resolve
// stored history, interpret tools or treat plain input as a system message.
func (r Request) InstructionTexts() iter.Seq[string] {
	return func(yield func(string) bool) {
		if r.Instructions != "" && !yield(r.Instructions) {
			return
		}
		items, _ := objects(r.Input)
		for _, item := range items {
			if kind := str(item["type"]); kind != "" && kind != "message" {
				continue
			}
			if role := str(item["role"]); role != "system" && role != "developer" {
				continue
			}
			if text, ok := item["content"].(string); ok {
				if !yield(text) {
					return
				}
				continue
			}
			parts, _ := objects(item["content"])
			for _, part := range parts {
				switch str(part["type"]) {
				case "input_text", "output_text", "text":
					if !yield(str(part["text"])) {
						return
					}
				}
			}
		}
	}
}

// responseOptions prevents ignored options from being echoed as effective
// controls. Conversion independently selects the fields it maps to native
// requests. Only option envelopes are filtered; schemas and user data stay whole.
func (r Request) responseOptions() Request {
	r.Reasoning = optionFields(r.Reasoning, "effort")
	r.Text = optionFields(r.Text, "format")
	if format, ok := asObject(r.Text["format"]); ok {
		// name and description are response schema metadata, not native controls.
		if format = optionFields(format, "type", "name", "description", "schema"); len(format) > 0 {
			r.Text["format"] = format
		} else {
			r.Text = nil
		}
	} else if r.Text["format"] == nil {
		r.Text = nil
	}
	if r.Tools != nil {
		tools := make([]Object, len(r.Tools))
		for i, tool := range r.Tools {
			tools[i] = optionFields(tool, "type", "name", "description", "parameters")
		}
		r.Tools = tools
	}
	if choice, ok := asObject(r.ToolChoice); ok {
		r.ToolChoice = optionFields(choice, "type", "name")
	}
	return r
}

func optionFields(source Object, keys ...string) Object {
	var out Object
	for _, key := range keys {
		if value, ok := source[key]; ok {
			if out == nil {
				out = Object{}
			}
			out[key] = value
		}
	}
	return out
}

// Capsule is authenticated and encrypted by the gateway's account-bound Codec.
// It carries exact native assistant contents, including opaque Google signatures.
// ItemIDs/CallIDs identify the visible Responses items represented by Contents;
// replaying the capsule and those items must not duplicate the assistant turn.
type Capsule struct {
	Version           int               `json:"version"`
	TurnID            string            `json:"turn_id,omitempty"`
	Model             string            `json:"model"`
	Contents          []Object          `json:"contents"`
	ItemIDs           []string          `json:"item_ids"`
	CallIDs           []string          `json:"call_ids,omitempty"`
	ItemContentHashes map[string]string `json:"item_content_hashes,omitempty"`
}

type Codec interface {
	Encode(Capsule) (string, error)
	Decode(string) (Capsule, error)
}

// PromptBridgeOptions explicitly selects a different upstream prompt layout.
// SystemParts is the trusted base prompt. Caller instructions are placed in one
// leading user message instead of retaining the upstream system role.
// It does not alter the client's tools, execution capabilities or signed turns.
type PromptBridgeOptions struct {
	SystemParts []Object
	Binding     string
	// RewriteInstructions receives a deep copy of all caller text parts in order,
	// after validation. A nil callback preserves them exactly. Its result must
	// contain only text parts; an empty result omits the prefix. Stored persistent
	// instructions remain original, and requests without instructions skip it.
	RewriteInstructions func([]Object) []Object
}

// PromptBridgePrefix identifies exactly one leading user message created by
// this gateway. This metadata must come from authenticated server-side state,
// never a marker found in user text or a caller-supplied metadata field.
type PromptBridgePrefix struct {
	Binding string `json:"binding"`
	SHA256  string `json:"sha256"`
}

// NativeTurn is a complete server-recorded assistant turn and its Responses
// projection. The resolver must enforce account, native model and prompt-profile
// scope before returning it. Items includes all output items, not only the one
// used for lookup; conversion must never restore omitted visible output.
type NativeTurn struct {
	ID       string
	Contents []Object
	Items    []Object
}

type ConvertOptions struct {
	Model   protocol.Model
	History []Object
	// OfferWebSearch lets function-only harnesses use the account's hosted search.
	OfferWebSearch bool
	// SystemParts persists only system/developer messages supplied in input.
	// Request.Instructions is deliberately not carried into subsequent turns.
	SystemParts []Object
	Codec       Codec
	// A nil PromptBridge preserves the ordinary Responses conversion exactly.
	PromptBridge *PromptBridgeOptions
	// PromptBridgeHistory describes only the prefix of History. Do not populate
	// it merely because a stateless replay contains a reasoning capsule.
	PromptBridgeHistory *PromptBridgePrefix
	// ResolveItem resolves a Responses item_reference to its original item.
	ResolveItem func(string) (Object, bool)
	// ResolveCall resolves a call_id to a native PART including functionCall and
	// thoughtSignature. Always restore the entire part, never just its signature.
	ResolveCall func(string) (Object, bool)
	// ResolveTurn finds the complete native assistant turn behind an output item.
	ResolveTurn func(string) (NativeTurn, bool)
}

type Converted struct {
	Native             *protocol.GenerateRequest
	Input              []Object
	SystemParts        []Object
	PromptBridgePrefix *PromptBridgePrefix
}

type Error struct{ Param, Code, Message string }

func (e *Error) Error() string { return e.Message }
func invalid(param, format string, args ...any) error {
	return &Error{Param: param, Code: "invalid_request_error", Message: fmt.Sprintf(format, args...)}
}
func unsupported(param, format string, args ...any) error {
	return &Error{Param: param, Code: "unsupported_parameter", Message: fmt.Sprintf(format, args...)}
}

func asObject(v any) (Object, bool) { o, ok := v.(map[string]any); return o, ok }
func str(v any) string              { s, _ := v.(string); return s }
func truth(v any) bool              { b, _ := v.(bool); return b }
func objects(v any) ([]Object, bool) {
	switch list := v.(type) {
	case []Object:
		return list, true
	case []any:
		out := make([]Object, 0, len(list))
		for _, v := range list {
			o, ok := asObject(v)
			if !ok {
				return nil, false
			}
			out = append(out, o)
		}
		return out, true
	default:
		return nil, false
	}
}
