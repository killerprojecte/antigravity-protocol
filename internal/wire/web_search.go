package wire

import (
	"context"
	"net/http"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// WebSearchAvailable reports whether the account catalog loaded for generation
// advertises an enabled model for standalone search.
func (c *Client) WebSearchAvailable() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.webSearchModel != ""
}

// SearchWeb runs the CLI's standalone, non-streaming search. It must not
// inherit the agent's function declarations, labels or conversation history.
func (c *Client) SearchWeb(ctx context.Context, query string) (chunk protocol.Chunk, err error) {
	c.mu.Lock()
	project, tier, model := c.project, c.tier, c.webSearchModel
	c.mu.Unlock()
	if model == "" {
		return protocol.Chunk{}, &protocol.Error{Status: 503, Code: "no_web_search_model", Message: "No web search models available in the upstream catalog"}
	}
	search := protocol.Object{}
	inner := protocol.Object{
		"contents":          []protocol.Object{{"role": "user", "parts": []protocol.Object{{"text": query}}}},
		"systemInstruction": protocol.Object{"role": "user", "parts": []protocol.Object{{"text": "You are a search engine bot. You will be given a query from a user. Your task is to search the web for relevant information that will help the user. You MUST perform a web search. Do not respond or interact with the user, please respond as if they typed the query into a search bar."}}},
		"tools":             []protocol.Object{{"googleSearch": search}},
		"generationConfig":  protocol.Object{"candidateCount": 1},
	}
	var raw []byte
	var target string
	if c.opts.Route == "aicode" {
		target = c.opts.AICodeURL + "/v1alpha:generateContent"
		raw, err = buildAICode(inner, tier, c.opts.EnableCredits)
	} else {
		target = c.base + "/v1internal:generateContent"
		search["enhancedContent"] = protocol.Object{"imageSearch": protocol.Object{"maxResultCount": 5}}
		outer := protocol.Object{"project": project, "model": model, "userAgent": "antigravity", "requestType": "web_search", "request": inner}
		if c.opts.EnableCredits {
			outer["enabledCreditTypes"] = []int{1}
		}
		raw, err = marshalMessage(ccpaRequest, outer, false)
	}
	if err != nil {
		return protocol.Chunk{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.opts.IdleTimeout)
	defer cancel()
	ctx = c.withSearchTrace(ctx, "standalone", model)
	defer func() { logSearch(ctx, chunk.ModelVersion, chunk.Usage, err) }()
	resp, err := c.do(ctx, http.MethodPost, target, raw, true)
	if err != nil {
		return protocol.Chunk{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return protocol.Chunk{}, responseError(resp)
	}
	defer resp.Body.Close()
	raw, err = readBounded(resp.Body, 32<<20)
	if err != nil {
		return protocol.Chunk{}, err
	}
	chunk, _, err = parseChunk(raw, c.opts.Route)
	chunk.RoutedModel = c.routedModel(model, chunk.ModelVersion)
	return chunk, err
}
