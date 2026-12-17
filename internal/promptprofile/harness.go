package promptprofile

import (
	"regexp"
	"strings"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// Changing parsing or matching semantics changes the effective prompt contract.
// Template text itself is included in the profile binding by Build.
const rewriteVersion = "static-sections-v2"

// ClientProfile permits explicit per-request selection on a shared gateway.
const ClientProfile = "client"

func ValidProfile(name string) bool {
	_, ok := presets[name]
	return ok || name == "" || name == "generic" || name == ClientProfile || name == AutoProfile
}

type textEdit struct {
	start, end int
	text       string
}

// rewriteInstructions operates on the outbound projection only. Matching uses
// actual text, never a product header. Parts may split a static identity or rule;
// edits spanning parts are emitted in the first affected part, without joining
// or otherwise changing untouched parts.
func rewriteInstructions(parts []protocol.Object) []protocol.Object {
	out, _ := rewriteProjection(parts)
	return out
}

// Detection shares the same boundaries as rewriting, so a quoted identity in
// project instructions cannot select a different historical profile.
func rewriteProjection(parts []protocol.Object) ([]protocol.Object, []string) {
	out := protocol.Clone(parts)
	var input strings.Builder
	starts := make([]int, len(parts)+1)
	boundaries := make(map[int]bool, len(parts))
	for i, part := range parts {
		starts[i] = input.Len()
		boundaries[input.Len()] = true
		input.WriteString(part["text"].(string))
	}
	starts[len(parts)] = input.Len()
	text := input.String()
	quoted, quotedIndex := indentedCodeRanges(text), 0
	var edits []textEdit
	var families []string
	family, section, opaqueEnd, opaqueFullEnd, fence := "", "", "", "", ""
	for pos := 0; pos < len(text); {
		for quotedIndex < len(quoted) && quoted[quotedIndex].end <= pos {
			quotedIndex++
		}
		if quotedIndex < len(quoted) && quoted[quotedIndex].start <= pos {
			pos = quoted[quotedIndex].end
			continue
		}
		// An independently supplied instruction can start a different template.
		// A recognized opener can span parts, so consume it before line parsing.
		if boundaries[pos] && opaqueEnd == "" && fence == "" {
			if name, edit, ok := matchIdentity(text, pos, boundaries); ok {
				family, section = name, ""
				families = append(families, name)
				edits = append(edits, edit)
				pos = edit.end
				continue
			}
			if name := matchTemplateAnchor(text, pos, boundaries); name != "" {
				family, section = name, ""
				families = append(families, name)
			}
		}
		end := pos
		for end < len(text) && text[end] != '\n' {
			end++
		}
		// Parts are independently supplied instruction blocks, except when a
		// known heading itself was split across them. Literal rules can still
		// span boundaries because matching reads the complete source text.
		fullLine := strings.TrimSpace(text[pos:end])
		_, knownHeading := presets[family].Sections[fullLine]
		knownHeading = fullLine != "" && knownHeading
		minimumEnd := pos + 1
		contentStart := pos + len(text[pos:end]) - len(strings.TrimLeft(text[pos:end], " \t"))
		if strings.HasPrefix(fullLine, "<") {
			if closing := strings.IndexByte(text[contentStart:end], '>'); closing >= 0 {
				minimumEnd = contentStart + closing + 1
			}
		} else if strings.HasPrefix(fullLine, "```") || strings.HasPrefix(fullLine, "~~~") {
			minimumEnd = contentStart
			for minimumEnd < end && text[minimumEnd] == text[contentStart] {
				minimumEnd++
			}
		}
		if !knownHeading {
			for boundary := minimumEnd; boundary < end; boundary++ {
				if boundaries[boundary] {
					end = boundary
					break
				}
			}
		}
		line := strings.TrimSpace(text[pos:end])
		next := end
		if next < len(text) && text[next] == '\n' {
			next++
		}
		if opaqueEnd != "" {
			if strings.Contains(line, opaqueEnd) || strings.Contains(line, opaqueFullEnd) {
				opaqueEnd, opaqueFullEnd = "", ""
			}
			pos = next
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			markerEnd := 0
			for markerEnd < len(line) && line[markerEnd] == line[0] {
				markerEnd++
			}
			marker := line[:markerEnd]
			if fence == "" {
				fence = marker
			} else if marker[0] == fence[0] && len(marker) >= len(fence) && strings.TrimSpace(line[markerEnd:]) == "" {
				fence = ""
			}
			pos = next
			continue
		}
		if fence != "" {
			pos = next
			continue
		}
		t := presets[family]
		// The empty key contains unheaded preamble rules, not a blank-line
		// heading. Paragraph spacing must not discard the active section.
		if _, known := t.Sections[line]; line != "" && known {
			section = line
		} else if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "⁂ ") {
			section = "\x00"
		} else if strings.HasPrefix(line, "<") {
			// Unknown XML sections contain project text, tool inventories, skills,
			// model facts or user appendices, not static instructions to normalize.
			if tag, rest, ok := strings.Cut(line[1:], ">"); ok && !strings.HasPrefix(tag, "/") {
				name, _, _ := strings.Cut(tag, " ")
				if name != "identity" && name != "role" && name != "system" && !strings.HasSuffix(tag, "/") {
					closing, fullClosing := "</"+name+">", "</"+tag+">"
					// Some callers use XML-like names containing spaces. Accept
					// their literal closing tag as well as normal attribute syntax.
					if !strings.Contains(rest, closing) && !strings.Contains(rest, fullClosing) {
						opaqueEnd, opaqueFullEnd = closing, fullClosing
					}
					section = "\x00"
				}
			} else if strings.HasPrefix(line, "</") {
				section = "\x00"
			}
		}
		indent := len(text[pos:end]) - len(strings.TrimLeft(text[pos:end], " \t"))
		for _, rule := range t.Sections[section] {
			// Keep the caller's list nesting. Source and replacement fixtures may
			// include their own first-line indent; do not apply that indent twice.
			source := strings.TrimLeft(rule.From, " \t")
			if size := matchLiteral(text, pos+indent, source); size > 0 && lineBoundary(text, pos+indent+size, boundaries) {
				replacement := strings.TrimLeft(rule.To, " \t")
				if strings.Contains(text[pos+indent:pos+indent+size], "\r\n") {
					replacement = strings.ReplaceAll(replacement, "\n", "\r\n")
				}
				edits = append(edits, textEdit{pos + indent, pos + indent + size, replacement})
				next = pos + indent + size
				break
			}
		}
		pos = next
	}
	// Identity and section edits are disjoint and sorted by construction.
	for i := range out {
		start, end := starts[i], starts[i+1]
		var result strings.Builder
		cursor := start
		for _, edit := range edits {
			if edit.end <= start || edit.start >= end {
				continue
			}
			if edit.start >= start {
				result.WriteString(text[cursor:edit.start])
				result.WriteString(edit.text)
			}
			cursor = min(edit.end, end)
		}
		result.WriteString(text[cursor:end])
		out[i]["text"] = result.String()
	}
	return out, families
}

func lineBoundary(text string, pos int, boundaries map[int]bool) bool {
	return pos == len(text) || boundaries[pos] || text[pos] == '\n' || strings.HasPrefix(text[pos:], "\r\n")
}

// Known sources use LF; also accept CRLF without normalizing unknown content.
func matchLiteral(text string, pos int, source string) int {
	if strings.HasPrefix(text[pos:], source) {
		return len(source)
	}
	if strings.Contains(source, "\n") {
		crlf := strings.ReplaceAll(source, "\n", "\r\n")
		if strings.HasPrefix(text[pos:], crlf) {
			return len(crlf)
		}
	}
	return 0
}

type protectedRange struct {
	start, end int
}

var markdownListPrefix = regexp.MustCompile(`^(?:[-+*]|[0-9]{1,9}[.)])[ \t]+`)

func indentWidth(text string) int {
	columns := 0
	for _, c := range text {
		switch c {
		case ' ':
			columns++
		case '\t':
			columns += 4 - columns%4
		default:
			return columns
		}
	}
	return columns
}

// Compute quoted indentation from physical lines, independently of text-part
// splits. List content indentation is a container, not a code block by itself.
func indentedCodeRanges(text string) []protectedRange {
	var ranges []protectedRange
	var lists []int
	blank, active, start, threshold := true, false, 0, 4
	for pos := 0; pos < len(text); {
		end := strings.IndexByte(text[pos:], '\n')
		if end < 0 {
			end = len(text)
		} else {
			end += pos + 1
		}
		line := strings.TrimRight(text[pos:end], "\r\n")
		width, isBlank := indentWidth(line), strings.TrimSpace(line) == ""
		if active {
			if isBlank || width >= threshold {
				pos = end
				continue
			}
			ranges = append(ranges, protectedRange{start, pos})
			active = false
		}
		if !isBlank {
			for len(lists) > 0 && width < lists[len(lists)-1] {
				lists = lists[:len(lists)-1]
			}
			base := 0
			if len(lists) > 0 {
				base = lists[len(lists)-1]
			}
			if blank && width >= base+4 {
				active, start, threshold = true, pos, base+4
				pos = end
				continue
			}
			content := strings.TrimLeft(line, " \t")
			if marker := markdownListPrefix.FindString(content); marker != "" {
				// Count the marker's columns including any tab after it.
				markerWidth := 0
				for _, c := range marker {
					if c == '\t' {
						markerWidth += 4 - (width+markerWidth)%4
					} else {
						markerWidth++
					}
				}
				lists = append(lists, width+markerWidth)
			}
		}
		blank, pos = isBlank, end
	}
	if active {
		ranges = append(ranges, protectedRange{start, len(text)})
	}
	return ranges
}

func indentedOpening(text string, start, content int) bool {
	prefix := strings.TrimPrefix(text[start:content], "\ufeff")
	if line := strings.LastIndexByte(prefix, '\n'); line >= 0 {
		prefix = prefix[line+1:]
	}
	return indentWidth(prefix) >= 4
}

// A verified body-only template can be recognized by its distinctive opening
// paragraph. Leave that paragraph in the normal section-rewrite traversal.
func matchTemplateAnchor(text string, start int, boundaries map[int]bool) string {
	pos := start + len(text[start:]) - len(strings.TrimLeft(text[start:], " \t\r\n\ufeff"))
	if indentedOpening(text, start, pos) {
		return ""
	}
	family, longest := "", 0
	ambiguous := false
	for name, t := range presets {
		for _, anchor := range t.Anchors {
			size := matchLiteral(text, pos, anchor)
			if size == 0 || size < longest || !lineBoundary(text, pos+size, boundaries) {
				continue
			}
			if size == longest {
				ambiguous = ambiguous || family != name
				continue
			}
			family, longest, ambiguous = name, size, false
		}
	}
	if ambiguous {
		return ""
	}
	return family
}

func matchIdentity(text string, start int, boundaries map[int]bool) (string, textEdit, bool) {
	pos := start + len(text[start:]) - len(strings.TrimLeft(text[start:], " \t\r\n\ufeff"))
	if indentedOpening(text, start, pos) {
		return "", textEdit{}, false
	}
	for _, tag := range []string{"<identity>", "<role>", "<system>"} {
		if strings.HasPrefix(text[pos:], tag) {
			pos += len(tag)
			pos += len(text[pos:]) - len(strings.TrimLeft(text[pos:], " \t\r\n"))
			break
		}
	}
	name := ""
	var best textEdit
	for family, t := range presets {
		for _, identity := range t.Identities {
			size := matchLiteral(text, pos, identity.From)
			if size == 0 || size <= best.end-best.start {
				continue
			}
			end := pos + size
			if end != len(text) && !boundaries[end] && !strings.ContainsRune(" \t\r\n<", rune(text[end])) {
				continue
			}
			name, best = family, textEdit{pos, end, identity.To}
		}
	}
	if name != "" {
		return name, best, true
	}
	// A client update may extend its opening sentence without changing the
	// identity clause. Rewrite only that clause; retain all new qualifications.
	for _, form := range identityMatchers {
		if loc := form.pattern.FindStringIndex(text[pos:]); loc != nil {
			end := pos + loc[1]
			if end != len(text) && !boundaries[end] && !strings.ContainsRune(" \t\r\n<", rune(text[end])) {
				continue
			}
			prefix := text[pos:end]
			return form.family, textEdit{pos, end, form.pattern.ReplaceAllString(prefix, form.replacement)}, true
		}
	}
	return "", textEdit{}, false
}

// These grammars match only an opening role/identity clause, not names in task
// prose, paths or tool identifiers. No version number limits compatibility.
// New workflow content following the clause is deliberately left intact.
type identityForm struct {
	Family, Pattern, Replacement string
}

var identitySyntax = []identityForm{
	{"opencode", `(?i)^you are (an? (?:ai |coding )?agent|a coding assistant) (?:running|operating) (?:in|inside) (?:the )?opencode(?: cli)?([.,!]|$)`, `You are ${1} operating in the host application${2}`},
	{"opencode", `(?i)^you are opencode([.,!]|$)`, `You are a coding agent${1}`},
	{"pi", `(?i)^you are (an? (?:expert )?coding assistant) (?:running|operating) (?:inside|in) pi([.,!]|$)`, `You are ${1} operating in the host application${2}`},
	{"pi", `(?i)^you are pi([.,!]|$)`, `You are a coding assistant${1}`},
	{"ohmypi", `(?i)^you are omp['’]s ((?:trusted )?coding assistant)([.,!]|$)`, `You are a ${1}${2}`},
	{"ohmypi", `(?i)^you are oh[ -]?my[ -]?pi([.,!]|$)`, `You are a coding assistant${1}`},
	{"deepseek-harness", `(?i)^you are (an? (?:ai )?agent) powered by deepseek[ -]harness([.,!]|$)`, `You are ${1}${2}`},
	{"deepseek-harness", `(?i)^you are deepseek[ -]harness([.,!]|$)`, `You are an AI agent${1}`},
	{"codex", `(?i)^you are codex([.,!]|$)`, `You are a coding agent${1}`},
	{"claude-code", `(?i)^you are claude[ -]code([.,!]|$)`, `You are a coding assistant${1}`},
}

type identityMatcher struct {
	family      string
	pattern     *regexp.Regexp
	replacement string
}

var identityMatchers = func() []identityMatcher {
	matchers := make([]identityMatcher, 0, len(identitySyntax))
	for _, form := range identitySyntax {
		matchers = append(matchers, identityMatcher{form.Family, regexp.MustCompile(form.Pattern), form.Replacement})
	}
	return matchers
}()
