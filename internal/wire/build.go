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

func nativeLabels(req *protocol.GenerateRequest) map[string]string {
	labels := map[string]string{}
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
	claude := strings.Contains(strings.ToLower(req.Model.ModelEnum+" "+req.Model.ID), "claude")
	labels["used_claude"] = strconv.FormatBool(claude)
	labels["used_claude_conservative"] = strconv.FormatBool(claude)
	labels["used_non_gemini_model"] = strconv.FormatBool(!req.Model.IsGemini)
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
	if _, ok := config["maxOutputTokens"]; !ok && req.Model.MaxOutputTokens != 0 {
		config["maxOutputTokens"] = req.Model.MaxOutputTokens
	}
	inner := protocol.Object{"contents": req.Contents, "generationConfig": config, "labels": nativeLabels(req), "sessionId": HashSessionID(req.ConversationID)}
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
	model := req.Model.ID
	if name := str(req.Model.Raw["chatModelName"]); name != "" {
		model = name
	}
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

func buildAICode(inner protocol.Object, tier string, credits bool) ([]byte, error) {
	flat := protocol.Clone(inner)
	flat["aicode"] = protocol.Object{"experience": "chat-gemini-3.1-pro-low"}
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
	for _, value := range array(flat["contents"]) {
		aicodeContent(object(value))
	}
	if system := object(flat["systemInstruction"]); system != nil {
		aicodeContent(system)
	}
	return marshalMessage(aicodeRequest, flat, false)
}

func aicodeContent(content protocol.Object) {
	for _, value := range array(content["parts"]) {
		// AICode Part does not define the master Part.mediaResolution field.
		delete(object(value), "mediaResolution")
	}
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
