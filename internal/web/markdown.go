package web

import (
	"net/url"
	"strings"
)

// 018's pinned markdown subset: a TOTAL Go-side tokenizer emitting
// the structured render payload — no HTML ever crosses the wire (the
// client builds every node via createElement + textContent, so
// injection is structurally impossible). Every input yields a
// document; the tokenizer never panics.
//
// Subset (pinned; excluded constructs render as LITERAL text —
// recorded limitation 3): paragraph (lines join with "\n",
// line-preserving — a deliberate CommonMark deviation, limitation 4);
// ATX heading (#-###### + space + non-empty trimmed rest; "#NoSpace"
// and "### " are literal paragraph text); fenced code block (a line
// with the ``` prefix opens, a line that is exactly ``` closes, the
// info string is DISCARDED, an unclosed fence runs the code block to
// end-of-input, lines join with "\n" and no trailing newline);
// unordered list item (-/*/ + space) and ordered list item (digits +
// . + space) — consecutive same-kind items group into ONE list
// block; a kind change or ANY non-item line closes the list (an
// interrupted list resumes as a second list block). A paragraph run
// ends at a blank line or a line that starts another block
// (heading/list/fence). Inline: linear scan, longest-match-first at
// each position (** bold, then * italic, then ` code, then
// [text](url) link), NO nesting — span content is NEVER re-scanned;
// bold/italic/code require a closing delimiter and non-empty
// content, a link requires both ] and ) closers, else the syntax
// stays literal text.
//
// SECURITY: raw HTML in model output is NEVER parsed (it renders as
// literal text); link URLs are validated with net/url.Parse — the
// scheme must be http or https (case-insensitive) and the URL
// non-empty, else the raw "[text](url)" syntax renders as a text
// span (nothing is dropped; no href is ever set from unvalidated
// input).
//
// Imports are stdlib ONLY (strings + net/url — no diana/* imports).

// The payload "type" values: inline span kinds and block kinds.
const (
	spanText   = "text"
	spanCode   = "code"
	spanBold   = "bold"
	spanItalic = "italic"
	spanLink   = "link"

	blockParagraph = "paragraph"
	blockHeading   = "heading"
	blockCode      = "code"
	blockList      = "list"
)

// spanPayload is one inline span that carries no href: text, code,
// bold or italic. Go marshals struct fields in DECLARATION order, so
// the exact frame bytes are pinned by this order (the confirmPayload
// precedent, events.go). No omitempty anywhere in these payloads: an
// empty items/spans array marshals as [] and is never dropped.
type spanPayload struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// linkPayload is a link span: href is declared AFTER text (pinned
// field order) and is ONLY ever set from a server-validated URL
// (http/https, see validLinkURL).
type linkPayload struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Href string `json:"href"`
}

// paragraphPayload is a paragraph block: its lines joined with "\n"
// (line-preserving) and inline-parsed into spans. Spans is a []any
// of spanPayload/linkPayload — the five span shapes are a union, and
// Go marshals each element by its concrete type.
type paragraphPayload struct {
	Type  string `json:"type"`
	Spans []any  `json:"spans"`
}

// headingPayload is an ATX heading block: level BEFORE spans (pinned
// field order).
type headingPayload struct {
	Type  string `json:"type"`
	Level int    `json:"level"`
	Spans []any  `json:"spans"`
}

// codePayload is a fenced code block: the raw lines joined with "\n"
// (no trailing newline), never inline-parsed.
type codePayload struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// listPayload is a list block: one entry per item, each item its own
// span array ([]any of spanPayload/linkPayload).
type listPayload struct {
	Type    string  `json:"type"`
	Ordered bool    `json:"ordered"`
	Items   [][]any `json:"items"`
}

// renderPayload is the data of a render frame: {"blocks":[...]} —
// blocks is a []any of the concrete block structs above (Go marshals
// each element by its concrete type).
type renderPayload struct {
	Blocks []any `json:"blocks"`
}

// parseMarkdown tokenizes the reply text into render blocks. The
// whole input is TrimSpaced first; blank-only input yields ZERO
// blocks. The tokenizer is TOTAL: every input yields a document, and
// no input panics.
func parseMarkdown(text string) []any {
	text = strings.TrimSpace(text)
	var blocks []any
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); {
		line := lines[i]
		switch {
		case isBlank(line):
			i++
		case strings.HasPrefix(line, "```"):
			// Fenced code: a line with the ``` prefix OPENS (the info
			// string is discarded), a line that is exactly ``` CLOSES.
			// An unclosed fence runs the code block to end-of-input;
			// the lines join with "\n" and carry no trailing newline.
			code, next := scanFence(lines, i)
			blocks = append(blocks, codePayload{Type: blockCode, Text: code})
			i = next
		case isHeading(lines[i]):
			level, content := headingParts(lines[i])
			blocks = append(blocks, headingPayload{
				Type:  blockHeading,
				Level: level,
				Spans: parseInline(content),
			})
			i++
		case isListItem(lines[i]):
			ordered, _, _ := listParts(lines[i])
			items := [][]any{}
			for i < len(lines) {
				o, content, ok := listParts(lines[i])
				if !ok || o != ordered {
					break // kind change or non-item line: close the list
				}
				items = append(items, parseInline(content))
				i++
			}
			blocks = append(blocks, listPayload{Type: blockList, Ordered: ordered, Items: items})
		default:
			// Paragraph: consecutive lines that are neither blank nor
			// the start of another block, joined with "\n" and
			// inline-parsed.
			start := i
			for i < len(lines) && !isBlank(lines[i]) && !startsBlock(lines[i]) {
				i++
			}
			joined := strings.Join(lines[start:i], "\n")
			blocks = append(blocks, paragraphPayload{Type: blockParagraph, Spans: parseInline(joined)})
		}
	}
	return blocks
}

// needsRender reports whether a parsed document must be emitted as a
// render frame. The skip rule (pinned): skip iff the document has
// ZERO blocks, or exactly ONE paragraph block carrying exactly ONE
// text span — every 016/017 stub reply is single-paragraph plain
// text, so with this rule every existing wire stream stays
// byte-identical.
func needsRender(blocks []any) bool {
	if len(blocks) == 0 {
		return false
	}
	if len(blocks) == 1 {
		if p, ok := blocks[0].(paragraphPayload); ok {
			if len(p.Spans) == 1 {
				if sp, ok := p.Spans[0].(spanPayload); ok && sp.Type == spanText {
					return false
				}
			}
		}
	}
	return true
}

// isBlank reports whether line is empty or whitespace-only.
func isBlank(line string) bool {
	return strings.TrimSpace(line) == ""
}

// headingParts returns the level and the trimmed content of an ATX
// heading line. The caller must have checked isHeading first.
func headingParts(line string) (level int, content string) {
	level = 0
	for level < len(line) && level < 6 && line[level] == '#' {
		level++
	}
	return level, strings.TrimSpace(line[level+1:])
}

// isHeading reports whether line is an ATX heading: #-###### + space
// + non-empty rest (the rest is trimmed to the content). "#NoSpace"
// (no space after the hashes) and "### " (empty rest) are NOT
// headings — they render as literal paragraph text.
func isHeading(line string) bool {
	level := 0
	for level < len(line) && level < 6 && line[level] == '#' {
		level++
	}
	if level == 0 || level > 6 {
		return false
	}
	rest := line[level:]
	if !strings.HasPrefix(rest, " ") {
		return false
	}
	return strings.TrimSpace(rest) != ""
}

// startsBlock reports whether line opens a non-paragraph block
// (heading, list item or fence) — used to end a paragraph run.
func startsBlock(line string) bool {
	return strings.HasPrefix(line, "```") || isHeading(line) || isListItem(line)
}

// listParts parses an unordered list item (-, * or + followed by a
// space) or an ordered list item (digits + "." + a space). It
// returns the item's ordered kind and its content (the line after
// the marker, trimmed). The ok result reports whether line is an
// item at all.
func listParts(line string) (ordered bool, content string, ok bool) {
	if line == "" {
		return false, "", false
	}
	if c := line[0]; c == '-' || c == '*' || c == '+' {
		if len(line) > 1 && line[1] == ' ' {
			return false, strings.TrimSpace(line[2:]), true
		}
		return false, "", false
	}
	digits := 0
	for digits < len(line) && line[digits] >= '0' && line[digits] <= '9' {
		digits++
	}
	if digits == 0 {
		return false, "", false
	}
	if digits+1 >= len(line) || line[digits] != '.' || line[digits+1] != ' ' {
		return false, "", false
	}
	return true, strings.TrimSpace(line[digits+2:]), true
}

// isListItem reports whether line is an unordered or ordered list
// item (listParts' ok result).
func isListItem(line string) bool {
	_, _, ok := listParts(line)
	return ok
}

// scanFence scans a fenced code block starting at lines[start] (a
// line with the ``` prefix). It returns the code text (the inner
// lines joined with "\n", no trailing newline) and the index just
// past the closing fence — or just past the input when the fence is
// unclosed (the code block then runs to end-of-input).
func scanFence(lines []string, start int) (code string, next int) {
	for j := start + 1; j < len(lines); j++ {
		if lines[j] == "```" {
			return strings.Join(lines[start+1:j], "\n"), j + 1
		}
	}
	return strings.Join(lines[start+1:], "\n"), len(lines)
}

// validLinkURL reports whether raw is a usable link href: it must
// parse with net/url.Parse AND carry an http or https scheme
// (case-insensitive) AND be non-empty. Everything else (javascript:,
// data:, relative, empty, unparseable) fails — the caller then
// renders the raw "[text](url)" syntax as a text span, so no href is
// ever set from unvalidated input.
func validLinkURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "http" || scheme == "https"
}

// parseInline linearly scans one text (a paragraph's joined lines or
// a heading/list-item content) into spans: longest-match-first at
// each position (** bold, then * italic, then ` code, then
// [text](url) link), NO nesting — a matched span's content is never
// re-scanned. A delimiter without its closer (or with empty
// content) stays literal text; consecutive literal characters merge
// into one text span. The result is a []any of spanPayload/linkPayload
// (the five span shapes are a union), always non-nil: an empty input
// yields an empty, non-nil slice, so it marshals as [] never null.
func parseInline(text string) []any {
	spans := make([]any, 0, 8)
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			spans = append(spans, spanPayload{Type: spanText, Text: lit.String()})
			lit.Reset()
		}
	}
	add := func(p any) {
		flush()
		spans = append(spans, p)
	}
	for i := 0; i < len(text); {
		switch {
		case strings.HasPrefix(text[i:], "**"):
			// Bold: the closing ** is the FIRST pair of the trailing
			// run; the content is never re-scanned (no nesting).
			if j := strings.Index(text[i+2:], "**"); j >= 0 {
				content := text[i+2 : i+2+j]
				if content != "" {
					add(spanPayload{Type: spanBold, Text: content})
					i += 2 + j + 2
					continue
				}
			}
			lit.WriteString("**")
			i += 2
		case text[i] == '*':
			// Italic: same closing-delimiter discipline.
			if j := strings.IndexByte(text[i+1:], '*'); j >= 0 {
				content := text[i+1 : i+1+j]
				if content != "" {
					add(spanPayload{Type: spanItalic, Text: content})
					i += 1 + j + 1
					continue
				}
			}
			lit.WriteByte('*')
			i++
		case text[i] == '`':
			// Code span: the content is raw (never re-scanned).
			if j := strings.IndexByte(text[i+1:], '`'); j >= 0 {
				content := text[i+1 : i+1+j]
				if content != "" {
					add(spanPayload{Type: spanCode, Text: content})
					i += 1 + j + 1
					continue
				}
			}
			lit.WriteByte('`')
			i++
		case text[i] == '[':
			// Link: requires both ] and ) closers; the URL is
			// server-validated (http/https only), else the raw
			// syntax stays literal text.
			if j := strings.IndexByte(text[i+1:], ']'); j >= 0 {
				end := i + 1 + j // index of the ']'
				if end+1 < len(text) && text[end+1] == '(' {
					raw := text[end+2:]
					if k := strings.IndexByte(raw, ')'); k >= 0 {
						urlStr := raw[:k]
						if validLinkURL(urlStr) {
							add(linkPayload{Type: spanLink, Text: text[i+1 : end], Href: urlStr})
							i = end + 2 + k + 1
							continue
						}
					}
				}
			}
			lit.WriteByte('[')
			i++
		default:
			lit.WriteByte(text[i])
			i++
		}
	}
	flush()
	return spans
}
