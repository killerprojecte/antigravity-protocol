package responses

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type turnReplay struct {
	at   map[int][]Object
	skip map[int]bool
}

type replaySpan struct {
	first, last, count int
}

func (s *replaySpan) include(index int) {
	if s.count == 0 {
		s.first = index
	}
	s.last = index
	s.count++
}

func (s replaySpan) contiguous() bool { return s.count == s.last-s.first+1 }

func itemKind(item Object) string {
	if kind := str(item["type"]); kind != "" {
		return kind
	}
	return "message"
}

func visibleAssistantItem(item Object) bool {
	return itemKind(item) == "function_call" || (itemKind(item) == "message" && str(item["role"]) == "assistant")
}

// A client rebuilding a completed call by call_id alone may project its
// arguments into a different shape (e.g. resolve a reference or rename a
// field). Keep that projection with the result, never on the signed part.
// An item ID, by contrast, asserts the exact original output item.
type callReplay struct {
	call, result int
	clientArgs   Object
}

func indexCallReplays(items []Object) map[string]*callReplay {
	pairs := make(map[string]*callReplay)
	start := 0
	for i, item := range items {
		kind := itemKind(item)
		if kind == "message" && str(item["role"]) != "assistant" {
			start = i + 1
		}
		id := str(item["call_id"])
		if id == "" {
			continue
		}
		pair, seen := pairs[id]
		switch kind {
		case "function_call":
			if seen {
				pairs[id] = nil // Reused identities cannot identify a unique result.
			} else {
				pairs[id] = &callReplay{call: i, result: -1}
			}
		case "function_call_output":
			if pair == nil || pair.call < start || pair.result >= 0 {
				pairs[id] = nil
			} else {
				pair.result = i
			}
		}
	}
	return pairs
}

func (p *callReplay) matchStoredCall(item, original Object) bool {
	if itemKind(original) != "function_call" || itemKind(item) != "function_call" || p == nil {
		return false
	}
	args, err := arguments(item["arguments"], "input.arguments")
	if err != nil {
		return false
	}
	originalArgs, err := arguments(original["arguments"], "input.arguments")
	if err != nil {
		return false
	}
	fc := Object{"id": original["call_id"], "name": original["name"], "args": originalArgs}
	return p.matchCall(item, fc, args)
}

func (p *callReplay) matchCall(item, fc, args Object) bool {
	if fc["id"] != str(item["call_id"]) || fc["name"] != str(item["name"]) {
		return false
	}
	if schemasEqual(fc["args"], args) {
		return true
	}
	original, ok := asObject(fc["args"])
	if !ok || p == nil || p.result < 0 || item["id"] != nil {
		return false
	}
	// A new field can represent client-side resolution. A conflicting
	// value under an existing key or a deletion alone is still an edit.
	added := false
	for key, value := range args {
		if old, shared := original[key]; !shared {
			added = true
		} else if !schemasEqual(old, value) {
			return false
		}
	}
	if added {
		p.clientArgs = args
	}
	return added
}

// A stored turn may be recovered only when its whole visible projection is
// present, unchanged and contiguous. Finding one call or message is not consent
// to reinsert other output that the client deliberately removed from its input.
// Native history collects text before calls, so SDK regrouping between those
// two kinds is equivalent as long as the order within each kind is unchanged.
func prepareNativeTurnReplay(items []Object, resolve func(string) (NativeTurn, bool), capsuleItems, capsuleCalls map[string]bool, pairs map[string]*callReplay) (turnReplay, error) {
	plan := turnReplay{at: map[int][]Object{}, skip: map[int]bool{}}
	if resolve == nil {
		return plan, nil
	}
	type group struct {
		turn     NativeTurn
		original map[string]Object
		required map[string][]string
		hashes   map[string]string
		seen     map[string]bool
		next     map[string]int
		span     replaySpan
	}
	groups := []*group{}
	byTurn := map[string]*group{}
	byItem := map[string]*group{}
	byCall := map[string]string{}
	for _, item := range items {
		id := str(item["id"])
		if id == "" || capsuleItems[id] || (itemKind(item) == "function_call" && capsuleCalls[str(item["call_id"])]) || byItem[id] != nil {
			continue
		}
		turn, ok := resolve(id)
		if !ok {
			continue
		}
		eligible := false
		for _, original := range turn.Items {
			if str(original["id"]) == id && visibleAssistantItem(original) {
				eligible = true
				break
			}
		}
		if !eligible {
			continue
		}
		if turn.ID == "" || len(turn.Contents) == 0 || byTurn[turn.ID] != nil {
			return plan, invalid("input", "Stored native turn has inconsistent replay metadata")
		}
		g := &group{turn: turn, original: map[string]Object{}, required: map[string][]string{}, hashes: map[string]string{}, seen: map[string]bool{}, next: map[string]int{}}
		for _, original := range turn.Items {
			originalID := str(original["id"])
			if originalID == "" || byItem[originalID] != nil || g.original[originalID] != nil {
				return plan, invalid("input", "Stored native turn has inconsistent output item identities")
			}
			g.original[originalID] = original
			byItem[originalID] = g
			if visibleAssistantItem(original) {
				kind := itemKind(original)
				g.required[kind] = append(g.required[kind], originalID)
				hash, err := semanticItemHash(original)
				if err != nil {
					return plan, err
				}
				g.hashes[originalID] = hash
			}
			if itemKind(original) == "function_call" {
				callID := str(original["call_id"])
				if callID == "" || byCall[callID] != "" {
					return plan, invalid("input", "Stored native turns contain ambiguous function call identities")
				}
				byCall[callID] = originalID
			}
		}
		groups = append(groups, g)
		byTurn[turn.ID] = g
	}
	for i, item := range items {
		id := str(item["id"])
		if byItem[id] == nil && itemKind(item) == "function_call" {
			id = byCall[str(item["call_id"])]
		}
		g := byItem[id]
		if g == nil {
			continue
		}
		original := g.original[id]
		if visibleAssistantItem(original) {
			actualHash, err := semanticItemHash(item)
			if err != nil {
				return plan, err
			}
			if actualHash == "" || actualHash != g.hashes[id] {
				// A sibling message can identify a turn even if the client
				// rebuilt the call without its own output item ID.
				if !pairs[str(original["call_id"])].matchStoredCall(item, original) {
					return plan, invalid(fmt.Sprintf("input[%d]", i), "A stored assistant output item was modified; retain its original visible content")
				}
			}
			kind := itemKind(original)
			if g.seen[id] || g.next[kind] >= len(g.required[kind]) || g.required[kind][g.next[kind]] != id {
				return plan, invalid(fmt.Sprintf("input[%d]", i), "Stored native turn output items were duplicated or reordered")
			}
			g.seen[id] = true
			g.next[kind]++
		} else if itemKind(original) == "web_search_call" && itemKind(item) == "web_search_call" {
			// Optional hosted output is already represented by the native turn.
			if !schemasEqual(original["action"], item["action"]) {
				return plan, invalid(fmt.Sprintf("input[%d]", i), "Stored web search action was modified")
			}
		} else if itemKind(original) != "reasoning" || itemKind(item) != "reasoning" || str(item["encrypted_content"]) != "" {
			return plan, invalid(fmt.Sprintf("input[%d]", i), "Stored native turn output item type was modified")
		}
		g.span.include(i)
		plan.skip[i] = true
	}
	for _, g := range groups {
		if len(g.seen) != len(g.hashes) {
			return plan, invalid("input", "A stored native assistant turn is incomplete; retain all of its visible output items or start a fresh transcript without the old item identities")
		}
		if !g.span.contiguous() {
			return plan, invalid(fmt.Sprintf("input[%d]", g.span.first), "A stored native assistant turn crosses another message or tool result")
		}
		plan.at[g.span.first] = protocol.Clone(g.turn.Contents)
	}
	return plan, nil
}

func capsuleTurnKey(c Capsule) string {
	if c.TurnID != "" {
		return "turn:" + c.TurnID
	}
	// Version-1 capsules emitted before TurnID still have unique output item IDs.
	// Include the full capsule as a fallback for older synthetic/empty fixtures.
	data, _ := json.Marshal(c)
	return fmt.Sprintf("legacy:%x", sha256.Sum256(data))
}

// SDKs can move the reasoning item within its output turn. They cannot move it
// past a user message or tool result without changing the native history order.
func validateCapsuleBoundaries(items []Object, capsules map[int]Capsule) error {
	type group struct {
		capsule Capsule
		span    replaySpan
		seen    map[string]bool
		calls   map[string]bool
	}
	groups := []*group{}
	byTurn := map[string]*group{}
	byItem := map[string]*group{}
	byCall := map[string]*group{}
	for i := range items {
		capsule, ok := capsules[i]
		if !ok {
			continue
		}
		key := capsuleTurnKey(capsule)
		if old := byTurn[key]; old != nil {
			if !schemasEqual(old.capsule, capsule) {
				return invalid(fmt.Sprintf("input[%d]", i), "Conflicting native state for the same assistant turn")
			}
			continue
		}
		g := &group{capsule: capsule, seen: map[string]bool{}, calls: map[string]bool{}}
		byTurn[key] = g
		groups = append(groups, g)
		for _, id := range capsule.ItemIDs {
			if id == "" || byItem[id] != nil {
				return invalid(fmt.Sprintf("input[%d]", i), "Native turn capsules have ambiguous output item identities")
			}
			byItem[id] = g
		}
		for _, id := range capsule.CallIDs {
			if id == "" || byCall[id] != nil {
				return invalid(fmt.Sprintf("input[%d]", i), "Native turn capsules have ambiguous function call identities")
			}
			byCall[id] = g
		}
	}
	for i, item := range items {
		id := str(item["id"])
		g := byItem[id]
		if g != nil && g.capsule.ItemContentHashes != nil {
			if g.capsule.ItemContentHashes[id] != "" {
				if g.seen[id] {
					return invalid(fmt.Sprintf("input[%d]", i), "A visible output item paired with encrypted reasoning was duplicated")
				}
				g.seen[id] = true
			} else if itemKind(item) != "reasoning" {
				return invalid(fmt.Sprintf("input[%d]", i), "A reasoning output item paired with native state was modified")
			}
		}
		if itemKind(item) == "function_call" {
			callID := str(item["call_id"])
			if callGroup := byCall[callID]; callGroup != nil {
				if g != nil && g != callGroup {
					return invalid(fmt.Sprintf("input[%d]", i), "Function call and output item belong to different native turn capsules")
				}
				if callGroup.calls[callID] {
					return invalid(fmt.Sprintf("input[%d]", i), "A function call paired with encrypted reasoning was duplicated")
				}
				callGroup.calls[callID] = true
				g = callGroup
			}
		}
		if capsule, ok := capsules[i]; ok {
			capsuleGroup := byTurn[capsuleTurnKey(capsule)]
			if g != nil && g != capsuleGroup {
				return invalid(fmt.Sprintf("input[%d]", i), "Reasoning item and native state belong to different assistant turns")
			}
			g = capsuleGroup
		}
		if g != nil {
			g.span.include(i)
		}
	}
	for _, g := range groups {
		if !g.span.contiguous() {
			return invalid(fmt.Sprintf("input[%d]", g.span.first), "A native turn capsule must stay with its visible output items, without crossing another message or tool result")
		}
	}
	return nil
}
