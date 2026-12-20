package config

import (
	"bytes"
	"encoding/json"
	"math/big"
	"strings"
)

type orderedJSON struct {
	kind      byte
	raw       []byte
	openTrail []byte
	members   []orderedMember
	between   [][]byte
	closeLead []byte
	elements  []*orderedJSON
}

type orderedMember struct {
	key    string
	keyRaw []byte
	colon  []byte
	val    *orderedJSON
}

type orderedJSONParser struct {
	src []byte
	pos int
}

func parseOrderedJSON(src []byte) (*orderedJSON, error) {
	p := &orderedJSONParser{src: src}
	p.skipWS()
	node, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(p.src) {
		return nil, &json.SyntaxError{Offset: int64(p.pos)}
	}
	return node, nil
}

func (p *orderedJSONParser) skipWS() {
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *orderedJSONParser) parseStringToken() (int, int, error) {
	start := p.pos
	if p.pos >= len(p.src) || p.src[p.pos] != '"' {
		return 0, 0, &json.SyntaxError{Offset: int64(p.pos)}
	}
	p.pos++
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case '\\':
			p.pos += 2
		case '"':
			p.pos++
			return start, p.pos, nil
		default:
			p.pos++
		}
	}
	return 0, 0, &json.SyntaxError{Offset: int64(p.pos)}
}

func (p *orderedJSONParser) parseValue() (*orderedJSON, error) {
	p.skipWS()
	if p.pos >= len(p.src) {
		return nil, &json.SyntaxError{Offset: int64(p.pos)}
	}
	start := p.pos
	switch p.src[p.pos] {
	case '{':
		return p.parseObject()
	case '[':
		return p.parseArray()
	case '"':
		_, end, err := p.parseStringToken()
		if err != nil {
			return nil, err
		}
		return &orderedJSON{kind: '"', raw: p.src[start:end]}, nil
	default:
		for p.pos < len(p.src) {
			switch p.src[p.pos] {
			case ' ', '\t', '\n', '\r', ',', '}', ']':
				if p.pos == start {
					return nil, &json.SyntaxError{Offset: int64(p.pos)}
				}
				return &orderedJSON{kind: p.src[start], raw: p.src[start:p.pos]}, nil
			}
			p.pos++
		}
		if p.pos == start {
			return nil, &json.SyntaxError{Offset: int64(p.pos)}
		}
		return &orderedJSON{kind: p.src[start], raw: p.src[start:p.pos]}, nil
	}
}

func (p *orderedJSONParser) parseObject() (*orderedJSON, error) {
	start := p.pos
	p.pos++
	node := &orderedJSON{kind: '{'}
	afterOpen := p.pos
	p.skipWS()
	if p.pos < len(p.src) && p.src[p.pos] == '}' {
		node.closeLead = p.src[afterOpen:p.pos]
		p.pos++
		node.raw = p.src[start:p.pos]
		return node, nil
	}
	node.openTrail = p.src[afterOpen:p.pos]
	for {
		p.skipWS()
		keyStart, keyEnd, err := p.parseStringToken()
		if err != nil {
			return nil, err
		}
		keyRaw := p.src[keyStart:keyEnd]
		var key string
		if err := json.Unmarshal(keyRaw, &key); err != nil {
			return nil, err
		}
		p.skipWS()
		if p.pos >= len(p.src) || p.src[p.pos] != ':' {
			return nil, &json.SyntaxError{Offset: int64(p.pos)}
		}
		p.pos++
		p.skipWS()
		valStart := p.pos
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		colon := p.src[keyEnd:valStart]
		node.members = append(node.members, orderedMember{key: key, keyRaw: keyRaw, colon: colon, val: val})
		sepStart := p.pos
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, &json.SyntaxError{Offset: int64(p.pos)}
		}
		switch p.src[p.pos] {
		case ',':
			p.pos++
			p.skipWS()
			node.between = append(node.between, p.src[sepStart:p.pos])
		case '}':
			node.closeLead = p.src[sepStart:p.pos]
			p.pos++
			node.raw = p.src[start:p.pos]
			return node, nil
		default:
			return nil, &json.SyntaxError{Offset: int64(p.pos)}
		}
	}
}

func (p *orderedJSONParser) parseArray() (*orderedJSON, error) {
	start := p.pos
	p.pos++
	node := &orderedJSON{kind: '['}
	p.skipWS()
	if p.pos < len(p.src) && p.src[p.pos] == ']' {
		p.pos++
		node.raw = p.src[start:p.pos]
		return node, nil
	}
	for {
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		node.elements = append(node.elements, val)
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, &json.SyntaxError{Offset: int64(p.pos)}
		}
		switch p.src[p.pos] {
		case ',':
			p.pos++
		case ']':
			p.pos++
			node.raw = p.src[start:p.pos]
			return node, nil
		default:
			return nil, &json.SyntaxError{Offset: int64(p.pos)}
		}
	}
}

func orderedJSONEqual(a, b *orderedJSON) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.kind != b.kind {
		return false
	}
	switch a.kind {
	case '{':
		if len(a.members) != len(b.members) {
			return false
		}
		ag := make(map[string][]*orderedJSON, len(a.members))
		bg := make(map[string][]*orderedJSON, len(b.members))
		for _, m := range a.members {
			ag[m.key] = append(ag[m.key], m.val)
		}
		for _, m := range b.members {
			bg[m.key] = append(bg[m.key], m.val)
		}
		if len(ag) != len(bg) {
			return false
		}
		for key, av := range ag {
			bv, ok := bg[key]
			if !ok || len(av) != len(bv) {
				return false
			}
			for i := range av {
				if !orderedJSONEqual(av[i], bv[i]) {
					return false
				}
			}
		}
		return true
	case '[':
		if len(a.elements) != len(b.elements) {
			return false
		}
		for i := range a.elements {
			if !orderedJSONEqual(a.elements[i], b.elements[i]) {
				return false
			}
		}
		return true
	case '"':
		ra, rb := bytes.TrimSpace(a.raw), bytes.TrimSpace(b.raw)
		if bytes.Equal(ra, rb) {
			return true
		}
		var as, bs string
		if json.Unmarshal(ra, &as) == nil && json.Unmarshal(rb, &bs) == nil {
			return as == bs
		}
		return false
	}
	ra, rb := bytes.TrimSpace(a.raw), bytes.TrimSpace(b.raw)
	if bytes.Equal(ra, rb) {
		return true
	}
	if jsonNumberKind(a.kind) && jsonNumberKind(b.kind) {
		ar, ok := new(big.Rat).SetString(string(ra))
		if !ok {
			return false
		}
		br, ok := new(big.Rat).SetString(string(rb))
		if !ok {
			return false
		}
		return ar.Cmp(br) == 0
	}
	return false
}

func jsonNumberKind(kind byte) bool {
	return kind == '-' || kind >= '0' && kind <= '9'
}

func detectJSONNewline(src []byte) string {
	if bytes.Contains(src, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func preserveConfigFormat(original []byte, next *ConfigFile) ([]byte, error) {
	canonical, err := json.Marshal(next)
	if err != nil {
		return nil, err
	}
	origRoot, err := parseOrderedJSON(original)
	if err != nil {
		return json.MarshalIndent(next, "", "  ")
	}
	nextRoot, err := parseOrderedJSON(canonical)
	if err != nil {
		return nil, err
	}
	rootStart, rootEnd := orderedRootSpan(original)
	patched := patchOrderedJSON(origRoot, nextRoot, "", false, "  ", detectJSONNewline(original))
	out := make([]byte, 0, len(original)-len(origRoot.raw)+len(patched))
	out = append(out, original[:rootStart]...)
	out = append(out, patched...)
	out = append(out, original[rootEnd:]...)
	return out, nil
}

func orderedRootSpan(src []byte) (int, int) {
	p := &orderedJSONParser{src: src}
	p.skipWS()
	start := p.pos
	if _, err := p.parseValue(); err != nil {
		return 0, len(src)
	}
	return start, p.pos
}

func patchOrderedJSON(orig, next *orderedJSON, parentIndent string, pretty bool, indentUnit, newline string) []byte {
	if orig != nil && orderedJSONEqual(orig, next) {
		return orig.raw
	}
	if next == nil {
		return nil
	}
	if orig != nil && orig.kind == '{' && next.kind == '{' {
		return patchOrderedObject(orig, next, parentIndent, newline)
	}
	return formatOrderedJSONValue(next, parentIndent, pretty, indentUnit, newline)
}

func hasNewline(b []byte) bool { return bytes.IndexByte(b, '\n') >= 0 }

func patchOrderedObject(orig, next *orderedJSON, parentIndent, newline string) []byte {
	pretty := hasNewline(orig.openTrail) || hasNewline(orig.closeLead)
	for _, sep := range orig.between {
		if hasNewline(sep) {
			pretty = true
			break
		}
	}
	indentUnit := "  "
	childIndent := parentIndent + indentUnit
	if pretty && len(orig.members) > 0 && hasNewline(orig.openTrail) {
		idx := bytes.LastIndexByte(orig.openTrail, '\n')
		candidate := string(orig.openTrail[idx+1:])
		if strings.HasPrefix(candidate, parentIndent) && len(candidate) > len(parentIndent) {
			childIndent = candidate
			indentUnit = candidate[len(parentIndent):]
		} else if candidate != "" {
			childIndent = candidate
		}
	} else if !pretty {
		childIndent = ""
	}
	nextMap := make(map[string]orderedMember, len(next.members))
	for _, m := range next.members {
		nextMap[m.key] = m
	}
	lastIndex := make(map[string]int, len(orig.members))
	for i, om := range orig.members {
		lastIndex[om.key] = i
	}
	origKeys := make(map[string]bool, len(orig.members))
	emitted := make(map[string]bool, len(orig.members))
	type renderedMember struct {
		keyRaw []byte
		colon  []byte
		val    []byte
	}
	colonStyle := []byte(": ")
	if !pretty {
		colonStyle = []byte(":")
	}
	if len(orig.members) > 0 {
		colonStyle = orig.members[0].colon
	}
	var rendered []renderedMember
	for _, om := range orig.members {
		origKeys[om.key] = true
		if emitted[om.key] {
			continue
		}
		nm, ok := nextMap[om.key]
		if !ok {
			continue
		}
		emitted[om.key] = true
		last := orig.members[lastIndex[om.key]]
		val := patchOrderedJSON(last.val, nm.val, childIndent, pretty, indentUnit, newline)
		rendered = append(rendered, renderedMember{keyRaw: om.keyRaw, colon: om.colon, val: val})
	}
	for _, nm := range next.members {
		if origKeys[nm.key] {
			continue
		}
		keyRaw, err := json.Marshal(nm.key)
		if err != nil {
			continue
		}
		val := formatOrderedJSONValue(nm.val, childIndent, pretty, indentUnit, newline)
		rendered = append(rendered, renderedMember{keyRaw: keyRaw, colon: colonStyle, val: val})
	}
	if len(rendered) == 0 {
		return []byte("{}")
	}
	var out bytes.Buffer
	out.WriteByte('{')
	if pretty {
		open := orig.openTrail
		if len(orig.members) == 0 || !hasNewline(open) {
			open = []byte(newline + childIndent)
		}
		out.Write(open)
		sep := []byte("," + newline + childIndent)
		if len(orig.between) > 0 && hasNewline(orig.between[0]) {
			sep = orig.between[0]
		}
		for i, m := range rendered {
			if i > 0 {
				out.Write(sep)
			}
			out.Write(m.keyRaw)
			out.Write(m.colon)
			out.Write(m.val)
		}
		close := orig.closeLead
		if len(orig.members) == 0 || !hasNewline(close) {
			close = []byte(newline + parentIndent)
		}
		out.Write(close)
	} else {
		out.Write(orig.openTrail)
		sep := []byte(",")
		if len(orig.between) > 0 {
			sep = orig.between[0]
		}
		for i, m := range rendered {
			if i > 0 {
				out.Write(sep)
			}
			out.Write(m.keyRaw)
			out.Write(m.colon)
			out.Write(m.val)
		}
		out.Write(orig.closeLead)
	}
	out.WriteByte('}')
	return out.Bytes()
}

func formatOrderedJSONValue(node *orderedJSON, prefix string, pretty bool, indentUnit, newline string) []byte {
	if node == nil {
		return nil
	}
	if !pretty || (node.kind != '{' && node.kind != '[') {
		return node.raw
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, node.raw, prefix, indentUnit); err != nil {
		return node.raw
	}
	data := buf.Bytes()
	if newline != "\n" {
		data = bytes.ReplaceAll(data, []byte("\n"), []byte(newline))
	}
	return data
}
