// Package clientconfig emits provider configuration for Responses clients. It
// accepts an environment variable name, never a gateway API-key value.
package clientconfig

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

type Options struct {
	Client    string
	BaseURL   string
	APIKeyEnv string
	Model     protocol.Model
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func Generate(opts Options) ([]byte, error) {
	if opts.APIKeyEnv == "" {
		opts.APIKeyEnv = "AGP_API_KEY"
	}
	if !envName.MatchString(opts.APIKeyEnv) {
		return nil, errors.New("API key environment variable name is invalid")
	}
	if opts.Model.ID == "" || strings.ContainsAny(opts.Model.ID, "\r\n\x00#") {
		return nil, errors.New("a valid model ID is required")
	}
	base, err := normalizeBase(opts.BaseURL)
	if err != nil {
		return nil, err
	}
	m := opts.Model
	name := m.Name
	if name == "" {
		name = m.ID
	}
	contextWindow := m.MaxInputTokens
	if contextWindow <= 0 {
		contextWindow = 128000
	}
	maxTokens := m.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = 16384
	}
	input := []string{"text"}
	if images, _ := m.Raw["supportsImages"].(bool); images {
		input = append(input, "image")
	}
	var document protocol.Object
	switch opts.Client {
	case "pi":
		model := protocol.Object{"id": m.ID, "name": name, "reasoning": m.SupportsThinking, "input": input, "contextWindow": contextWindow, "maxTokens": maxTokens, "cost": protocol.Object{"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0}}
		if m.SupportsThinking {
			// Pi's default "off" otherwise becomes effort=none. The pinned native
			// profile keeps thinking enabled for models that support it.
			model["thinkingLevelMap"] = protocol.Object{"off": nil, "minimal": "minimal", "low": "low", "medium": "medium", "high": "high", "xhigh": "xhigh", "max": "max"}
		}
		document = protocol.Object{"$schema": "https://pi.dev/schemas/models.schema.json", "providers": protocol.Object{"antigravity": protocol.Object{
			"name": "Antigravity Protocol", "baseUrl": base, "api": "openai-responses", "apiKey": "$" + opts.APIKeyEnv, "authHeader": true,
			"compat": protocol.Object{"supportsDeveloperRole": true, "supportsStrictMode": false, "supportsOpenAIGrammarTools": false, "supportsLongCacheRetention": false, "supportsMidConvoEffort": false, "supportsMaxOutputTokens": true, "supportsAdditionalTools": false, "supportsToolSearch": false, "supportsExplicitPromptCacheMode": false, "sessionAffinityFormat": "openai"},
			"models": []any{model},
		}}}
	case "opencode":
		reasoning := protocol.Object{"supported": m.SupportsThinking}
		if m.SupportsThinking {
			reasoning["effort"] = []string{"minimal", "low", "medium", "high", "xhigh", "max"}
		}
		document = protocol.Object{"$schema": "https://opencode.ai/config.json", "model": "antigravity/" + m.ID, "providers": protocol.Object{"antigravity": protocol.Object{
			"name": "Antigravity Protocol", "package": "@opencode/ai/providers/openai", "env": []string{opts.APIKeyEnv},
			"settings": protocol.Object{"baseURL": base, "apiKey": "{env:" + opts.APIKeyEnv + "}"},
			"models":   protocol.Object{m.ID: protocol.Object{"name": name, "modelID": m.ID, "limit": protocol.Object{"context": contextWindow, "output": maxTokens}, "capabilities": protocol.Object{"tools": true, "input": input, "output": []string{"text"}, "temperature": false, "reasoning": reasoning}}},
		}}}
	case "opencode-v1":
		document = protocol.Object{"$schema": "https://opencode.ai/config.json", "model": "antigravity/" + m.ID, "provider": protocol.Object{"antigravity": protocol.Object{
			"name": "Antigravity Protocol", "npm": "@ai-sdk/openai", "env": []string{opts.APIKeyEnv}, "options": protocol.Object{"baseURL": base, "apiKey": "{env:" + opts.APIKeyEnv + "}"},
			"models": protocol.Object{m.ID: protocol.Object{"name": name, "reasoning": m.SupportsThinking, "tool_call": true, "temperature": false, "attachment": len(input) > 1, "limit": protocol.Object{"context": contextWindow, "output": maxTokens}, "modalities": protocol.Object{"input": input, "output": []string{"text"}}}},
		}}}
	default:
		return nil, errors.New("client must be pi, opencode, or opencode-v1")
	}
	b, err := json.MarshalIndent(document, "", "  ")
	return append(b, '\n'), err
}

func normalizeBase(value string) (string, error) {
	if value == "" {
		value = "http://127.0.0.1:8787/v1"
	}
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("base URL must be an HTTP(S) API base without credentials, query, or fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(u.Path, "/responses") {
		return "", errors.New("base URL must end at /v1, not /responses")
	}
	if !strings.HasSuffix(u.Path, "/v1") {
		u.Path += "/v1"
	}
	return u.String(), nil
}
