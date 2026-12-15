package wire

import (
	"fmt"
	"sort"
	"strings"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

const (
	thinkingVariantsKey = "_agpThinkingVariants"
	thinkingEffortKey   = "_agpThinkingEffort"
	nativeModelIDKey    = "_agpNativeModelID"
	nativeCatalogKey    = "_agpNativeCatalog"
)

// This is the CLI 1.5.28 selector order, not a list of enum values or a promise
// that an arbitrary thinking-capable model supports every listed effort.
var nativeEffortOrder = []string{"none", "low", "medium", "high", "xhigh", "max"}

// nativeModelSlug follows backend.slugFor / parseModelSlug in CLI 1.5.28. Its
// compatibility map deliberately differs from a simple suffix parser: notably,
// gemini-3.5-flash-low is the medium selector variant, not the low variant.
func nativeModelSlug(id string) (base, effort string, ok bool) {
	switch id {
	case "gemini-3.5-flash-extra-low":
		return "gemini-3.5-flash", "low", true
	case "gemini-3.5-flash-low":
		return "gemini-3.5-flash", "medium", true
	case "gemini-3-flash-agent":
		return "gemini-3.5-flash", "high", true
	case "gemini-3.1-pro-low":
		return "gemini-3.1-pro", "low", true
	case "gemini-pro-agent":
		return "gemini-3.1-pro", "high", true
	}
	id = strings.TrimSuffix(id, "-effort")
	at := strings.LastIndexByte(id, '-')
	if at <= 0 {
		return "", "", false
	}
	base, effort = id[:at], id[at+1:]
	for _, allowed := range nativeEffortOrder {
		if effort == allowed {
			return base, effort, true
		}
	}
	return "", "", false
}

// SupportedThinkingEfforts returns selector options established by the original
// CLI's catalog variant rules. A nil result means no selectable effort has been
// established; SupportsThinking alone does not establish adjustable effort.
// Resolved or explicitly addressed native variants have exactly one option.
func SupportedThinkingEfforts(model protocol.Model) []string {
	if variants := object(model.Raw[thinkingVariantsKey]); len(variants) != 0 {
		var efforts []string
		for _, effort := range nativeEffortOrder {
			if object(variants[effort]) != nil {
				efforts = append(efforts, effort)
			}
		}
		return efforts
	}
	if effort := str(model.Raw[thinkingEffortKey]); effort != "" {
		return []string{effort}
	}
	if _, effort, ok := nativeModelSlug(model.ID); ok {
		return []string{effort}
	}
	return nil
}

// collapseHydrogenVariants is retained as an internal compatibility name for
// existing callers. The implementation now follows the CLI's generic parser.
func collapseHydrogenVariants(models []protocol.Model, defaultModelID string) []protocol.Model {
	return collapseThinkingVariants(models, defaultModelID, nil)
}

// collapseThinkingVariants exposes a base ID while retaining exact catalog
// entries. Effort selects an entry; it must not rewrite that entry's numeric
// thinkingLevel, budget, model enum, or generation limits.
func collapseThinkingVariants(models []protocol.Model, defaultModelID string, groupedModels protocol.Object) []protocol.Model {
	byID := make(map[string]protocol.Model, len(models))
	groups := make(map[string]map[string]protocol.Model)
	for _, model := range models {
		byID[model.ID] = model
		if base, effort, ok := nativeModelSlug(model.ID); ok {
			if groups[base] == nil {
				groups[base] = make(map[string]protocol.Model)
			}
			// Native catalogs normally have one entry per selector slug. Keep
			// first-entry precedence if a supplied catalog does not. Such
			// ambiguous catalogs are not part of the established parity scope.
			if _, present := groups[base][effort]; !present {
				groups[base][effort] = model
			}
		}
	}
	consumed := make(map[string]bool)
	var out []protocol.Model
	for base, group := range groups {
		// An explicit base entry is authoritative; don't replace its metadata
		// with a fabricated selection. This is also needed for custom catalogs.
		if _, exists := byID[base]; exists {
			continue
		}
		variants := protocol.Object{}
		var aliases []string
		for _, effort := range nativeEffortOrder {
			model, ok := group[effort]
			if !ok {
				continue
			}
			variantAliases := make([]any, 0, len(model.Aliases)+1)
			aliases = append(aliases, model.ID)
			// UserFacingSlug makes static compatibility IDs addressable by the
			// canonical base-effort spelling as well.
			if slug := base + "-" + effort; slug != model.ID {
				variantAliases = append(variantAliases, slug)
				aliases = append(aliases, slug)
			}
			for _, alias := range model.Aliases {
				variantAliases = append(variantAliases, alias)
				aliases = append(aliases, alias)
			}
			variants[effort] = protocol.Object{
				"id": model.ID, "name": model.Name, "aliases": variantAliases,
				"model_enum":        model.ModelEnum,
				"supports_thinking": model.SupportsThinking,
				"thinking_level":    model.ThinkingLevel, "thinking_budget": model.ThinkingBudget,
				"minimum_thinking_budget": model.MinimumThinkingBudget,
				"max_output_tokens":       model.MaxOutputTokens, "max_input_tokens": model.MaxInputTokens,
				"is_gemini": model.IsGemini, "raw": protocol.Clone(model.Raw),
			}
			consumed[model.ID] = true
		}
		defaultBase, defaultEffort, _ := nativeModelSlug(defaultModelID)
		if defaultBase != base {
			defaultEffort = ""
		}
		if defaultModelID == "" {
			// Captured omitted-default Hydrogen catalogs initialize at high.
			// Discovery supplies the effective default where recoverable; a
			// standalone imported array has no native global default metadata.
			defaultEffort = "high"
		}
		// CLI 1.5.31 prefers a family's configured default when that effort
		// is available, before considering the global default or medium.
		if effort := strings.ToLower(strings.TrimSpace(str(object(groupedModels[base])["defaultThinkingSuffix"]))); variants[effort] != nil {
			defaultEffort = effort
		}
		if variants[defaultEffort] == nil {
			defaultEffort = "medium"
			if variants[defaultEffort] == nil {
				for _, candidate := range nativeEffortOrder {
					if variants[candidate] != nil {
						defaultEffort = candidate
						break
					}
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
		name := str(selected["name"])
		if strings.HasSuffix(strings.ToLower(name), " ("+defaultEffort+")") {
			name = name[:len(name)-len(defaultEffort)-3]
		}
		if base == "gemini-4-hydrogen" {
			name = "Gemini 4 Hydrogen"
		} else if base == "gemini-4-hydrogen-tiered" {
			name = "Gemini 4 Hydrogen Tiered"
		}
		out = append(out, protocol.Model{
			ID: base, Name: name, Aliases: aliases,
			ModelEnum: str(selected["model_enum"]), SupportsThinking: truth(selected["supports_thinking"]),
			ThinkingLevel: int(number(selected["thinking_level"])), ThinkingBudget: int(number(selected["thinking_budget"])),
			MinimumThinkingBudget: int(number(selected["minimum_thinking_budget"])),
			MaxOutputTokens:       int(number(selected["max_output_tokens"])), MaxInputTokens: int(number(selected["max_input_tokens"])),
			IsGemini: truth(selected["is_gemini"]), Raw: raw,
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

// ResolveThinkingVariant follows the native selector's availability and conflict
// checks. Only manually supplied custom/gateway models without native catalog
// metadata retain the adapter's scalar effort extension.
func ResolveThinkingVariant(model protocol.Model, requestedID, effort string) (protocol.Model, error) {
	variants := object(model.Raw[thinkingVariantsKey])
	if len(variants) == 0 {
		fixed := str(model.Raw[thinkingEffortKey])
		if fixed == "" {
			_, fixed, _ = nativeModelSlug(model.ID)
		}
		if fixed != "" {
			if effort != "" && effort != fixed {
				return protocol.Model{}, fmt.Errorf("model %q already selects %s effort and conflicts with reasoning.effort %q", requestedID, fixed, effort)
			}
			model.Raw = protocol.Clone(model.Raw)
			if model.Raw == nil {
				model.Raw = protocol.Object{}
			}
			model.Raw[thinkingEffortKey] = fixed
			return model, nil
		}
		if effort != "" && (model.Raw["model"] != nil || truth(model.Raw[nativeCatalogKey])) {
			return protocol.Model{}, fmt.Errorf("reasoning.effort is not supported for native catalog model %q", requestedID)
		}
		return model, nil
	}
	var available []string
	fixedEffort := ""
	// UserFacingSlug takes precedence over a legacy catalog ID when the two
	// spellings collide (gemini-3.5-flash-low is the native low selector).
	for _, candidate := range nativeEffortOrder {
		if requestedID == model.ID+"-"+candidate && object(variants[candidate]) != nil {
			fixedEffort = candidate
			break
		}
	}
	for _, candidate := range nativeEffortOrder {
		variant := object(variants[candidate])
		if variant == nil {
			continue
		}
		available = append(available, candidate)
		fixed := requestedID == str(variant["id"])
		for _, alias := range array(variant["aliases"]) {
			fixed = fixed || requestedID == str(alias)
		}
		if fixed && fixedEffort == "" {
			fixedEffort = candidate
		}
	}
	if fixedEffort != "" {
		if effort != "" && effort != fixedEffort {
			return protocol.Model{}, fmt.Errorf("model %q already selects %s effort and conflicts with reasoning.effort %q", requestedID, fixedEffort, effort)
		}
		effort = fixedEffort
	}
	if effort == "" {
		effort = str(model.Raw[thinkingEffortKey])
	}
	selected := object(variants[effort])
	if selected == nil {
		return protocol.Model{}, fmt.Errorf("model %q has no %q effort; available: %s", model.ID, effort, strings.Join(available, ", "))
	}
	model.ID = str(selected["id"])
	model.ModelEnum = str(selected["model_enum"])
	model.SupportsThinking = truth(selected["supports_thinking"])
	model.ThinkingLevel = int(number(selected["thinking_level"]))
	model.ThinkingBudget = int(number(selected["thinking_budget"]))
	model.MinimumThinkingBudget = int(number(selected["minimum_thinking_budget"]))
	model.MaxOutputTokens = int(number(selected["max_output_tokens"]))
	model.MaxInputTokens = int(number(selected["max_input_tokens"]))
	model.IsGemini = truth(selected["is_gemini"])
	model.Raw = protocol.Clone(object(selected["raw"]))
	if model.Raw == nil {
		model.Raw = protocol.Object{}
	}
	model.Raw[thinkingEffortKey] = effort
	model.Raw[nativeModelIDKey] = model.ID
	return model, nil
}
