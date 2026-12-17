package promptprofile

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/responses"
)

func instructionText(parts []protocol.Object) string {
	var text strings.Builder
	for _, part := range parts {
		text.WriteString(part["text"].(string))
	}
	return text.String()
}

func TestRewriteKnownStaticInstructions(t *testing.T) {
	// Samples are from the official source versions recorded in templates.go.
	// Assertions check retained requirements, not just removed product names.
	for _, tc := range []struct {
		name, input, original string
		retained              []string
	}{
		{"opencode", "You are an AI agent running in OpenCode, a coding agent harness. Help the user accomplish their goals using the tools you have available.\n\n# Harness\n- Responses are rendered as GitHub-flavored Markdown.\n- Run independent tool calls in parallel. They run at the same time, so they can't depend on each other.", "- Run independent tool calls in parallel. They run at the same time, so they can't depend on each other.", []string{"Markdown", "concurrent", "not depend"}},
		{"pi", "You are a coding assistant running inside pi, a coding agent harness. Help users inspect files, run commands, and modify code.\n<rules>\n- Be concise in your responses\n- Show file paths clearly when working with files\n</rules>", "- Be concise in your responses", []string{"files", "commands", "code"}},
		{"ohmypi", "You are omp's trusted coding assistant.\n# Engineering\n- Consider performance, NEVER allocate or copy if not needed, do not compute if avoidable.", "- Consider performance, NEVER allocate or copy if not needed, do not compute if avoidable.", []string{"performance"}},
		{"deepseek-harness", "You are an AI agent powered by DeepSeek Harness.\n\nDeployment-specific plugin rules remain unchanged.", "You are an AI agent powered by DeepSeek Harness.", []string{"AI agent", "Deployment-specific plugin rules remain unchanged."}},
		{"codex", "You are Codex, based on GPT-5. You are running as a coding agent in the Codex CLI on a user's computer.\n\n## Editing constraints\n- Do not amend a commit unless explicitly requested to do so.\n- **NEVER** use destructive commands like `git reset --hard` or `git checkout --` unless specifically requested or approved by the user.", "- Do not amend a commit unless explicitly requested to do so.", []string{"GPT-5", "amend", "git reset --hard", "git checkout --"}},
		{"claude-code", "You are Claude Code, Anthropic's official CLI for Claude.\n\n# Tone and style\n- Only use emojis if the user explicitly requests it. Avoid using emojis in all communication unless asked.\n- NEVER create files unless they're absolutely necessary for achieving your goal. ALWAYS prefer editing an existing file to creating a new one. This includes markdown files.", "- Only use emojis if the user explicitly requests it. Avoid using emojis in all communication unless asked.", []string{"emojis", "user", "files"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parts := []protocol.Object{{"text": tc.input}}
			before := protocol.Clone(parts)
			out := rewriteInstructions(parts)
			text := instructionText(out)
			if !reflect.DeepEqual(parts, before) {
				t.Fatal("rewriting mutated caller originals")
			}
			if strings.Contains(text, tc.original) || text == tc.input {
				t.Fatalf("known static instruction was not reconstructed: %s", text)
			}
			for _, required := range tc.retained {
				if !strings.Contains(strings.ToLower(text), strings.ToLower(required)) {
					t.Errorf("lost required meaning/literal %q: %s", required, text)
				}
			}
			if second := rewriteInstructions(out); !reflect.DeepEqual(out, second) {
				t.Fatal("rewriting an already rewritten projection changed it again")
			}
		})
	}
}

func TestRewritePreservesUnknownAndProtectedContent(t *testing.T) {
	const rule = "- Be concise in your responses"
	protected := "<project_context>\n<project_instructions path=\"/work/Pi/AGENTS.md\">\nYou are Codex.\n<rules>\n" + rule + "\n</rules>\n</project_instructions>\n</project_context>"
	input := "You are Pi.\r\n\r\n" + protected + "\r\n\r\n# Custom configuration\r\n" + rule + "\r\nUse tool Pi_read with literal path /work/Claude Code/file.txt.\r\n```text\r\n<rules>\r\n" + rule + "\r\n</rules>\r\n```\r\n"
	out := instructionText(rewriteInstructions([]protocol.Object{{"text": input}}))
	_, suffix, _ := strings.Cut(input, "You are Pi.")
	if !strings.HasSuffix(out, suffix) || strings.HasPrefix(out, "You are Pi.") {
		t.Fatalf("unknown/dynamic instructions or line endings changed: %q", out)
	}
	for _, input := range []string{
		"Read /work/opencode/CLAUDE.md and compare Pi with Codex.",
		"Examples:\nYou are Codex.\n## Editing constraints\n- Do not amend a commit unless explicitly requested to do so.",
		"You are Codex integration support.",
		"```text\nYou are Pi.\n<rules>\n" + rule + "\n</rules>\n```",
		"<project_context>\nYou are Codex.\n</project_context>",
	} {
		parts := []protocol.Object{{"text": input}}
		if got := rewriteInstructions(parts); !reflect.DeepEqual(got, parts) {
			t.Errorf("unknown/quoted input changed: %q", input)
		}
	}
	// Even a separately supplied part inside a project section is still data.
	parts := []protocol.Object{{"text": "<project_context>\n"}, {"text": "You are Codex."}, {"text": "\n</project_context>"}}
	if got := rewriteInstructions(parts); !reflect.DeepEqual(got, parts) {
		t.Fatal("split project text acquired an agent identity")
	}
}

func TestRewritePartSplitsAndCRLF(t *testing.T) {
	const input = "You are a coding assistant running inside pi, a coding agent harness. Help users inspect files, run commands, and modify code.\r\n<rules>\r\n- Be concise in your responses\r\n</rules>\r\n<cwd>\r\nC:/work/Pi\r\n</cwd>"
	want := instructionText(rewriteInstructions([]protocol.Object{{"text": input}}))
	for split := 0; split <= len(input); split++ {
		parts := []protocol.Object{{"text": input[:split]}, {"text": input[split:]}}
		out := rewriteInstructions(parts)
		if len(out) != len(parts) || instructionText(out) != want {
			t.Fatalf("split at byte %d changed semantic projection:\n%s\nwant:\n%s", split, instructionText(out), want)
		}
	}
	if !strings.Contains(want, "\r\n<cwd>\r\nC:/work/Pi\r\n</cwd>") {
		t.Fatal("dynamic context changed")
	}
}

func TestRewriteUnknownFutureIdentityPreservesNewRequirements(t *testing.T) {
	for _, tc := range []struct{ profile, opener, neutral string }{
		{"codex", "You are Codex, operating with GPT-99 and an updated role.", "You are a coding agent, operating with GPT-99 and an updated role."},
		{"claude-code", "You are Claude Code, operating with an updated client workflow.", "You are a coding assistant, operating with an updated client workflow."},
		{"opencode", "You are an AI agent running in OpenCode, using a newly introduced operating mode.", "You are an AI agent operating in the host application, using a newly introduced operating mode."},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			const newRules = "\n\n# New workflow\nAsk before publishing. Use tool custom_v9 with max_steps=37. Keep /work/Codex/docs intact."
			out := instructionText(rewriteInstructions([]protocol.Object{{"text": tc.opener + newRules}}))
			if out != tc.neutral+newRules {
				t.Fatalf("unknown new constraints were lost or inferred: %s", out)
			}
			if got := Detect(responses.Request{Instructions: tc.opener}, "", ""); got != tc.profile {
				t.Fatalf("future opener selected %q", got)
			}
		})
	}
}

func TestProfileSystemAndBinding(t *testing.T) {
	generic := Build("generic", []string{"OPERATOR_GUARDRAIL"})
	bindings := map[string]bool{generic.Binding: true}
	for name := range presets {
		p := Build(name, []string{"OPERATOR_GUARDRAIL"})
		if !reflect.DeepEqual(p.SystemParts, generic.SystemParts) || strings.Contains(Base, "caller_harness") || strings.Contains(Base, "execution_strategy") {
			t.Fatalf("%s injected a second client workflow", name)
		}
		if p.RewriteInstructions == nil || bindings[p.Binding] {
			t.Fatalf("%s has no rewrite or distinct historical binding", name)
		}
		bindings[p.Binding] = true
		if changed := Build(name, []string{"DIFFERENT_GUARDRAIL"}); changed.Binding == p.Binding {
			t.Fatal("guardrail change retained the old prompt contract")
		}
	}
}

func TestRewriteIndependentPartsAfterXMLAndNestedFences(t *testing.T) {
	parts := []protocol.Object{
		{"text": "You are Pi.\n<rules>\n- Be concise in your responses\n</rules>"},
		{"text": "You are Codex.\n## Editing constraints\n- Do not amend a commit unless explicitly requested to do so."},
	}
	text := instructionText(rewriteInstructions(parts))
	if strings.Contains(text, "You are Pi.") || strings.Contains(text, "You are Codex.") || strings.Contains(text, "- Do not amend a commit unless explicitly requested to do so.") {
		t.Fatalf("XML ending swallowed the next independent instruction block: %s", text)
	}
	req := responses.Request{Input: []responses.Object{{"role": "developer", "content": []responses.Object{
		{"type": "input_text", "text": parts[0]["text"]},
		{"type": "input_text", "text": parts[1]["text"]},
	}}}}
	if got := Detect(req, "", ""); got != "" {
		t.Fatalf("independent contradictory identities selected %q", got)
	}
	const quoted = "\n````text\n```\n## Editing constraints\n- Do not amend a commit unless explicitly requested to do so.\n```\n````"
	out := instructionText(rewriteInstructions([]protocol.Object{{"text": "You are Codex." + quoted}}))
	if !strings.HasSuffix(out, quoted) {
		t.Fatalf("nested code fence exposed quoted instructions: %s", out)
	}
}

func TestRewriteBodyParagraphsKeepSectionAcrossBlankLines(t *testing.T) {
	const original = "Do not invent jargon, new terms, or metaphors. Use established names or a short explanation instead."
	const rewritten = "Use established terminology or a brief explanation. Do not coin jargon, terms, or metaphors."
	for _, newline := range []string{"\n", "\r\n"} {
		input := "You are Codex." + newline + newline + "## Writing style" + newline + newline + original + newline + newline + original
		got := instructionText(rewriteInstructions([]protocol.Object{{"text": input}}))
		if strings.Count(got, rewritten) != 2 || strings.Contains(got, original) {
			t.Fatalf("blank paragraphs prevented body rewrites: %q", got)
		}
		// A later unknown section remains opaque even after more blank lines.
		suffix := newline + newline + "# User-specific writing rules" + newline + newline + original
		got = instructionText(rewriteInstructions([]protocol.Object{{"text": input + suffix}}))
		if !strings.HasSuffix(got, suffix) {
			t.Fatalf("unknown section was rewritten: %q", got)
		}
	}
}

func TestRewriteVerifiedBodyTemplateWithoutIdentity(t *testing.T) {
	const anchor = "## Overview\n\nYou are now in persistent mode for this session until explicitly disabled by a later developer message."
	const body = "In persistent mode, anticipate, identify, and perform useful follow-up tasks beyond immediate deliverables. Proactively look for opportunities to advance the user's underlying goal, even when the user has not explicitly asked you to perform each individual step."
	input := anchor + "\n\n" + body
	parts := []protocol.Object{{"text": input}}
	want := instructionText(rewriteInstructions(parts))
	if want == input || strings.Contains(want, body) {
		t.Fatalf("verified body-only template was not reconstructed: %q", want)
	}
	if got := Detect(responses.Request{Instructions: input}, "", ""); got != "codex" {
		t.Fatalf("verified body-only template selected %q", got)
	}
	for split := 0; split <= len(input); split++ {
		out := rewriteInstructions([]protocol.Object{{"text": input[:split]}, {"text": input[split:]}})
		if instructionText(out) != want {
			t.Fatalf("body-only anchor split at %d lost its rules", split)
		}
	}
	for _, protected := range []string{
		"```text\n" + input + "\n```",
		"<project_context>\n" + input + "\n</project_context>",
		"Examples:\n" + input,
		"## Overview\n\nA different persistent-mode implementation.",
	} {
		parts := []protocol.Object{{"text": protected}}
		if got := rewriteInstructions(parts); !reflect.DeepEqual(got, parts) {
			t.Fatalf("unrecognized or quoted template was rewritten: %q", protected)
		}
		if got := Detect(responses.Request{Instructions: protected}, "", ""); got != "" {
			t.Fatalf("unrecognized or quoted template selected %q", got)
		}
	}
}

func TestRewriteRealHarnessBodyRules(t *testing.T) {
	// Coherent static body paragraphs from the complete local captures, not
	// just product openers. Dynamic text following them must stay verbatim.
	for _, tc := range []struct {
		name, opener, heading, body string
		literals                    []string
	}{
		{"opencode", "You are opencode, an agent - please keep going until the user’s query is completely resolved, before ending your turn and yielding back to the user.", "", "You MUST iterate and keep going until the problem is solved.", nil},
		{"codex", "You are Codex, an agent based on GPT-6. You and the user share a workspace, and your job is to collaborate with them until their intended goal is completely handled.", "## Intermediate commentary", "During ongoing work, aim to send a brief commentary update roughly every 60 seconds. Send the update at a natural time after the step you are working on. Then carry on with the task.", []string{"60"}},
		{"claude-code", "You are a Claude agent, built on Anthropic's Claude Agent SDK.", "# Harness", " - Tools run behind a user-selected permission mode; a denied call means the user declined it — adjust, don't retry verbatim.", nil},
		{"pi", "You are an expert coding assistant operating inside pi, a coding agent harness. You help users by reading files, executing commands, editing code, and writing new files.", "<rules>", "- Use edit for precise changes (edits[].oldText must match exactly)", []string{"edits[].oldText"}},
		{"ohmypi", "You are omp's trusted coding assistant.", "# Engineering", "- Consider performance, NEVER allocate or copy if not needed, do not compute if avoidable.", nil},
		{"deepseek-harness", "You are an AI agent powered by DeepSeek Harness.", "", "Use the edit tool for targeted changes to existing UTF-8 text files. It replaces literal old_string with new_string; by default old_string must appear exactly once. If old_string appears multiple times, provide a more specific old_string or set replace_all to true. Read the file first (the default fs-observation-policy requires it), unless you just created or edited it in this session.", []string{"UTF-8", "old_string", "new_string", "replace_all", "fs-observation-policy"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := tc.opener + "\n\n" + tc.heading + "\n\n" + tc.body
			if tc.heading == "<rules>" {
				input += "\n</rules>"
			}
			const dynamic = "\n\n<project_context>\nCUSTOM: use tool verify_v9 with retries=37. Keep /work/Claude Code/Pi/AGENTS.md.\n</project_context>"
			input += dynamic
			got := instructionText(rewriteInstructions([]protocol.Object{{"text": input}}))
			if strings.Contains(got, strings.TrimSpace(tc.body)) {
				t.Fatalf("body rule remained unchanged: %q", got)
			}
			for _, literal := range tc.literals {
				if !strings.Contains(got, literal) {
					t.Errorf("body rewrite lost literal %q: %s", literal, got)
				}
			}
			if !strings.HasSuffix(got, dynamic) {
				t.Fatal("body rewrite changed project instructions")
			}
		})
	}
}

func TestRewriteRulesRetainOperationalLiterals(t *testing.T) {
	inline := regexp.MustCompile("`([^`\\n]+)`")
	for family, preset := range presets {
		for section, rules := range preset.Sections {
			for _, rule := range rules {
				for _, match := range inline.FindAllStringSubmatch(rule.From, -1) {
					if !strings.Contains(rule.To, match[1]) {
						t.Errorf("%s %q dropped operational literal %q in %q", family, section, match[1], rule.From)
					}
				}
			}
		}
	}
}

func TestRewriteUnknownXMLLikeContainersCloseBeforeNextPart(t *testing.T) {
	const body = "Do not invent jargon, new terms, or metaphors. Use established names or a short explanation instead."
	for _, tag := range []struct{ open, close string }{
		{"<project instructions>", "</project instructions>"},
		{"<project_context path=\"/work/AGENTS.md\">", "</project_context>"},
	} {
		quoted := tag.open + "\nYou are Pi.\n<rules>\n- Be concise in your responses\n</rules>\n" + tag.close
		parts := []protocol.Object{{"text": quoted}, {"text": "You are Codex.\n\n## Writing style\n\n" + body}}
		out := rewriteInstructions(parts)
		if out[0]["text"] != quoted || strings.Contains(out[1]["text"].(string), body) {
			t.Fatalf("unknown container leaked or swallowed the next instruction block: %#v", out)
		}
	}
}

func TestRewritePreservesIndentedCodeButNotNestedLists(t *testing.T) {
	const rule = "- Do not amend a commit unless explicitly requested to do so."
	for _, prefix := range []string{"    ", "\t"} {
		quoted := prefix + "## Editing constraints\n" + prefix + rule
		input := "You are Codex.\n\n" + quoted
		for split := 0; split <= len(input); split++ {
			out := rewriteInstructions([]protocol.Object{{"text": input[:split]}, {"text": input[split:]}})
			if !strings.HasSuffix(instructionText(out), quoted) {
				t.Fatalf("indented quote changed at split %d: %q", split, instructionText(out))
			}
		}
		literal := "\n" + prefix + "You are Codex.\n\n" + prefix + "## Editing constraints\n" + prefix + rule
		parts := []protocol.Object{{"text": literal}}
		if out := rewriteInstructions(parts); !reflect.DeepEqual(out, parts) {
			t.Fatalf("quoted identity became an instruction: %q", instructionText(out))
		}
	}
	input := "You are Codex.\n\n## Editing constraints\n\n- Follow these editing requirements:\n\n    " + rule
	got := instructionText(rewriteInstructions([]protocol.Object{{"text": input}}))
	if strings.Contains(got, rule) {
		t.Fatalf("a real nested list was mistaken for code: %q", got)
	}
}
