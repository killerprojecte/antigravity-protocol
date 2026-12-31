package wire

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/trace"
)

const maxSSEBlock = 256 << 20

func scanSSE(r io.Reader, route string, consume func([]byte) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 1024), maxSSEBlock)
	var lines [][]byte
	size := 0
	emit := func() error {
		var data [][]byte
		event := ""
		for _, line := range lines {
			if bytes.HasPrefix(line, []byte("data:")) {
				v := bytes.TrimSpace(line[5:])
				// CLI 1.5.28 has separate receivers: CCPA joins all data
				// lines, while the legacy AICode receiver keeps the last one.
				if route == "aicode" {
					data = nil
				}
				data = append(data, v)
			} else if bytes.HasPrefix(line, []byte("event:")) {
				event = string(bytes.TrimSpace(line[6:]))
			}
		}
		payload := bytes.Join(data, []byte{'\n'})
		block := bytes.TrimSpace(bytes.Join(lines, []byte{'\n'}))
		lines = nil
		size = 0
		if len(payload) == 0 && event == "" && bytes.HasPrefix(block, []byte("{")) {
			// A bare JSON block is only an in-band HTTP-style error. It
			// must not become a GenerateContentResponse without data:.
			return inBandError(block)
		}
		if len(bytes.TrimSpace(payload)) == 0 {
			return nil
		}
		return consume(payload)
	}
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		size += len(line) + 1
		if size > maxSSEBlock {
			return fmt.Errorf("native SSE block exceeds 256 MiB")
		}
		if len(line) == 0 {
			if err := emit(); err != nil {
				return err
			}
		} else {
			lines = append(lines, line)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return emit()
}

func inBandError(raw []byte) error {
	var envelope struct {
		Error struct {
			Code    int    `json:"code"`
			Status  string `json:"status"`
			Message string `json:"message"`
			Details any    `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("decoding in-band SSE JSON error: %w", err)
	}
	e := envelope.Error
	status := e.Code
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	if rejection := locationRejection(status, e.Status, array(e.Details)); rejection != nil {
		return rejection
	}
	if e.Code == 0 && e.Status == "" && e.Message == "" {
		return nil
	}
	return &protocol.Error{Status: status, Code: e.Status, Message: e.Message}
}

func parseChunk(raw []byte, route string) (protocol.Chunk, bool, error) {
	name := ccpaResponse
	if route == "aicode" {
		name = aicodeResponse
	}
	obj, present, err := decodeMessage(name, raw)
	if err != nil || !present {
		return protocol.Chunk{}, present, err
	}
	resp := obj
	if route != "aicode" {
		resp = object(obj["response"])
	}
	chunk := protocol.Chunk{Raw: obj, ResponseID: str(resp["responseId"]), ModelVersion: str(resp["modelVersion"])}
	for _, value := range array(resp["candidates"]) {
		candidate := object(value)
		c := protocol.Candidate{Index: int(number(candidate["index"])), FinishReason: enumString(candidate["finishReason"])}
		for _, part := range array(object(candidate["content"])["parts"]) {
			if p := object(part); p != nil {
				c.Parts = append(c.Parts, p)
			}
		}
		if gm := object(candidate["groundingMetadata"]); gm != nil {
			c.GroundingMetadata = gm
		}
		chunk.Candidates = append(chunk.Candidates, c)
	}
	if usage := object(resp["usageMetadata"]); usage != nil {
		prompt, cache := nonnegative(usage["promptTokenCount"]), nonnegative(usage["cachedContentTokenCount"])
		if prompt < cache {
			prompt = cache
		}
		thoughts, text := nonnegative(usage["thoughtsTokenCount"]), nonnegative(usage["candidatesTokenCount"])
		chunk.Usage = &protocol.Usage{InputTokens: prompt, CachedTokens: cache, OutputTokens: thoughts + text, ReasoningTokens: thoughts, TotalTokens: prompt + thoughts + text}
		// Writes are a breakdown of the prompt, not additional input. A
		// reported zero (proto3 omits tokenCount) differs from no details.
		if details := array(usage["cacheWriteTokensDetails"]); len(details) > 0 {
			var written int64
			for _, detail := range details {
				written += nonnegative(object(detail)["tokenCount"])
			}
			chunk.Usage.CacheWriteTokens = &written
		}
	}
	if feedback := object(resp["promptFeedback"]); len(chunk.Candidates) == 0 && feedback != nil {
		reason := enumString(feedback["blockReason"])
		if reason != "" && reason != "0" && reason != "BLOCK_REASON_UNSPECIFIED" && reason != "BLOCKED_REASON_UNSPECIFIED" {
			chunk.Candidates = []protocol.Candidate{{Index: 0, FinishReason: "SAFETY"}}
		}
	}
	return chunk, true, nil
}

func firstCheckpoint(chunk protocol.Chunk, route string) string {
	if route == "aicode" {
		return ""
	}
	resp := object(chunk.Raw["response"])
	candidates := array(resp["candidates"])
	if len(candidates) == 0 {
		return ""
	}
	return str(object(candidates[0])["continuationToken"])
}

func (c *Client) streamLeg(ctx context.Context, raw []byte, consume func(protocol.Chunk) error) error {
	target := c.base + "/v1internal:streamGenerateContent?alt=sse"
	if c.opts.Route == "aicode" {
		target = c.opts.AICodeURL + "/v1alpha:streamGenerateContent?alt=sse"
	}
	// One idle budget covers dispatch through response headers, including
	// transport replays. Each blocking body read gets a fresh budget.
	legCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := c.opts.IdleTimeout
	timer := time.AfterFunc(idle, func() { cancel(&idleError{}) })
	resp, err := c.do(legCtx, http.MethodPost, target, raw, true)
	if !timer.Stop() {
		if resp != nil {
			resp.Body.Close()
		}
		return &idleError{}
	}
	if err != nil {
		return err
	}
	resp.Body = &idleReader{ReadCloser: resp.Body, idle: idle, timer: timer}
	if resp.StatusCode != 200 {
		return responseError(resp)
	}
	defer resp.Body.Close()
	err = scanSSE(resp.Body, c.opts.Route, func(data []byte) error {
		if recorder := trace.FromContext(ctx); recorder != nil {
			recorder.Record("gemini_response_packet", map[string]any{"url": target, "route": c.opts.Route}, data)
		}
		chunk, present, err := parseChunk(data, c.opts.Route)
		if err != nil {
			return err
		}
		if !present {
			return nil
		}
		return consume(chunk)
	})
	if err != nil {
		if recorder := trace.FromContext(ctx); recorder != nil {
			recorder.Record("gemini_stream_error", map[string]any{"url": target, "route": c.opts.Route, "error": err.Error()}, nil)
		}
	}
	return err
}

// CCPA bills the routed model, which can differ from the public alias.
// AICode sends only an experience; prefer its actual returned model version.
func (c *Client) routedModel(model, version string) string {
	if c.opts.Route != "aicode" {
		return model
	}
	if version != "" {
		return version
	}
	return aicodeExperience
}

// Generate maintains checkpoints without replaying uncheckpointed emitted
// content. Normal EOF closes a leg; [DONE] is deliberately not an Antigravity
// sentinel. Downstream is free to use the OpenAI Responses completion lifecycle.
func (c *Client) Generate(ctx context.Context, request *protocol.GenerateRequest, consume func(protocol.Chunk) error) (finalUsage *protocol.Usage, resultErr error) {
	if request == nil {
		return nil, fmt.Errorf("missing generation request")
	}
	if err := c.prepare(ctx); err != nil {
		return nil, err
	}
	if consume == nil {
		consume = func(protocol.Chunk) error { return nil }
	}
	continuation := ""
	continuations, midRetries := 0, 0
	var priorThought, priorText, pinnedInput, pinnedCache int64
	var pinnedWrite *int64
	model := ccpaModelID(request.Model)
	var modelVersion string
	for _, tool := range request.Tools {
		if tool["googleSearch"] != nil {
			ctx = c.withSearchTrace(ctx, "inline", model)
			defer func() { logSearch(ctx, modelVersion, finalUsage, resultErr) }()
			break
		}
	}
	inputPinned := false
	maxOutputValue, explicitMaxOutput := request.GenerationConfig["maxOutputTokens"]
	maxOutput := number(maxOutputValue)
	if !explicitMaxOutput {
		maxOutput = int64(request.Model.MaxOutputTokens)
		if maxOutput == 0 {
			maxOutput = 16384 // Same request default as nativeInner.
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return finalUsage, err
		}
		raw, err := c.buildRequest(request, continuation)
		if err != nil {
			return finalUsage, err
		}
		var legThought, legText, checkpointThought, checkpointText int64
		firstLeg := continuation == "" && continuations == 0 && midRetries == 0
		hasCheckpoint, uncheckpointed, sawCandidate := false, false, false
		finish, suppressed := "", false
		callbackErr := false
		err = c.streamLeg(ctx, raw, func(chunk protocol.Chunk) error {
			if chunk.ModelVersion != "" {
				modelVersion = chunk.ModelVersion
			}
			chunk.RoutedModel = c.routedModel(model, modelVersion)
			if chunk.Usage != nil {
				legThought = chunk.Usage.ReasoningTokens
				legText = chunk.Usage.OutputTokens - legThought
				if firstLeg {
					pinnedInput = chunk.Usage.InputTokens
					pinnedCache = chunk.Usage.CachedTokens
					if chunk.Usage.CacheWriteTokens != nil {
						pinnedWrite = chunk.Usage.CacheWriteTokens
					}
					inputPinned = true
				}
				usage := *chunk.Usage
				if inputPinned {
					usage.InputTokens = pinnedInput
					usage.CachedTokens = pinnedCache
					usage.CacheWriteTokens = pinnedWrite
				}
				usage.ReasoningTokens = priorThought + legThought
				usage.OutputTokens = priorThought + priorText + legThought + legText
				usage.TotalTokens = usage.InputTokens + usage.OutputTokens
				chunk.Usage = &usage
				copy := usage
				finalUsage = &copy
			}
			token := firstCheckpoint(chunk, c.opts.Route)
			if token != "" {
				if token != continuation {
					midRetries = 0
				}
				continuation = token
				hasCheckpoint = true
				uncheckpointed = false
				checkpointThought = legThought
				checkpointText = legText
			} else if len(chunk.Candidates) > 0 && len(chunk.Candidates[0].Parts) > 0 {
				uncheckpointed = true
				if suppressed && chunk.Candidates[0].FinishReason == "" {
					// A later content delta invalidates an earlier provisional
					// continuation marker. Native accepts a clean EOF here.
					finish, suppressed = "", false
				}
			}
			if chunk.Usage != nil && hasCheckpoint && !uncheckpointed {
				checkpointThought = legThought
				checkpointText = legText
			}
			if len(chunk.Candidates) > 0 {
				sawCandidate = true
				candidate := &chunk.Candidates[0]
				if candidate.FinishReason != "" {
					finish = candidate.FinishReason
					suppressed = false
					if c.opts.Route == "ccpa" && (finish == "CONTINUATION" || finish == "MAX_TOKENS") && hasCheckpoint && !uncheckpointed && continuations < c.opts.MaxContinuations && (maxOutput <= 0 || priorThought+priorText+legThought+legText < maxOutput) {
						candidate.FinishReason = ""
						suppressed = true
					} else if c.opts.Route == "ccpa" && finish == "CONTINUATION" {
						// The native codec maps an unresumable CONTINUATION to
						// an output-limit stop, including a missing checkpoint.
						candidate.FinishReason = "MAX_TOKENS"
					}
				}
			}
			if err := consume(chunk); err != nil {
				callbackErr = true
				return err
			}
			return nil
		})
		if callbackErr {
			return finalUsage, err
		}
		if ctx.Err() != nil {
			return finalUsage, ctx.Err()
		}
		if err != nil {
			// Initial failures belong to the external agent executor. Native
			// wire recovery only resumes a committed continuation checkpoint.
			if c.opts.Route == "ccpa" && continuations > 0 && !uncheckpointed && continuationBudgetExhausted(err) {
				if emitErr := consume(protocol.Chunk{Candidates: []protocol.Candidate{{Index: 0, FinishReason: "MAX_TOKENS"}}, Usage: finalUsage}); emitErr != nil {
					return finalUsage, emitErr
				}
				return finalUsage, nil
			}
			var remote *protocol.Error
			// CLI 1.5.32 also recognizes this hard quota message when the
			// provider omits structured status/code metadata.
			resourceExhausted := errors.As(err, &remote) && (remote.Status == 429 || remote.Code == "RESOURCE_EXHAUSTED" || strings.Contains(strings.ToLower(remote.Message), "third-party quota reached"))
			terminal := finish != "" && !suppressed
			if c.opts.Route == "ccpa" && !uncheckpointed && continuation != "" && !terminal && c.opts.MaxContinuations > 0 && continuations <= c.opts.MaxContinuations && midRetries < c.opts.MaxRetries && !resourceExhausted {
				if delay, retry := retryDelay(err, midRetries+1); retry {
					midRetries++
					continuations++
					priorThought += checkpointThought
					priorText += checkpointText
					if waitErr := pause(ctx, delay); waitErr != nil {
						return finalUsage, waitErr
					}
					continue
				}
			}
			return finalUsage, err
		}
		if !sawCandidate {
			// Original's outer executor handles this with its empty-output
			// hook. A protocol gateway returns an error for its caller's
			// harness instead of inventing a completed empty result.
			return finalUsage, &protocol.Error{Status: 502, Code: "EMPTY_UPSTREAM_STREAM", Message: "upstream closed the stream without a candidate"}
		}
		canContinue := c.opts.Route == "ccpa" && hasCheckpoint && continuation != "" && !uncheckpointed && continuations < c.opts.MaxContinuations && (finish == "CONTINUATION" || finish == "MAX_TOKENS") && (maxOutput <= 0 || priorThought+priorText+legThought+legText < maxOutput)
		if canContinue {
			priorThought += legThought
			priorText += legText
			continuations++
			continue
		}
		if suppressed {
			if err := consume(protocol.Chunk{Candidates: []protocol.Candidate{{Index: 0, FinishReason: "MAX_TOKENS"}}, Usage: finalUsage}); err != nil {
				return finalUsage, err
			}
		}
		return finalUsage, nil
	}
}

// The native continuation orchestrator treats only these provider errors as a
// terminal output budget, not a general 400/429 failure. Message checks come
// from 1.5.28 isContinuationBudgetExhaustedError, backed by isolated captures.
func continuationBudgetExhausted(err error) bool {
	var remote *protocol.Error
	if !errors.As(err, &remote) {
		return false
	}
	if remote.Code != "INVALID_ARGUMENT" && remote.Code != "OUT_OF_RANGE" && !(remote.Code == "" && remote.Status == http.StatusBadRequest) {
		return false
	}
	message := strings.ToLower(remote.Message)
	return (strings.Contains(message, "max_output_tokens") && strings.Contains(message, "has already been exhausted")) ||
		strings.Contains(message, "the input token count exceeds the maximum number of tokens allowed") ||
		strings.Contains(message, "more than the max tokens limit allowed")
}

// Endpoint returns the selected native inference URL without exposing tokens.
func (c *Client) Endpoint() string {
	if c.opts.Route == "aicode" {
		return strings.TrimRight(c.opts.AICodeURL, "/") + "/v1alpha:streamGenerateContent?alt=sse"
	}
	return c.base + "/v1internal:streamGenerateContent?alt=sse"
}
