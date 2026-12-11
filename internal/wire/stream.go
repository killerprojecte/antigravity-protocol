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

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

const maxSSEBlock = 256 << 20

func scanSSE(r io.Reader, consume func([]byte) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 1024), maxSSEBlock)
	var lines [][]byte
	size := 0
	emit := func() error {
		var data [][]byte
		for _, line := range lines {
			if bytes.HasPrefix(line, []byte("data:")) {
				v := line[5:]
				if len(v) > 0 && v[0] == ' ' {
					v = v[1:]
				}
				data = append(data, v)
			}
		}
		if len(data) == 0 && len(lines) > 0 && bytes.HasPrefix(bytes.TrimSpace(lines[0]), []byte("{")) {
			data = lines
		}
		payload := bytes.Join(data, []byte{'\n'})
		lines = nil
		size = 0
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

func parseChunk(raw []byte, route string) (protocol.Chunk, bool, error) {
	var check protocol.Object
	if err := json.Unmarshal(raw, &check); err != nil {
		return protocol.Chunk{}, false, fmt.Errorf("invalid native SSE JSON: %w", err)
	}
	if e := object(check["error"]); e != nil {
		status := int(number(e["code"]))
		if status < 400 || status > 599 {
			status = 502
		}
		return protocol.Chunk{}, false, &protocol.Error{Status: status, Code: str(e["status"]), Message: str(e["message"])}
	}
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
		chunk.Candidates = append(chunk.Candidates, c)
	}
	if usage := object(resp["usageMetadata"]); usage != nil {
		prompt, cache := nonnegative(usage["promptTokenCount"]), nonnegative(usage["cachedContentTokenCount"])
		if prompt < cache {
			prompt = cache
		}
		thoughts, text := nonnegative(usage["thoughtsTokenCount"]), nonnegative(usage["candidatesTokenCount"])
		chunk.Usage = &protocol.Usage{InputTokens: prompt, CachedTokens: cache, OutputTokens: thoughts + text, ReasoningTokens: thoughts, TotalTokens: prompt + thoughts + text}
	}
	if feedback := object(resp["promptFeedback"]); len(chunk.Candidates) == 0 && feedback != nil {
		reason := str(feedback["blockReason"])
		if reason != "" && reason != "BLOCK_REASON_UNSPECIFIED" {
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
	resp, err := c.do(ctx, http.MethodPost, target, raw, true)
	if err != nil {
		return err
	}
	if resp.StatusCode != 200 {
		return responseError(resp)
	}
	defer resp.Body.Close()
	return scanSSE(&idleReader{ReadCloser: resp.Body, idle: c.opts.IdleTimeout}, func(data []byte) error {
		chunk, present, err := parseChunk(data, c.opts.Route)
		if err != nil {
			return err
		}
		if !present {
			return nil
		}
		return consume(chunk)
	})
}

// Generate maintains checkpoints without replaying uncheckpointed emitted
// content. Normal EOF closes a leg; [DONE] is deliberately not an Antigravity
// sentinel. Downstream is free to use the OpenAI Responses completion lifecycle.
func (c *Client) Generate(ctx context.Context, request *protocol.GenerateRequest, consume func(protocol.Chunk) error) (*protocol.Usage, error) {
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
	continuations, midRetries, initialRetries := 0, 0, 0
	var priorThought, priorText, pinnedInput, pinnedCache int64
	var finalUsage *protocol.Usage
	maxOutput := number(request.GenerationConfig["maxOutputTokens"])
	if maxOutput == 0 {
		maxOutput = int64(request.Model.MaxOutputTokens)
	}
	anyReceived := false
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
		hasCheckpoint, uncheckpointed, received := false, false, false
		finish, suppressed := "", false
		callbackErr := false
		err = c.streamLeg(ctx, raw, func(chunk protocol.Chunk) error {
			received = true
			anyReceived = true
			if chunk.Usage != nil {
				legThought = chunk.Usage.ReasoningTokens
				legText = chunk.Usage.OutputTokens - legThought
				if firstLeg {
					pinnedInput = chunk.Usage.InputTokens
					pinnedCache = chunk.Usage.CachedTokens
				}
				usage := *chunk.Usage
				usage.InputTokens = pinnedInput
				usage.CachedTokens = pinnedCache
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
			}
			if len(chunk.Candidates) > 0 {
				candidate := &chunk.Candidates[0]
				if candidate.FinishReason != "" {
					finish = candidate.FinishReason
					if c.opts.Route == "ccpa" && (finish == "CONTINUATION" || finish == "MAX_TOKENS") && hasCheckpoint && !uncheckpointed && continuations < c.opts.MaxContinuations && (maxOutput <= 0 || priorThought+priorText+legThought+legText < maxOutput) {
						candidate.FinishReason = ""
						suppressed = true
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
			if !anyReceived && initialRetries < c.opts.MaxRetries {
				if delay, retry := retryDelay(err, initialRetries+1); retry {
					initialRetries++
					if waitErr := pause(ctx, delay); waitErr != nil {
						return finalUsage, waitErr
					}
					continue
				}
			}
			var remote *protocol.Error
			resourceExhausted := errors.As(err, &remote) && (remote.Status == 429 || remote.Code == "RESOURCE_EXHAUSTED")
			terminal := finish != "" && !suppressed
			if c.opts.Route == "ccpa" && !uncheckpointed && continuation != "" && !terminal && c.opts.MaxContinuations > 0 && continuations <= c.opts.MaxContinuations && midRetries < c.opts.MaxRetries && !resourceExhausted {
				if delay, retry := retryDelay(err, midRetries+1); retry {
					midRetries++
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
		if !received {
			return finalUsage, &protocol.Error{Status: 502, Code: "EMPTY_UPSTREAM_STREAM", Message: "upstream closed the stream without a response"}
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

// Endpoint returns the selected native inference URL without exposing tokens.
func (c *Client) Endpoint() string {
	if c.opts.Route == "aicode" {
		return strings.TrimRight(c.opts.AICodeURL, "/") + "/v1alpha:streamGenerateContent?alt=sse"
	}
	return c.base + "/v1internal:streamGenerateContent?alt=sse"
}
