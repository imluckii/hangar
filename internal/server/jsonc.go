package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
)

var jsoncTokens = regexp.MustCompile(`[ \t\r\n]+|//[^\r\n]*|/\*(?:[^*]|\*+[^*/])*\*+/|"(?:\\.|[^"\\])*"|[{}\[\]:,]|[^ \t\r\n{}\[\]:,/"\\]+`)

// The parser retains byte offsets into the original text, including the comma
// after each object member. Edits can then leave the rest of the text in place.
type jsoncToken struct {
	kind       byte
	start, end int
}

type jsoncValue struct {
	jsoncToken
	lastEnd int // end of the last token before the closing brace
	members []jsoncMember
}

type jsoncMember struct {
	key   string
	start int
	value *jsoncValue
	comma int // offset of the following comma, or -1
}

func (v *jsoncValue) field(key string) *jsoncValue {
	if v != nil {
		for _, m := range v.members {
			if m.key == key {
				return m.value
			}
		}
	}
	return nil
}

type jsoncParser struct {
	raw    []byte
	tokens []jsoncToken
}

func parseJSONC(raw []byte) (*jsoncValue, error) {
	p := jsoncParser{raw: raw}
	start := 0
	if bytes.HasPrefix(raw, []byte("\xef\xbb\xbf")) {
		start = 3
	}
	pos := start
	for _, span := range jsoncTokens.FindAllIndex(raw[start:], -1) {
		a, b := start+span[0], start+span[1]
		if a != pos {
			return nil, fmt.Errorf("invalid JSONC token at byte %d", pos)
		}
		pos = b
		kind := raw[a]
		if kind != '/' && !jsoncSpace(kind) {
			p.tokens = append(p.tokens, jsoncToken{kind: kind, start: a, end: b})
		}
	}
	if pos != len(raw) {
		return nil, fmt.Errorf("invalid JSONC token at byte %d", pos)
	}
	value, err := p.parseValue(0)
	if err != nil {
		return nil, err
	}
	if len(p.tokens) != 0 {
		return nil, fmt.Errorf("trailing JSONC token at byte %d", p.tokens[0].start)
	}
	return value, nil
}

func jsoncSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func (p *jsoncParser) peek() jsoncToken {
	if len(p.tokens) == 0 {
		return jsoncToken{start: len(p.raw), end: len(p.raw)}
	}
	return p.tokens[0]
}

func (p *jsoncParser) take() jsoncToken {
	t := p.peek()
	if len(p.tokens) > 0 {
		p.tokens = p.tokens[1:]
	}
	return t
}

func (p *jsoncParser) parseValue(depth int) (*jsoncValue, error) {
	t := p.take()
	if depth >= 10000 {
		return nil, fmt.Errorf("JSONC nesting too deep at byte %d", t.start)
	}
	value := &jsoncValue{jsoncToken: t, lastEnd: t.end}
	switch t.kind {
	case '{', '[':
		closeKind := byte('}')
		if t.kind == '[' {
			closeKind = ']'
		}
		seen := map[string]bool{}
		for p.peek().kind != closeKind {
			member := jsoncMember{comma: -1}
			if t.kind == '{' {
				key := p.take()
				if key.kind != '"' || json.Unmarshal(p.raw[key.start:key.end], &member.key) != nil {
					return nil, fmt.Errorf("expected JSONC object key at byte %d", key.start)
				}
				if seen[member.key] {
					return nil, fmt.Errorf("duplicate JSONC key at byte %d", key.start)
				}
				seen[member.key] = true
				member.start = key.start
				if colon := p.take(); colon.kind != ':' {
					return nil, fmt.Errorf("expected JSONC colon at byte %d", colon.start)
				}
			}
			item, err := p.parseValue(depth + 1)
			if err != nil {
				return nil, err
			}
			value.lastEnd = item.end
			if p.peek().kind == ',' {
				comma := p.take()
				member.comma = comma.start
				value.lastEnd = comma.end
			}
			if t.kind == '{' {
				member.value = item
				value.members = append(value.members, member)
			}
			if member.comma < 0 && p.peek().kind != closeKind {
				return nil, fmt.Errorf("expected JSONC comma or closing delimiter at byte %d", p.peek().start)
			}
		}
		value.end = p.take().end
	default:
		if !json.Valid(p.raw[t.start:t.end]) {
			return nil, fmt.Errorf("expected JSONC value at byte %d", t.start)
		}
	}
	return value, nil
}

type jsoncEdit struct {
	start, end int
	text       []byte
}

func applyJSONCEdits(raw []byte, edits []jsoncEdit) []byte {
	slices.SortFunc(edits, func(a, b jsoncEdit) int { return a.start - b.start })
	var out bytes.Buffer
	prev := 0
	for _, e := range edits {
		out.Write(raw[prev:e.start])
		out.Write(e.text)
		prev = e.end
	}
	out.Write(raw[prev:])
	return out.Bytes()
}

// Remove each selected member and its following comma. A run ending with
// a member that has no comma takes the one before the run instead.
func (v *jsoncValue) remove(raw []byte, keys map[string]bool) []jsoncEdit {
	var edits []jsoncEdit
	for i, m := range v.members {
		if !keys[m.key] {
			continue
		}
		start := m.start
		for start > v.start+1 && jsoncSpace(raw[start-1]) {
			start--
		}
		edits = append(edits, jsoncEdit{start: start, end: m.value.end})
		comma := m.comma
		if comma < 0 {
			first := i
			for first > 0 && keys[v.members[first-1].key] {
				first--
			}
			if first > 0 {
				comma = v.members[first-1].comma
			}
		}
		if comma >= 0 {
			edits = append(edits, jsoncEdit{start: comma, end: comma + 1})
		}
	}
	return edits
}

// Add new members before the closing brace, placing a separator at the
// previous value's end so inline comments stay on their original lines.
func (v *jsoncValue) insert(raw []byte, fields any) ([]jsoncEdit, error) {
	closeAt := v.end - 1
	lineStart := bytes.LastIndexByte(raw[:closeAt], '\n') + 1
	indent := raw[lineStart:closeAt]
	multiline := lineStart >= v.lastEnd && len(bytes.Trim(indent, " \t")) == 0
	trailing := len(v.members) > 0 && v.members[len(v.members)-1].comma >= 0
	var edits []jsoncEdit
	if len(v.members) > 0 && !trailing && v.lastEnd != closeAt {
		edits = append(edits, jsoncEdit{start: v.lastEnd, end: v.lastEnd, text: []byte(",")})
	}

	var content []byte
	insertAt := closeAt
	if multiline {
		insertAt = lineStart
		memberIndent := v.memberIndent(raw, indent)
		newline := "\n"
		if lineStart > 1 && raw[lineStart-2] == '\r' {
			newline = "\r\n"
		}
		unit := memberIndent[len(indent):]
		rendered, err := json.MarshalIndent(fields, string(indent), string(unit))
		if err != nil {
			return nil, err
		}
		content = rendered[2:bytes.LastIndexByte(rendered, '\n')]
		if trailing {
			content = append(content, ',')
		}
		content = append(content, '\n')
		if newline != "\n" {
			content = bytes.ReplaceAll(content, []byte("\n"), []byte(newline))
		}
	} else {
		rendered, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		content = rendered[1 : len(rendered)-1]
		if len(v.members) > 0 && !trailing && v.lastEnd == closeAt {
			content = append([]byte(","), content...)
		}
		if trailing {
			content = append(content, ',')
		}
	}
	return append(edits, jsoncEdit{start: insertAt, end: insertAt, text: content}), nil
}

func (v *jsoncValue) memberIndent(raw, indent []byte) []byte {
	for _, m := range v.members {
		lineStart := bytes.LastIndexByte(raw[:m.start], '\n') + 1
		prefix := raw[lineStart:m.start]
		if len(prefix) > len(indent) && bytes.HasPrefix(prefix, indent) && len(bytes.Trim(prefix, " \t")) == 0 {
			return prefix
		}
	}
	unit := "  "
	if bytes.ContainsRune(indent, '\t') {
		unit = "\t"
	}
	return append(bytes.Clone(indent), unit...)
}
