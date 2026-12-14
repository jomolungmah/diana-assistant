// Package shell implements diana's guarded shell execution: a
// shellwords-style tokenizer, a three-tier command policy (allow /
// confirm / deny) built on structured rules over parsed segments, and
// a runner that refuses to execute anything the policy denies and asks
// the user before anything the policy marks confirm.
//
// Safety rule (AGENTS.md, quote verbatim): "Never read, modify, or
// commit .env files, credentials, or secrets." The deny rules in
// guard.go include credential-file access patterns for this reason;
// the library never executes a denied command.
package shell

import (
	"fmt"
	"strings"
)

// shellInterpreters lists the program names treated as shell
// interpreters. A pipeline segment whose program is one of these is
// what makes "curl ... | sh" dangerous.
var shellInterpreters = map[string]bool{
	"sh":   true,
	"bash": true,
	"zsh":  true,
	"dash": true,
}

// splitSegment is one raw command in a parsed line together with the
// operator (|, &&, || or ;) that preceded it. The first segment has an
// empty operator.
type splitSegment struct {
	text string // raw text of the segment, quotes preserved
	op   string // operator preceding the segment; "" for the first
}

// splitSegments splits line into segments at |, &&, || and ; while
// honoring quoting and backslash escapes, so operators inside quotes
// never split. It returns an error on unbalanced quotes.
func splitSegments(line string) ([]splitSegment, error) {
	var segs []splitSegment
	var cur strings.Builder
	op := ""
	i := 0
	for i < len(line) {
		switch c := line[i]; c {
		case '\'':
			end := strings.IndexByte(line[i+1:], '\'')
			if end < 0 {
				return nil, fmt.Errorf("unbalanced single quote at offset %d", i)
			}
			cur.WriteString(line[i : i+end+2])
			i += end + 2
		case '"':
			cur.WriteByte('"')
			i++
			closed := false
			for i < len(line) {
				if line[i] == '\\' && i+1 < len(line) {
					cur.WriteString(line[i : i+2])
					i += 2
					continue
				}
				if line[i] == '"' {
					cur.WriteByte('"')
					i++
					closed = true
					break
				}
				cur.WriteByte(line[i])
				i++
			}
			if !closed {
				return nil, fmt.Errorf("unbalanced double quote at offset %d", i)
			}
		case '\\':
			// Outside quotes a backslash escapes the next character;
			// the escaped pair is carried through verbatim so the
			// segment tokenizer sees the same escaping.
			if i+1 < len(line) {
				cur.WriteString(line[i : i+2])
				i += 2
			} else {
				cur.WriteByte('\\')
				i++
			}
		case '|':
			if i+1 < len(line) && line[i+1] == '|' {
				segs = append(segs, splitSegment{text: cur.String(), op: op})
				cur.Reset()
				op = "||"
				i += 2
			} else {
				segs = append(segs, splitSegment{text: cur.String(), op: op})
				cur.Reset()
				op = "|"
				i++
			}
		case '&':
			if i+1 < len(line) && line[i+1] == '&' {
				segs = append(segs, splitSegment{text: cur.String(), op: op})
				cur.Reset()
				op = "&&"
				i += 2
			} else {
				// A lone & is not a segment operator per the spec;
				// keep it as an ordinary character.
				cur.WriteByte('&')
				i++
			}
		case ';':
			segs = append(segs, splitSegment{text: cur.String(), op: op})
			cur.Reset()
			op = ";"
			i++
		default:
			cur.WriteByte(c)
			i++
		}
	}
	segs = append(segs, splitSegment{text: cur.String(), op: op})
	return segs, nil
}

// Tokenize splits line into segments at |, &&, || and ; and
// shellwords-tokenizes each segment: single quotes are literal, double
// quotes honor escapes, a backslash escapes the next character outside
// quotes, and tokens are separated by whitespace. Variables and tildes
// are NOT expanded (shellwords semantics): "$HOME" and "~" stay
// literal, which is exactly what the guard rules match on. Unbalanced
// quotes return an error. Each segment yields its argv; a segment with
// no words yields an empty argv.
func Tokenize(line string) ([][]string, error) {
	segs, err := splitSegments(line)
	if err != nil {
		return nil, err
	}
	out := make([][]string, 0, len(segs))
	for _, s := range segs {
		argv, err := tokenizeSegment(s.text)
		if err != nil {
			return nil, err
		}
		out = append(out, argv)
	}
	return out, nil
}

// tokenizeSegment shellwords-tokenizes one segment: whitespace
// separates tokens, single-quoted regions are literal, double-quoted
// regions honor backslash escapes of the shell-recognized characters
// (" \ $ ` and newline; any other backslash is preserved), and an
// unquoted backslash escapes the next character. Unbalanced quotes
// return an error.
func tokenizeSegment(seg string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	i := 0
	for i < len(seg) {
		switch c := seg[i]; c {
		case ' ', '\t', '\n':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
			i++
		case '\'':
			inToken = true
			end := strings.IndexByte(seg[i+1:], '\'')
			if end < 0 {
				return nil, fmt.Errorf("unbalanced single quote in segment %q", seg)
			}
			cur.WriteString(seg[i+1 : i+1+end])
			i += end + 2
		case '"':
			inToken = true
			i++
			for i < len(seg) && seg[i] != '"' {
				if seg[i] == '\\' && i+1 < len(seg) {
					switch seg[i+1] {
					case '"', '\\', '$', '`', '\n':
						cur.WriteByte(seg[i+1])
						i += 2
						continue
					}
					// Backslash before any other character is
					// literal, as in POSIX shells.
					cur.WriteByte('\\')
					i++
					continue
				}
				cur.WriteByte(seg[i])
				i++
			}
			if i >= len(seg) {
				return nil, fmt.Errorf("unbalanced double quote in segment %q", seg)
			}
			i++ // closing quote
		case '\\':
			inToken = true
			if i+1 >= len(seg) {
				// Trailing backslash with nothing to escape: keep
				// it literal.
				cur.WriteByte('\\')
				i++
				continue
			}
			cur.WriteByte(seg[i+1])
			i += 2
		default:
			inToken = true
			cur.WriteByte(c)
			i++
		}
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

// HasShellInterpreter reports whether any segment's program is a shell
// interpreter (sh, bash, zsh or dash). It is used to detect pipelines
// that feed a download into a shell.
func HasShellInterpreter(segments [][]string) bool {
	for _, argv := range segments {
		if len(argv) > 0 && shellInterpreters[argv[0]] {
			return true
		}
	}
	return false
}
