package wire

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func thinkingLevel(value any) int {
	if s, ok := value.(string); ok {
		switch strings.TrimPrefix(s, "THINKING_LEVEL_") {
		case "LOW":
			return 1
		case "MEDIUM":
			return 2
		case "HIGH":
			return 3
		case "MINIMAL":
			return 4
		case "EXTRA_HIGH":
			return 5
		case "MAX":
			return 6
		case "XHIGH":
			return 7
		}
		return 0
	}
	return int(number(value))
}

var nativeAPIProviders = map[string]int64{
	"API_PROVIDER_UNSPECIFIED":             0,
	"API_PROVIDER_INTERNAL":                1,
	"API_PROVIDER_GOOGLE_VERTEX":           3,
	"API_PROVIDER_GOOGLE_GEMINI":           24,
	"API_PROVIDER_ANTHROPIC_VERTEX":        26,
	"API_PROVIDER_GOOGLE_EVERGREEN":        30,
	"API_PROVIDER_OPENAI_VERTEX":           31,
	"API_PROVIDER_OPENAI_RESPONSES_VERTEX": 32,
}

var nativeModelProviders = map[string]int64{
	"MODEL_PROVIDER_UNSPECIFIED": 0,
	"MODEL_PROVIDER_ANTIGRAVITY": 1,
	"MODEL_PROVIDER_OPENAI":      2,
	"MODEL_PROVIDER_ANTHROPIC":   3,
	"MODEL_PROVIDER_GOOGLE":      4,
	"MODEL_PROVIDER_XAI":         5,
	"MODEL_PROVIDER_DEEPSEEK":    6,
	"MODEL_PROVIDER_GLM":         7,
	"MODEL_PROVIDER_KIMI":        8,
}

func providerNumber(value any, names map[string]int64) int64 {
	if s, ok := value.(string); ok {
		if n, ok := names[s]; ok {
			return n
		}
		if n, err := strconv.ParseInt(s, 10, 32); err == nil {
			return n
		}
		return -1
	}
	return number(value)
}

// ModelUsageLabels carries the model-family history recorded by native
// GetModelRequestCustomMetadata, rather than classifying only the current name.
// A nil previous map denotes a fresh trajectory. A non-nil map denotes a prior
// inference; the native conservative/non-Google flags default true if missing
// from that prior inference's metadata. The returned map never aliases previous.
func ModelUsageLabels(model protocol.Model, previous map[string]string) map[string]string {
	claude, conservative, nonGoogle := false, false, false
	if previous != nil {
		claude = previous["used_claude"] == "true"
		value, present := previous["used_claude_conservative"]
		conservative = !present || value == "true"
		value, present = previous["used_non_gemini_model"]
		nonGoogle = !present || value == "true"
	}
	if providerNumber(model.Raw["apiProvider"], nativeAPIProviders) == 26 {
		claude, conservative = true, true
	}
	// The native label checks modelProvider == GOOGLE, which is deliberately
	// different from IsGeminiTarget's routing predicate. Explicit/static models
	// without raw provider metadata retain the caller's IsGemini declaration.
	if model.Raw != nil {
		nonGoogle = nonGoogle || providerNumber(model.Raw["modelProvider"], nativeModelProviders) != 4
	} else {
		nonGoogle = nonGoogle || !model.IsGemini
	}
	return map[string]string{
		"used_claude":              strconv.FormatBool(claude),
		"used_claude_conservative": strconv.FormatBool(conservative),
		"used_non_gemini_model":    strconv.FormatBool(nonGoogle),
	}
}

// nativeGeminiTarget follows model_config.IsGeminiTarget in the pinned binary.
// Provider metadata takes precedence over Gemini-looking aliases. Conversely,
// unspecified/internal provider metadata can still represent a Gemini target.
func nativeGeminiTarget(id string, info protocol.Object) bool {
	for _, name := range []string{id, str(info["chatModelName"]), str(info["modelName"])} {
		name = strings.ToLower(strings.TrimSpace(name))
		leaf := name[strings.LastIndex(name, "/")+1:]
		if strings.Contains(name, "claude") || strings.HasPrefix(name, "anthropic/") || strings.Contains(name, "/anthropic/") ||
			strings.HasPrefix(name, "openai/") || strings.Contains(name, "/openai/") {
			return false
		}
		for _, prefix := range []string{"fable-", "opus-", "sonnet-", "haiku-", "gpt-", "o1-", "o3-", "o4-", "glm-", "kimi-"} {
			if strings.HasPrefix(leaf, prefix) {
				return false
			}
		}
	}
	switch providerNumber(info["modelProvider"], nativeModelProviders) {
	case 0, 1, 4:
	default:
		return false
	}
	switch providerNumber(info["apiProvider"], nativeAPIProviders) {
	case 0, 1, 3, 24, 30:
		return true
	default:
		return false
	}
}

func nativeLabels(req *protocol.GenerateRequest) map[string]string {
	labels := ModelUsageLabels(req.Model, nil)
	root := req.RootCascadeID
	if root == "" {
		root = req.ConversationID
	}
	if req.ConversationID != "" {
		labels["cascade_id"] = req.ConversationID
	}
	if root != "" {
		labels["root_cascade_id"] = root
	}
	if req.TrajectoryID != "" {
		labels["trajectory_id"] = req.TrajectoryID
		labels["request_id"] = req.TrajectoryID + "-" + strconv.FormatInt(int64(req.Invocation), 10)
	}
	index := req.Step - 1
	if index < 0 {
		index = 0
	}
	labels["last_step_index"] = strconv.FormatInt(int64(index), 10)
	labels["trajectory_source"] = "CORTEX_TRAJECTORY_SOURCE_CLI"
	if req.Model.ModelEnum != "" {
		labels["model_enum"] = req.Model.ModelEnum
	}
	if req.ParentCascadeID != "" {
		labels["parent_cascade_id"] = req.ParentCascadeID
	}
	if req.SubagentType != "" {
		labels["subagent_type"] = req.SubagentType
	}
	for k, v := range req.Labels {
		labels[k] = v
	}
	return labels
}

func nativeInner(req *protocol.GenerateRequest) protocol.Object {
	config := protocol.Clone(req.GenerationConfig)
	if config == nil {
		config = protocol.Object{}
	}
	if object(config["thinkingConfig"]) == nil {
		thinking := protocol.Object{"includeThoughts": req.Model.SupportsThinking}
		if req.Model.ThinkingLevel != 0 {
			thinking["thinkingLevel"] = req.Model.ThinkingLevel
		} else if req.Model.SupportsThinking {
			thinking["thinkingBudget"] = req.Model.ThinkingBudget
		} else {
			thinking["thinkingBudget"] = req.Model.MinimumThinkingBudget
		}
		config["thinkingConfig"] = thinking
	}
	if _, ok := config["maxOutputTokens"]; !ok {
		maxTokens := req.Model.MaxOutputTokens
		if maxTokens == 0 {
			// The ordinary native agent uses 16384 when the discovered catalog
			// leaves maxOutputTokens unspecified. Explicit caller values win.
			maxTokens = 16384
		}
		config["maxOutputTokens"] = maxTokens
	}
	inner := protocol.Object{"contents": nativeContents(req), "generationConfig": config, "labels": nativeLabels(req), "sessionId": HashSessionID(req.ConversationID)}
	if req.SystemInstruction != nil {
		system := protocol.Clone(req.SystemInstruction)
		system["role"] = "user"
		inner["systemInstruction"] = system
	}
	if len(req.Tools) > 0 {
		inner["tools"] = req.Tools
	}
	if req.ToolConfig != nil {
		inner["toolConfig"] = req.ToolConfig
	}
	return inner
}

// hasBuiltInAndFunctionTools reports whether tools mixes server-side built-in
// tools (such as googleSearch) with functionDeclarations, which requires
// toolConfig.includeServerSideToolInvocations on the CCPA route.
func hasBuiltInAndFunctionTools(tools []protocol.Object) bool {
	hasFunction := false
	hasBuiltIn := false
	for _, tool := range tools {
		for key := range tool {
			if key == "functionDeclarations" {
				hasFunction = true
			} else if key != "" {
				hasBuiltIn = true
			}
		}
	}
	return hasFunction && hasBuiltIn
}

// nativeContents applies the pinned formatter's missing-signature default only
// after the harness has restored real message/call signatures. This is a fixed
// native protocol placeholder, not a signature generated from a user summary.
// One signed call prevents adding it to any other call in the same message.
func nativeContents(req *protocol.GenerateRequest) []protocol.Object {
	gemini := req.Model.IsGemini
	if req.Model.Raw != nil {
		gemini = nativeGeminiTarget(req.Model.ID, req.Model.Raw)
	}
	if !gemini || !req.Model.SupportsThinking {
		return req.Contents
	}
	contents := protocol.Clone(req.Contents)
	for _, content := range contents {
		if str(content["role"]) != "model" {
			continue
		}
		var firstCall protocol.Object
		hasCallSignature := false
		for _, value := range array(content["parts"]) {
			part := object(value)
			if object(part["functionCall"]) == nil {
				continue
			}
			if firstCall == nil {
				firstCall = part
			}
			if str(part["thoughtSignature"]) != "" {
				hasCallSignature = true
			}
		}
		if firstCall != nil && !hasCallSignature {
			// Base64 of the 32-byte constant in CLI 1.5.28 buildRequest.
			firstCall["thoughtSignature"] = "c2tpcF90aG91Z2h0X3NpZ25hdHVyZV92YWxpZGF0b3I="
		}
	}
	return contents
}

func (c *Client) buildRequest(req *protocol.GenerateRequest, continuation string) ([]byte, error) {
	if req.Model.ID == "" {
		return nil, fmt.Errorf("native request has no model")
	}
	inner := nativeInner(req)
	if continuation != "" {
		inner["continuationToken"] = continuation
	}
	c.mu.Lock()
	project, tier := c.project, c.tier
	c.mu.Unlock()
	if c.opts.Route == "aicode" {
		if continuation != "" {
			return nil, fmt.Errorf("AICode does not support CCPA continuation tokens")
		}
		return buildAICode(inner, tier, req.EnableCredits || c.opts.EnableCredits)
	}
	if hasBuiltInAndFunctionTools(req.Tools) {
		tc := protocol.Object{}
		if existing, ok := inner["toolConfig"].(protocol.Object); ok && existing != nil {
			tc = protocol.Clone(existing)
		}
		if _, set := tc["includeServerSideToolInvocations"]; !set {
			tc["includeServerSideToolInvocations"] = true
		}
		inner["toolConfig"] = tc
	}
	model := ccpaModelID(req.Model)
	requestType := req.RequestType
	if requestType == "" {
		requestType = "agent"
	}
	outer := protocol.Object{"project": project, "requestId": ComputeRequestID(requestType, req.ConversationID, req.TrajectoryID, req.Step, time.Now()), "request": inner, "model": model, "userAgent": "antigravity", "requestType": requestType}
	if req.EnableCredits || c.opts.EnableCredits {
		outer["enabledCreditTypes"] = []int{1}
	}
	level := thinkingLevel(object(object(inner["generationConfig"])["thinkingConfig"])["thinkingLevel"])
	return marshalMessage(ccpaRequest, outer, level > 4)
}

func ccpaModelID(model protocol.Model) string {
	if name := str(model.Raw["chatModelName"]); name != "" {
		return name
	}
	if nativeID := str(model.Raw[nativeModelIDKey]); nativeID != "" {
		return nativeID
	}
	return model.ID
}

const aicodeExperience = "chat-gemini-3.1-pro-low"

func buildAICode(inner protocol.Object, tier string, credits bool) ([]byte, error) {
	flat := protocol.Clone(inner)
	flat["aicode"] = protocol.Object{"experience": aicodeExperience}
	if credits {
		object(flat["aicode"])["enabledCredits"] = []int{1}
	}
	if tier != "" {
		flat["entitlement"] = protocol.Object{"userTier": tier}
	}
	labels := object(flat["labels"])
	delete(labels, "inbound_edges")
	delete(labels, "fork_source_cascade_id")
	delete(labels, "fork_boundary_step_index")
	gen := object(flat["generationConfig"])
	if gen == nil {
		gen = protocol.Object{}
		flat["generationConfig"] = gen
	}
	if _, ok := gen["responseMimeType"]; !ok {
		gen["responseMimeType"] = ""
	}
	thinking := object(gen["thinkingConfig"])
	level := thinkingLevel(thinking["thinkingLevel"])
	if level <= 0 || level > 4 {
		delete(thinking, "thinkingLevel")
	} else {
		thinking["thinkingLevel"] = level
		delete(thinking, "thinkingBudget")
	}
	if config := object(flat["toolConfig"]); config != nil {
		fc := object(config["functionCallingConfig"])
		// The AICode enum has no VALIDATED value. Generated enum conversion maps
		// out-of-range master values to its unspecified (default) enum.
		if str(fc["mode"]) == "VALIDATED" || number(fc["mode"]) > 3 {
			delete(fc, "mode")
		}
	}
	if schema := object(gen["responseSchema"]); schema != nil {
		aicodeSchema(schema)
	}
	for _, v := range array(flat["tools"]) {
		tool := object(v)
		for _, f := range array(tool["functionDeclarations"]) {
			fn := object(f)
			if schema := object(fn["parameters"]); schema != nil {
				aicodeSchema(schema)
			}
			if schema := object(fn["response"]); schema != nil {
				aicodeSchema(schema)
			}
		}
	}
	return marshalMessage(aicodeRequest, flat, false)
}

func aicodeSchema(schema protocol.Object) {
	for _, field := range []string{"minimum", "maximum"} {
		if _, ok := schema[field]; !ok {
			schema[field] = 0
		}
	}
	for _, field := range []string{"minLength", "maxLength"} {
		if _, ok := schema[field]; !ok {
			schema[field] = "0"
		}
	}
	if _, ok := schema["pattern"]; !ok {
		schema["pattern"] = ""
	}
	if items := object(schema["items"]); items != nil {
		aicodeSchema(items)
	}
	for _, property := range object(schema["properties"]) {
		if child := object(property); child != nil {
			aicodeSchema(child)
		}
	}
	for _, variant := range array(schema["anyOf"]) {
		if child := object(variant); child != nil {
			aicodeSchema(child)
		}
	}
}
