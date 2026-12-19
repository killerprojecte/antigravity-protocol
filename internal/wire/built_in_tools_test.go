package wire

import (
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func TestCCPAEnablesIncludeServerSideToolInvocationsForBuiltInAndFunctionTools(t *testing.T) {
	c := NewClient(credentials(), Options{Route: "ccpa"})
	defer c.Close()

	req := &protocol.GenerateRequest{
		Model: protocol.Model{ID: "gemini-test", IsGemini: true, MaxOutputTokens: 1024},
		Contents: []protocol.Object{
			{"role": "user", "parts": []protocol.Object{{"text": "search and lookup"}}},
		},
		Tools: []protocol.Object{
			{"functionDeclarations": []any{protocol.Object{"name": "lookup", "parameters": protocol.Object{"type": "OBJECT", "properties": protocol.Object{}}}}},
			{"googleSearch": protocol.Object{}},
		},
		ConversationID: "conv-1",
		TrajectoryID:   "traj-1",
	}
	raw, err := c.buildRequest(req, "")
	if err != nil {
		t.Fatalf("buildRequest failed: %v", err)
	}
	body := decode(t, raw)
	inner := object(body["request"])
	tc := object(inner["toolConfig"])
	if tc["includeServerSideToolInvocations"] != true {
		t.Fatalf("expected toolConfig.includeServerSideToolInvocations=true, got %#v", inner["toolConfig"])
	}

	// Only googleSearch (no functionDeclarations) should not inject toolConfig.
	reqOnlySearch := protocol.Clone(req)
	reqOnlySearch.Tools = []protocol.Object{{"googleSearch": protocol.Object{}}}
	rawOnly, err := c.buildRequest(reqOnlySearch, "")
	if err != nil {
		t.Fatalf("buildRequest (search only) failed: %v", err)
	}
	innerOnly := object(decode(t, rawOnly)["request"])
	if innerOnly["toolConfig"] != nil {
		t.Fatalf("unexpected toolConfig for search-only request: %#v", innerOnly["toolConfig"])
	}
}
