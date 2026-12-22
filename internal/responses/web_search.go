package responses

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

func searchDeclaration(name string) Object {
	return Object{
		"name":        name,
		"description": "Performs a web search for a given query. Returns a summary of relevant information along with URL citations.",
		"parameters": Object{"type": "OBJECT", "required": []string{"query"}, "properties": Object{
			"query":  Object{"type": "STRING"},
			"domain": Object{"type": "STRING", "description": "Optional domain to recommend the search prioritize"},
		}},
	}
}

type webSearcher interface {
	SearchWeb(context.Context, string) (protocol.Chunk, error)
}

// A backend folds retries and continuations into one result. Retain just the
// latest snapshot from this call if the stream aborts without a final result.
func (s *Stream) generateOnce(ctx context.Context, backend protocol.Backend, req *protocol.GenerateRequest) (*protocol.Usage, error) {
	s.usage = nil
	model := req.Model.ID
	usage, err := backend.Generate(ctx, req, func(chunk protocol.Chunk) error {
		if chunk.RoutedModel != "" {
			model = chunk.RoutedModel
		} else if chunk.ModelVersion != "" {
			model = chunk.ModelVersion
		}
		return s.Push(chunk)
	})
	if usage == nil {
		usage = s.usage
	} else {
		s.usage = usage // Fail, unlike Finish, takes no final usage argument.
	}
	if s.opts.OnUsage != nil {
		s.opts.OnUsage(model, usage)
	}
	return usage, err
}

// Generate completes hosted searches inside this response. A client function
// always ends the run: the next turn must wait for its function_call_output.
func (s *Stream) Generate(ctx context.Context, backend protocol.Backend, native *protocol.GenerateRequest) (*protocol.Usage, error) {
	if native.HostedSearchName == "" {
		return s.generateOnce(ctx, backend, native)
	}
	s.searchName = native.HostedSearchName
	s.searchIDs = make(map[string]bool)
	req := *native
	var total *protocol.Usage
	const maxSearches = 8
	remaining := maxSearches
	for {
		usage, err := s.generateOnce(ctx, backend, &req)
		total = addUsage(total, usage)
		s.usage = total
		if err != nil {
			return total, err
		}
		if err = s.closeCall(); err != nil {
			return total, err
		}
		if len(s.searchCalls) == 0 || (s.finishReason != "" && s.finishReason != "STOP") {
			return total, nil
		}
		if len(s.searchCalls) > remaining {
			return total, &protocol.Error{Status: 502, Code: "web_search_limit", Message: "Exceeded eight hosted searches in one response"}
		}
		remaining -= len(s.searchCalls)
		s.normalizeNativeHistory()
		s.applyPendingSignatures()
		s.nativeHistory = append(s.nativeHistory, Object{"role": "model", "parts": s.nativeParts})
		s.nativeParts = nil
		for _, call := range s.searchCalls {
			result, searchUsage, err := s.runSearch(ctx, backend, call)
			total = addUsage(total, searchUsage)
			s.usage = total
			if err != nil {
				return total, err
			}
			s.nativeHistory = append(s.nativeHistory, result)
		}
		s.searchCalls = nil
		if len(s.calls) != 0 {
			return total, nil
		}
		if s.req.MaxOutputTokens != nil && total != nil {
			left := int64(*s.req.MaxOutputTokens) - total.OutputTokens
			if left <= 0 {
				s.finishReason = "MAX_TOKENS"
				return total, nil
			}
			req.GenerationConfig = protocol.Clone(native.GenerationConfig)
			req.GenerationConfig["maxOutputTokens"] = left
		}
		// A hosted call satisfies required. Do not force an endless ANY loop.
		if s.req.ToolChoice == "required" {
			req.ToolConfig = nil
		}
		req.Contents = append(slices.Clip(native.Contents), s.nativeHistory...)
		req.Step++
		s.lastKind, s.finishReason = "", ""
	}
}

func addUsage(total, next *protocol.Usage) *protocol.Usage {
	if next == nil {
		return total
	}
	if total == nil {
		first := *next
		return &first
	}
	if total.CacheWriteTokens != nil && next.CacheWriteTokens != nil {
		written := *total.CacheWriteTokens + *next.CacheWriteTokens
		total.CacheWriteTokens = &written
	} else {
		total.CacheWriteTokens = nil
	}
	total.InputTokens += next.InputTokens
	total.CachedTokens += next.CachedTokens
	total.OutputTokens += next.OutputTokens
	total.ReasoningTokens += next.ReasoningTokens
	total.TotalTokens += next.TotalTokens
	return total
}

func (s *Stream) runSearch(ctx context.Context, backend protocol.Backend, call Object) (Object, *protocol.Usage, error) {
	args, _ := asObject(call["args"])
	query := strings.TrimSpace(str(args["query"]))
	if query == "" {
		return nil, nil, &protocol.Error{Status: 502, Code: "invalid_tool_arguments", Message: "search_web requires a nonempty query"}
	}
	searchQuery := query
	if domain := strings.TrimSpace(str(args["domain"])); domain != "" {
		searchQuery += " site:" + domain
	}
	searcher, ok := backend.(webSearcher)
	if !ok {
		return nil, nil, fmt.Errorf("backend does not support web search")
	}
	chunk, err := searcher.SearchWeb(ctx, searchQuery)
	if s.opts.OnUsage != nil {
		model := chunk.RoutedModel
		if model == "" {
			model = chunk.ModelVersion
		}
		s.opts.OnUsage(model, chunk.Usage)
	}
	if err != nil {
		return nil, chunk.Usage, err
	}
	if len(chunk.Candidates) != 1 {
		return nil, chunk.Usage, fmt.Errorf("web search expected one result")
	}
	candidate := chunk.Candidates[0]
	var summary strings.Builder
	for _, part := range candidate.Parts {
		if !truth(part["thought"]) {
			summary.WriteString(str(part["text"]))
		}
	}
	if summary.Len() == 0 || (candidate.FinishReason != "" && candidate.FinishReason != "STOP") {
		return nil, chunk.Usage, &protocol.Error{Status: 502, Code: "web_search_failed", Message: "Web search did not return a complete summary"}
	}
	// Offsets from the search summary do not refer to the agent's answer.
	chunks, _ := objects(candidate.GroundingMetadata["groundingChunks"])
	if err := s.mergeGrounding(Object{"webSearchQueries": []string{searchQuery}, "groundingChunks": append(s.groundingChunks(), chunks...)}); err != nil {
		return nil, chunk.Usage, err
	}
	for _, source := range chunks {
		web, _ := asObject(source["web"])
		if uri := str(web["uri"]); uri != "" {
			fmt.Fprintf(&summary, "\n%s: %s", str(web["title"]), uri)
		}
	}
	output := fmt.Sprintf("The search for %q returned the following summary:\n%s\n\nNote: Source URLs are HTTP redirects; check where they resolve if you need the direct link.", query, summary.String())
	response := Object{"name": call["name"], "id": call["id"], "response": Object{"output": output}}
	return Object{"role": "model", "parts": []Object{{"functionResponse": response}}}, chunk.Usage, nil
}
