package promptprofile

import (
	"strings"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
)

const AutoProfile = "auto"

// Match product tokens, not arbitrary mentions in the OS or SDK suffix.
func productProfile(value string) string {
	product, _, _ := strings.Cut(strings.TrimSpace(value), "/")
	switch strings.ToLower(product) {
	case "opencode", "opencode-cli":
		return "opencode"
	case "pi", "pi-coding-agent":
		return "pi"
	case "omp", "oh-my-pi", "ohmypi":
		return "ohmypi"
	case "dsh", "deepseek-harness":
		return "deepseek-harness"
	case "codex", "codex_cli_rs", "codex-cli", "codex-tui", "codex_exec", "codex_desktop", "codex_vscode":
		return "codex"
	case "claude-code", "claude-cli":
		return "claude-code"
	}
	return ""
}

// Detect selects a compatibility binding, not permissions or tool availability.
// The instruction scanner shares rewriting's protected-content boundaries.
func Detect(req responses.Request, userAgent, originator string) string {
	ua, origin := productProfile(userAgent), productProfile(originator)
	if ua != "" && origin != "" && ua != origin {
		return ""
	}
	if ua != "" {
		return ua
	}
	if origin != "" {
		return origin
	}
	var parts []protocol.Object
	for text := range req.InstructionTexts() {
		parts = append(parts, protocol.Object{"text": text})
	}
	_, families := rewriteProjection(parts)
	match := ""
	for _, name := range families {
		if match != "" && match != name {
			return ""
		}
		match = name
	}
	return match
}
