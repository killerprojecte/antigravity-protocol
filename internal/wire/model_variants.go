package wire

import (
	"sort"
	"strings"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

const (
	thinkingVariantsKey = "_agpThinkingVariants"
	thinkingEffortKey   = "_agpThinkingEffort"
	nativeModelIDKey    = "_agpNativeModelID"
)

// collapseHydrogenVariants exposes one canonical model ID while retaining the
// account-specific native model IDs and enums needed to route each effort.
func collapseHydrogenVariants(models []protocol.Model) []protocol.Model {
	byID := make(map[string]protocol.Model, len(models))
	for _, model := range models {
		byID[model.ID] = model
	}
	consumed := make(map[string]bool)
	var out []protocol.Model

	for _, group := range []struct {
		base   string
		suffix []string
		name   string
	}{
		{
			base:   "gemini-4-hydrogen",
			suffix: []string{"low", "medium", "high", "xhigh"},
			name:   "Gemini 4 Hydrogen",
		},
		{
			base:   "gemini-4-hydrogen-tiered",
			suffix: []string{"high", "xhigh"},
			name:   "Gemini 4 Hydrogen Tiered",
		},
	} {
		variants := protocol.Object{}
		for _, effort := range group.suffix {
			id := group.base + "-" + effort
			model, ok := byID[id]
			if !ok {
				continue
			}
			variants[effort] = protocol.Object{
				"id":                      model.ID,
				"model_enum":              model.ModelEnum,
				"supports_thinking":       model.SupportsThinking,
				"thinking_level":          model.ThinkingLevel,
				"thinking_budget":         model.ThinkingBudget,
				"minimum_thinking_budget": model.MinimumThinkingBudget,
				"max_output_tokens":       model.MaxOutputTokens,
				"max_input_tokens":        model.MaxInputTokens,
				"raw":                     protocol.Clone(model.Raw),
			}
			consumed[id] = true
		}
		if len(variants) == 0 {
			continue
		}
		defaultEffort := "high"
		if variants[defaultEffort] == nil {
			defaultEffort = "medium"
			if variants[defaultEffort] == nil {
				defaultEffort = "low"
				if variants[defaultEffort] == nil {
					defaultEffort = "xhigh"
				}
			}
		}
		selected := object(variants[defaultEffort])
		raw := protocol.Clone(object(selected["raw"]))
		if raw == nil {
			raw = protocol.Object{}
		}
		raw[thinkingVariantsKey] = variants
		raw[thinkingEffortKey] = defaultEffort
		raw[nativeModelIDKey] = str(selected["id"])
		out = append(out, protocol.Model{
			ID:                    group.base,
			Name:                  group.name,
			ModelEnum:             str(selected["model_enum"]),
			SupportsThinking:      truth(selected["supports_thinking"]),
			ThinkingLevel:         int(number(selected["thinking_level"])),
			ThinkingBudget:        int(number(selected["thinking_budget"])),
			MinimumThinkingBudget: int(number(selected["minimum_thinking_budget"])),
			MaxOutputTokens:       int(number(selected["max_output_tokens"])),
			MaxInputTokens:        int(number(selected["max_input_tokens"])),
			IsGemini:              true,
			Raw:                   raw,
		})
	}

	for _, model := range models {
		if !consumed[model.ID] {
			out = append(out, model)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ResolveThinkingVariant returns the account's native Hydrogen variant for an
// OpenAI reasoning effort. Unsupported efforts are fitted to the nearest
// available variant; the public/canonical model identity is kept separately
// by the gateway for response-chain validation.
func ResolveThinkingVariant(model protocol.Model, effort string) protocol.Model {
	variants := object(model.Raw[thinkingVariantsKey])
	if len(variants) == 0 {
		return model
	}
	requested := strings.ToLower(strings.TrimSpace(effort))
	switch requested {
	case "", "auto", "high":
		requested = "high"
	case "minimal", "none", "low":
		requested = "low"
	case "medium":
		requested = "medium"
	case "extra_high", "xhigh", "max":
		requested = "xhigh"
	default:
		return model
	}
	order := map[string][]string{
		"low":    {"low", "medium", "high", "xhigh"},
		"medium": {"medium", "high", "low", "xhigh"},
		"high":   {"high", "medium", "xhigh", "low"},
		"xhigh":  {"xhigh", "high", "medium", "low"},
	}
	var selected protocol.Object
	selectedEffort := ""
	for _, candidate := range order[requested] {
		if value := object(variants[candidate]); value != nil {
			selected, selectedEffort = value, candidate
			break
		}
	}
	if selected == nil {
		return model
	}
	model.ID = str(selected["id"])
	model.ModelEnum = str(selected["model_enum"])
	model.SupportsThinking = truth(selected["supports_thinking"])
	model.ThinkingLevel = int(number(selected["thinking_level"]))
	if model.ThinkingLevel == 100 {
		model.ThinkingLevel = 7
	}
	model.ThinkingBudget = int(number(selected["thinking_budget"]))
	model.MinimumThinkingBudget = int(number(selected["minimum_thinking_budget"]))
	model.MaxOutputTokens = int(number(selected["max_output_tokens"]))
	model.MaxInputTokens = int(number(selected["max_input_tokens"]))
	model.Raw = protocol.Clone(object(selected["raw"]))
	if model.Raw == nil {
		model.Raw = protocol.Object{}
	}
	model.Raw[thinkingEffortKey] = selectedEffort
	model.Raw[nativeModelIDKey] = model.ID
	return model
}
