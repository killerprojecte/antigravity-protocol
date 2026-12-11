// Package responses translates the OpenAI Responses wire format without running
// tools. Tool execution and subagent orchestration remain with the calling agent.
package responses

import (
	"encoding/json"
	"fmt"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type Object = protocol.Object

// Request covers the Responses fields used by OpenCode, Pi and the OpenAI SDK.
// Unknown fields are retained so effect-bearing unsupported options can fail
// explicitly instead of silently changing a caller's request.
type Request struct {
	Model                string                     `json:"model"`
	Input                any                        `json:"input,omitempty"`
	Instructions         string                     `json:"instructions,omitempty"`
	PreviousResponseID   string                     `json:"previous_response_id,omitempty"`
	Conversation         any                        `json:"conversation,omitempty"`
	Stream               bool                       `json:"stream,omitempty"`
	Store                *bool                      `json:"store,omitempty"`
	Background           bool                       `json:"background,omitempty"`
	Metadata             map[string]string          `json:"metadata,omitempty"`
	Include              []string                   `json:"include,omitempty"`
	Tools                []Object                   `json:"tools,omitempty"`
	ToolChoice           any                        `json:"tool_choice,omitempty"`
	ParallelToolCalls    *bool                      `json:"parallel_tool_calls,omitempty"`
	Reasoning            Object                     `json:"reasoning,omitempty"`
	Text                 Object                     `json:"text,omitempty"`
	MaxOutputTokens      *int                       `json:"max_output_tokens,omitempty"`
	Temperature          *float64                   `json:"temperature,omitempty"`
	TopP                 *float64                   `json:"top_p,omitempty"`
	Truncation           string                     `json:"truncation,omitempty"`
	PromptCacheKey       string                     `json:"prompt_cache_key,omitempty"`
	PromptCacheRetention string                     `json:"prompt_cache_retention,omitempty"`
	ServiceTier          string                     `json:"service_tier,omitempty"`
	User                 string                     `json:"user,omitempty"`
	SafetyIdentifier     string                     `json:"safety_identifier,omitempty"`
	StreamOptions        Object                     `json:"stream_options,omitempty"`
	Extra                map[string]json.RawMessage `json:"-"`
}

func (r *Request) UnmarshalJSON(data []byte) error {
	type plain Request
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	known := []string{"model", "input", "instructions", "previous_response_id", "conversation", "stream", "store", "background", "metadata", "include", "tools", "tool_choice", "parallel_tool_calls", "reasoning", "text", "max_output_tokens", "temperature", "top_p", "truncation", "prompt_cache_key", "prompt_cache_retention", "service_tier", "user", "safety_identifier", "stream_options"}
	for _, key := range known {
		delete(all, key)
	}
	p.Extra = all
	*r = Request(p)
	return nil
}

// Capsule is authenticated and encrypted by the gateway's account-bound Codec.
// It carries exact native assistant contents, including opaque Google signatures.
// ItemIDs/CallIDs identify the visible Responses items represented by Contents;
// replaying the capsule and those items must not duplicate the assistant turn.
type Capsule struct {
	Version           int               `json:"version"`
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
// SystemParts is the trusted base prompt. Caller instructions are preserved in
// one leading user message instead of retaining the upstream system role.
// It does not alter the client's tools, execution capabilities or signed turns.
type PromptBridgeOptions struct {
	SystemParts []Object
	Binding     string
}

// PromptBridgePrefix identifies exactly one leading user message created by
// this gateway. This metadata must come from authenticated server-side state,
// never a marker found in user text or a caller-supplied metadata field.
type PromptBridgePrefix struct {
	Binding string `json:"binding"`
	SHA256  string `json:"sha256"`
}

type ConvertOptions struct {
	Model   protocol.Model
	History []Object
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
	// thoughtSignature. It is only reused after its name and arguments match.
	ResolveCall func(string) (Object, bool)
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
