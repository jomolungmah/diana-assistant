package web

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// marshalRender encodes blocks as the render frame's data payload —
// the totality battery uses it to prove every parsed document is
// marshalable (the wire path cannot fail on tokenizer output).
func marshalRender(blocks []any) ([]byte, error) {
	return json.Marshal(renderPayload{Blocks: blocks})
}

// Payload helpers for the exact-document assertions: each builds the
// pinned payload struct, so a row's want is exactly the document the
// tokenizer must emit (blocks and spans, field for field).
func txt(s string) any        { return spanPayload{Type: spanText, Text: s} }
func boldSpan(s string) any   { return spanPayload{Type: spanBold, Text: s} }
func italicSpan(s string) any { return spanPayload{Type: spanItalic, Text: s} }
func codeSpan(s string) any   { return spanPayload{Type: spanCode, Text: s} }
func linkSpan(text, href string) any {
	return linkPayload{Type: spanLink, Text: text, Href: href}
}

func paraBlock(spans ...any) any {
	return paragraphPayload{Type: blockParagraph, Spans: spans}
}

func headingBlock(level int, spans ...any) any {
	return headingPayload{Type: blockHeading, Level: level, Spans: spans}
}

func codeBlock(text string) any {
	return codePayload{Type: blockCode, Text: text}
}

func listBlock(ordered bool, items ...[]any) any {
	return listPayload{Type: blockList, Ordered: ordered, Items: items}
}

// TestParseMarkdown is the pinned table-driven suite for the 018
// markdown subset: every row asserts the EXACT document (blocks and
// spans) the tokenizer must produce for the input — paragraph join,
// ATX heading trimming + the "#NoSpace"/"### " literals, fenced code
// (info string discarded / unclosed-to-EOF / empty fence), list
// grouping + kind-change + non-item-line splits, the inline rules
// (bold/italic/code/link + unclosed-delimiter literals), the
// longest-match-first totality row, and the SECURITY rows (raw HTML
// literal; javascript:/data:/empty-href/relative links render the
// raw "[x](url)" syntax as text spans; the scheme check is
// case-insensitive). The tokenizer is TOTAL: no row panics.
func TestParseMarkdown(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []any
	}{
		// Blocks: paragraphs.
		{
			name: "paragraph lines join with newline",
			in:   "a\nb",
			want: []any{paraBlock(txt("a\nb"))},
		},
		{
			name: "blank line splits paragraphs",
			in:   "a\n\nb",
			want: []any{paraBlock(txt("a")), paraBlock(txt("b"))},
		},
		// Blocks: ATX headings.
		{
			name: "heading level 2 rest trimmed",
			in:   "## Hi",
			want: []any{headingBlock(2, txt("Hi"))},
		},
		{
			name: "heading level 1",
			in:   "# Top",
			want: []any{headingBlock(1, txt("Top"))},
		},
		{
			name: "heading level 6",
			in:   "###### Six",
			want: []any{headingBlock(6, txt("Six"))},
		},
		{
			name: "heading content is inline-parsed",
			in:   "## **bold** head",
			want: []any{headingBlock(2, boldSpan("bold"), txt(" head"))},
		},
		{
			name: "hash without space is literal",
			in:   "#NoSpace",
			want: []any{paraBlock(txt("#NoSpace"))},
		},
		{
			name: "heading with empty rest is literal",
			in:   "### ",
			want: []any{paraBlock(txt("###"))},
		},
		// Blocks: fenced code.
		{
			name: "fence info string discarded",
			in:   "```go\nx := 1\n```",
			want: []any{codeBlock("x := 1")},
		},
		{
			name: "unclosed fence runs to EOF",
			in:   "```\nx\ny",
			want: []any{codeBlock("x\ny")},
		},
		{
			name: "empty fence is one code block with empty text",
			in:   "```\n```",
			want: []any{codeBlock("")},
		},
		{
			name: "blank line inside a fence is kept",
			in:   "```\na\n\nb\n```",
			want: []any{codeBlock("a\n\nb")},
		},
		// Blocks: lists.
		{
			name: "consecutive unordered items group into one list",
			in:   "- a\n- b",
			want: []any{listBlock(false, []any{txt("a")}, []any{txt("b")})},
		},
		{
			name: "consecutive ordered items group into one list",
			in:   "1. a\n2. b",
			want: []any{listBlock(true, []any{txt("a")}, []any{txt("b")})},
		},
		{
			name: "kind change splits the list",
			in:   "- a\n1. b",
			want: []any{listBlock(false, []any{txt("a")}), listBlock(true, []any{txt("b")})},
		},
		{
			name: "non-item line splits the list and it resumes",
			in:   "- a\npara\n- b",
			want: []any{
				listBlock(false, []any{txt("a")}),
				paraBlock(txt("para")),
				listBlock(false, []any{txt("b")}),
			},
		},
		{
			name: "paragraph run ends at a list item",
			in:   "lead\n- x",
			want: []any{paraBlock(txt("lead")), listBlock(false, []any{txt("x")})},
		},
		{
			name: "empty-content list item",
			in:   "- \n- b",
			want: []any{listBlock(false, []any{}, []any{txt("b")})},
		},
		// Inline: the pinned rules.
		{
			name: "bold",
			in:   "**b**",
			want: []any{paraBlock(boldSpan("b"))},
		},
		{
			name: "italic",
			in:   "*i*",
			want: []any{paraBlock(italicSpan("i"))},
		},
		{
			name: "code span",
			in:   "`c`",
			want: []any{paraBlock(codeSpan("c"))},
		},
		{
			name: "link",
			in:   "[x](https://ok)",
			want: []any{paraBlock(linkSpan("x", "https://ok"))},
		},
		{
			name: "mixed spans",
			in:   "a **b** c",
			want: []any{paraBlock(txt("a "), boldSpan("b"), txt(" c"))},
		},
		{
			name: "unclosed bold is literal",
			in:   "**b",
			want: []any{paraBlock(txt("**b"))},
		},
		{
			name: "unclosed italic is literal",
			in:   "*i",
			want: []any{paraBlock(txt("*i"))},
		},
		{
			name: "unclosed code span is literal",
			in:   "`c",
			want: []any{paraBlock(txt("`c"))},
		},
		{
			name: "link without a closing paren is literal",
			in:   "[x](https://ok",
			want: []any{paraBlock(txt("[x](https://ok"))},
		},
		{
			name: "totality: closing ** is the first pair of the trailing run, content never re-scanned",
			// DEVIATION (reported with evidence): the spec's example
			// output [bold "bold *italic*", text "*"] is
			// ARITHMETICALLY IMPOSSIBLE for this input — od-verified
			// 17 bytes: 2 (open) + 13 (content incl. the italic's
			// closing star) + 2 (close) + 1 (leftover) = 18 > 17.
			// The spec's NORMATIVE rule ("the closing ** is the first
			// pair of the trailing run") is what this row pins: the
			// trailing run is the 3 stars at bytes 14-16, its FIRST
			// pair (14,15) closes the bold, the content is bytes 2-13
			// "bold *italic" (the dangling italic star is never
			// re-scanned — no nesting), and byte 16's star is the
			// leftover literal text span.
			in:   "**bold *italic***",
			want: []any{paraBlock(boldSpan("bold *italic"), txt("*"))},
		},
		// SECURITY rows.
		{
			name: "raw HTML is never parsed",
			in:   "<script>alert(1)</script>",
			want: []any{paraBlock(txt("<script>alert(1)</script>"))},
		},
		{
			name: "javascript: URL renders the raw syntax literal",
			in:   "[x](javascript:alert(1))",
			want: []any{paraBlock(txt("[x](javascript:alert(1))"))},
		},
		{
			name: "data: URL renders the raw syntax literal",
			in:   "[x](data:text/html,x)",
			want: []any{paraBlock(txt("[x](data:text/html,x)"))},
		},
		{
			name: "empty href renders the raw syntax literal",
			in:   "[x]()",
			want: []any{paraBlock(txt("[x]()"))},
		},
		{
			name: "relative URL renders the raw syntax literal",
			in:   "[x](rel/path)",
			want: []any{paraBlock(txt("[x](rel/path)"))},
		},
		{
			name: "scheme check is case-insensitive",
			in:   "[x](HTTPS://OK)",
			want: []any{paraBlock(linkSpan("x", "HTTPS://OK"))},
		},
		// Degenerate input.
		{
			name: "blank-only input yields zero blocks",
			in:   "   \n\t\n  ",
			want: nil,
		},
		// The e2e document (TestRenderFrameAfterMarkdownTurn's input).
		{
			name: "e2e document",
			in:   "## Hi\n**bold**",
			want: []any{headingBlock(2, txt("Hi")), paraBlock(boldSpan("bold"))},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseMarkdown(tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseMarkdown(%q):\n got  %#v\n want %#v", tt.in, got, tt.want)
			}
		})
	}
}

// TestNeedsRender pins the skip predicate: skip iff the document has
// ZERO blocks, or exactly ONE paragraph block carrying exactly ONE
// text span — every 016/017 stub reply is single-paragraph plain
// text, so with this rule every existing wire stream stays
// byte-identical.
func TestNeedsRender(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"single-text paragraph", "hello", false},
		{"plain multi-line paragraph", "a\nb", false},
		{"zero blocks", "   \n\t\n", false},
		{"heading", "## Hi", true},
		{"bold", "**b**", true},
		{"multi-span paragraph", "a **b** c", true},
		{"multi-block", "a\n\nb", true},
		{"code", "```\nx\n```", true},
		{"list", "- a", true},
		{"link", "[x](https://ok)", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := needsRender(parseMarkdown(tt.in)); got != tt.want {
				t.Errorf("needsRender(parseMarkdown(%q)) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

// TestParseMarkdownTotality: the tokenizer is TOTAL — the adversarial
// battery below (unclosed/nested/degenerate delimiters, stray
// brackets, fence-only lines, huge runs, control characters) must
// never panic, and every result must be a marshalable document.
func TestParseMarkdownTotality(t *testing.T) {
	inputs := []string{
		"", " ", "\n", "\t\n \n",
		"*", "**", "***", "****", "**a", "a**", "*a", "a*",
		"`", "``", "`a", "a`", "```", "a ``` b",
		"[", "]", "(", ")", "[]", "[]()", "[a]", "[a](", "[a](]", "[a](http://",
		"[x](javascript:alert(1))", "[x](data:text/html,x)", "[x]()", "[x](rel/path)",
		"<script>alert(1)</script>", "<img src=x onerror=alert(1)>",
		"```\n```", "```\n```\n```", "```\na\n```\nb\n```",
		"-", "- ", "*", "+", "1.", "1. ", "10. x", "- \n- ", "- a\n* b\n+ c",
		"#", "##", "######", "#######", "# ", "## \n### x",
		"a\n\n\n\nb", "\r\n", "a\rb",
		"**bold *italic***", "**a**b**c**", "*a**b*", "`a*b`", "**`a`**", "[**a**](https://ok)",
		"[a](b)(c)", "[a](b)c", "text](url", "text[url",
		strings.Repeat("*", 100), strings.Repeat("`", 100), strings.Repeat("[", 50),
		strings.Repeat("(", 50), strings.Repeat("-", 100), strings.Repeat("#", 20),
		"\x00", "\u2028\u2029", "\U0001F642 **bold** \U0001F642",
	}
	for _, in := range inputs {
		got := parseMarkdown(in) // must not panic — TOTAL
		if _, err := marshalRender(got); err != nil {
			t.Errorf("parseMarkdown(%q) produced an unmarshalable document: %v", in, err)
		}
	}
}
