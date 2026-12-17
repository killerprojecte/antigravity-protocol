package promptprofile

import (
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/responses"
)

func TestDetect(t *testing.T) {
	for _, tc := range []struct{ name, agent, origin, intro, want string }{
		{"opencode", "", "", "You are opencode, an interactive CLI tool.", "opencode"},
		{"opencode cli", "", "", "You are a coding agent running in the opencode CLI, a terminal interface.", "opencode"},
		{"pi", "", "", "You are a coding assistant running inside pi, a coding agent harness.", "pi"},
		{"omp", "", "", "You are omp's trusted coding assistant.\n# Engineering", "ohmypi"},
		{"dsh", "", "", "You are an AI agent powered by DeepSeek Harness.", "deepseek-harness"},
		{"codex", "", "", "You are Codex, a coding agent.", "codex"},
		{"claude", "", "", "<identity>\nYou are Claude Code, a coding assistant.", "claude-code"},
		{"product first", "OpenCode/1.0", "", "You are Codex.", "opencode"},
		{"pi product", "pi-coding-agent/1.2", "", "", "pi"},
		{"omp product", "oh-my-pi/1", "", "You are Pi.", "ohmypi"},
		{"dsh product", "dsh/1", "", "", "deepseek-harness"},
		{"originator", "OpenAI/JS 5", "codex_cli_rs", "", "codex"},
		{"claude product", "claude-cli/2 (external, cli)", "", "", "claude-code"},
		{"mixed products", "omp/1", "codex_cli_rs", "You are Pi.", ""},
		{"quoted", "SDK/2 (pi/1)", "", "Compare these:\nYou are Codex.\nYou are Pi.", ""},
		{"near name", "pipeline/1", "", "You are Pico, a bot.", ""},
		{"mention", "", "", "You are Codex integration support.", ""},
		{"model name", "", "", "You are an AI agent powered by DeepSeek V4.", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := responses.Request{Instructions: tc.intro, Input: "You are Pi.", Model: "codex"}
			if got := Detect(req, tc.agent, tc.origin); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDetectInstructionRoles(t *testing.T) {
	items := []responses.Object{
		{"role": "assistant", "content": "You are Codex."},
		{"role": "user", "content": "You are Claude Code."},
		{"type": "function_call_output", "role": "developer", "output": "You are Pi.", "content": "You are Pi."},
		{"role": "system", "content": "Read /work/opencode/CLAUDE.md"},
	}
	check := func(want string) {
		t.Helper()
		if got := Detect(responses.Request{Input: items}, "", ""); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	check("")
	items = append(items, responses.Object{"type": "message", "role": "developer", "content": []responses.Object{{"type": "input_text", "text": "You are Oh My Pi."}}})
	check("ohmypi")
	items = append(items, responses.Object{"role": "system", "content": "You are Codex."})
	check("")
}

func TestDetectCurrentOlderAndFutureVersions(t *testing.T) {
	for _, tc := range []struct{ agent, intro, want string }{
		{"codex_cli_rs/0.178.0", "You are Codex, an agent based on GPT-6.", "codex"},
		{"codex_cli_rs/0.1.0", "You are Codex, based on GPT-5.", "codex"},
		{"opencode/2.6.0", "", "opencode"},
		{"opencode/999.0.0", "", "opencode"},
		{"claude-cli/2.1.351", "", "claude-code"},
		{"", "You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK.", "claude-code"},
		{"", "You are Codex, an agent based on GPT-6.", "codex"},
		{"", "You are Codex", "codex"},
		{"", "You are omp's coding assistant!", "ohmypi"},
	} {
		if got := Detect(responses.Request{Instructions: tc.intro}, tc.agent, ""); got != tc.want {
			t.Errorf("agent=%q intro=%q: got %q, want %q", tc.agent, tc.intro, got, tc.want)
		}
	}
}

func TestDetectSplitIdentityAndProtectedProjectText(t *testing.T) {
	req := responses.Request{Input: []responses.Object{{"role": "developer", "content": []responses.Object{
		{"type": "input_text", "text": "You are a coding assistant running inside p"},
		{"type": "input_text", "text": "i, a coding agent harness. Help users inspect files, run commands, and modify code."},
	}}}}
	if got := Detect(req, "", ""); got != "pi" {
		t.Fatalf("split identity selected %q", got)
	}
	req.Input = []responses.Object{{"role": "developer", "content": []responses.Object{
		{"type": "input_text", "text": "<project_context>\n"},
		{"type": "input_text", "text": "You are Codex."},
		{"type": "input_text", "text": "\n</project_context>"},
	}}}
	if got := Detect(req, "", ""); got != "" {
		t.Fatalf("project quotation selected %q", got)
	}
}
