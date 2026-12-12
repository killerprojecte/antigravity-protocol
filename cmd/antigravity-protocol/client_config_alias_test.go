package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/wire"
)

// The original selector's compatibility map names native flash-low "medium".
// Generate real CLI configs, then resolve the model they would send back to the
// gateway. Merely asserting that the generated JSON contains "medium" misses
// the native-ID/user-facing-slug collision.
func TestClientConfigPreservesFixedCompatibilityAlias(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1internal:listExperiments":
			fmt.Fprint(w, `{}`)
		case "/v1internal:loadCodeAssist":
			fmt.Fprint(w, `{"cloudaicompanionProject":"fixture-project","currentTier":{"id":"standard-tier"},"paidTier":{"id":"paid-tier"}}`)
		case "/v1internal:fetchAvailableModels":
			fmt.Fprint(w, `{"models":{"gemini-3.5-flash-extra-low":{"displayName":"Fixture Low","model":"MODEL_PLACEHOLDER_M527","supportsThinking":true,"thinkingLevel":1,"maxTokens":100000,"maxOutputTokens":8192},"gemini-3.5-flash-low":{"displayName":"Fixture Medium","model":"MODEL_PLACEHOLDER_M526","supportsThinking":true,"thinkingLevel":2,"maxTokens":100000,"maxOutputTokens":8192}},"defaultAgentModelId":"gemini-3.5-flash-extra-low","agentModelSorts":[{"displayName":"Fixture","groups":[{"displayName":"Fixture","modelIds":["gemini-3.5-flash-extra-low","gemini-3.5-flash-low"]}]}]}`)
		default:
			t.Errorf("unexpected endpoint: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	dir := t.TempDir()
	cfg := config.Defaults()
	cfg.StateDir = dir
	cfg.CloudCodeURL = upstream.URL
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := invoke(t, []string{"--config", path, "accounts", "import", "--file", "-", "--default"}, `{"token":{"access_token":"fixture-access","refresh_token":"fixture-refresh"},"auth_method":"consumer","project_id":"fixture-project","id_token_email":"fixture@example.test"}`); err != nil {
		t.Fatal(err)
	}
	models, err := fetchModels(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	var family protocol.Model
	for _, m := range models {
		if m.ID == "gemini-3.5-flash" {
			family = m
		}
	}
	if family.ID == "" {
		t.Fatal("compatibility family missing")
	}
	const requested = "gemini-3.5-flash-medium"
	for _, client := range []string{"pi", "opencode", "opencode-v1"} {
		t.Run(client, func(t *testing.T) {
			text, _, err := invoke(t, []string{"--config", path, "client-config", "--client", client, "--model", requested}, "")
			if err != nil {
				t.Fatal(err)
			}
			var out map[string]any
			if err = json.Unmarshal([]byte(text), &out); err != nil {
				t.Fatal(err)
			}
			root := "providers"
			if client == "opencode-v1" {
				root = "provider"
			}
			provider := out[root].(map[string]any)["antigravity"].(map[string]any)
			id := ""
			if client == "pi" {
				m := provider["models"].([]any)[0].(map[string]any)
				id = m["id"].(string)
				if m["thinkingLevelMap"].(map[string]any)["medium"] != "medium" {
					t.Fatal("fixed medium control lost")
				}
			} else {
				for key := range provider["models"].(map[string]any) {
					id = key
				}
			}
			if id != requested {
				t.Fatalf("configuration changed public address: %q", id)
			}
			for _, effort := range []string{"", "medium"} {
				selected, err := wire.ResolveThinkingVariant(family, id, effort)
				if err != nil || selected.ID != "gemini-3.5-flash-low" || selected.ThinkingLevel != 2 {
					t.Fatalf("generated config selects wrong native variant: %#v %v", selected, err)
				}
			}
		})
	}
}
