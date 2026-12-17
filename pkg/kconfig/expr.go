package kconfig

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
)

type exprOp int

const (
	opLit exprOp = iota
	opRef
	opNot
	opAnd
	opOr
	opEq
	opNe
	opLt
	opLe
	opGt
	opGe
)

const noExpr = -1

type exprNode struct {
	op   exprOp
	a, b int
	text string
}

func (m *Model) addExpr(n exprNode) int {
	m.exprs = append(m.exprs, n)
	return len(m.exprs) - 1
}

func (m *Model) evalTri(idx int) tristate {
	if idx < 0 {
		return triY
	}
	e := m.exprs[idx]
	switch e.op {
	case opLit:
		return userTri(e.text)
	case opRef:
		return m.refTri(e.text)
	case opNot:
		return triY - m.evalTri(e.a)
	case opAnd:
		a := m.evalTri(e.a)
		if a == triN {
			return triN
		}
		return min(a, m.evalTri(e.b))
	case opOr:
		a := m.evalTri(e.a)
		if a == triY {
			return triY
		}
		return max(a, m.evalTri(e.b))
	}
	return m.compare(e)
}

func (m *Model) evalStr(idx int) string {
	if idx < 0 {
		return ""
	}
	e := m.exprs[idx]
	switch e.op {
	case opLit:
		return e.text
	case opRef:
		return m.refStr(e.text)
	}
	return m.evalTri(idx).String()
}

func (m *Model) compare(e exprNode) tristate {
	as, bs := m.evalStr(e.a), m.evalStr(e.b)
	c := 0
	if m.numericOperand(e.a) && m.numericOperand(e.b) {
		an, aerr := strconv.ParseInt(as, 0, 64)
		bn, berr := strconv.ParseInt(bs, 0, 64)
		if aerr == nil && berr == nil {
			c = cmp.Compare(an, bn)
		}
	}
	if c == 0 {
		c = strings.Compare(as, bs)
	}
	var ok bool
	switch e.op {
	case opEq:
		ok = c == 0
	case opNe:
		ok = c != 0
	case opLt:
		ok = c < 0
	case opLe:
		ok = c <= 0
	case opGt:
		ok = c > 0
	case opGe:
		ok = c >= 0
	}
	if ok {
		return triY
	}
	return triN
}

func (m *Model) combineExpr(op exprOp, a, b int) int {
	if a < 0 {
		return b
	}
	if b < 0 {
		return a
	}
	return m.addExpr(exprNode{op: op, a: a, b: b})
}

func (m *Model) orWith(a, b int) int {
	return m.combineExpr(opOr, a, b)
}

func (m *Model) andWith(a, b int) int {
	return m.combineExpr(opAnd, a, b)
}

func (m *Model) conditionM(idx int) int {
	e := m.exprs[idx]
	if e.op != opLit || e.text != "m" {
		return idx
	}
	if m.modulesRef < 0 {
		m.modulesRef = m.addExpr(exprNode{op: opRef, text: "MODULES"})
	}
	return m.addExpr(exprNode{op: opAnd, a: idx, b: m.modulesRef})
}

func (m *Model) numericOperand(idx int) bool {
	if idx < 0 {
		return false
	}
	e := m.exprs[idx]
	switch e.op {
	case opLit:
		_, err := strconv.ParseInt(e.text, 0, 64)
		return err == nil
	case opRef:
		i, ok := m.byName[e.text]
		if !ok {
			return false
		}
		return m.syms[i].typ == Int || m.syms[i].typ == Hex
	}
	return false
}

type exprScanner struct {
	s   string
	pos int
}

func newExprScanner(s string) *exprScanner { return &exprScanner{s: s} }

func (sc *exprScanner) skipSpace() {
	for sc.pos < len(sc.s) && (sc.s[sc.pos] == ' ' || sc.s[sc.pos] == '\t') {
		sc.pos++
	}
}

func (sc *exprScanner) next() (string, error) {
	sc.skipSpace()
	if sc.pos >= len(sc.s) {
		return "", nil
	}
	c := sc.s[sc.pos]
	if c == '"' || c == '\'' {
		end := closingQuote(sc.s[sc.pos:])
		if end < 0 {
			return "", fmt.Errorf("unterminated string in %q", sc.s[sc.pos:])
		}
		tok := sc.s[sc.pos : sc.pos+end+1]
		sc.pos += end + 1
		return tok, nil
	}
	for _, op := range []string{"&&", "||", "!=", "<=", ">=", "=", "!", "<", ">", "(", ")"} {
		if strings.HasPrefix(sc.s[sc.pos:], op) {
			sc.pos += len(op)
			return op, nil
		}
	}
	start := sc.pos
	for sc.pos < len(sc.s) {
		ch := sc.s[sc.pos]
		if ch == ' ' || ch == '\t' || strings.ContainsRune("&|!=<>()", rune(ch)) {
			break
		}
		sc.pos++
	}
	if start == sc.pos {
		return "", fmt.Errorf("unexpected character %q", sc.s[sc.pos])
	}
	return sc.s[start:sc.pos], nil
}

func (m *Model) parseExpr(text string) (int, error) {
	return m.parseExprMode(text, true)
}

func (m *Model) parseExprMode(text string, cond bool) (int, error) {
	if strings.TrimSpace(text) == "" {
		return noExpr, nil
	}
	sc := newExprScanner(text)
	e, err := m.parseOr(sc, cond)
	if err != nil {
		return noExpr, err
	}
	if tok, err := sc.next(); err != nil {
		return noExpr, err
	} else if tok != "" {
		return noExpr, fmt.Errorf("unexpected %q after expression %q", tok, text)
	}
	return e, nil
}

var compareOps = map[string]exprOp{
	"=":  opEq,
	"!=": opNe,
	"<":  opLt,
	"<=": opLe,
	">":  opGt,
	">=": opGe,
}

func (m *Model) parseBinary(sc *exprScanner, cond bool, sep string, op exprOp, next func(*exprScanner, bool) (int, error)) (int, error) {
	left, err := next(sc, cond)
	if err != nil {
		return noExpr, err
	}
	for {
		tok, err := sc.next()
		if err != nil {
			return noExpr, err
		}
		if tok != sep {
			sc.pos -= len(tok)
			return left, nil
		}
		right, err := next(sc, cond)
		if err != nil {
			return noExpr, err
		}
		left = m.addExpr(exprNode{op: op, a: left, b: right})
	}
}

func (m *Model) parseOr(sc *exprScanner, cond bool) (int, error) {
	return m.parseBinary(sc, cond, "||", opOr, m.parseAnd)
}

func (m *Model) parseAnd(sc *exprScanner, cond bool) (int, error) {
	return m.parseBinary(sc, cond, "&&", opAnd, m.parseUnary)
}

func (m *Model) parseUnary(sc *exprScanner, cond bool) (int, error) {
	tok, err := sc.next()
	if err != nil {
		return noExpr, err
	}
	if tok == "!" {
		inner, err := m.parseUnary(sc, cond)
		if err != nil {
			return noExpr, err
		}
		return m.addExpr(exprNode{op: opNot, a: inner}), nil
	}
	if tok == "(" {
		inner, err := m.parseOr(sc, cond)
		if err != nil {
			return noExpr, err
		}
		close, err := sc.next()
		if err != nil {
			return noExpr, err
		}
		if close != ")" {
			return noExpr, fmt.Errorf("missing ) in expression")
		}
		return inner, nil
	}
	left, err := m.parseOperand(tok)
	if err != nil {
		return noExpr, err
	}
	save := sc.pos
	op, err := sc.next()
	if err != nil {
		return noExpr, err
	}
	kind, ok := compareOps[op]
	if !ok {
		sc.pos = save
		if cond {
			left = m.conditionM(left)
		}
		return left, nil
	}
	rtok, err := sc.next()
	if err != nil {
		return noExpr, err
	}
	right, err := m.parseOperand(rtok)
	if err != nil {
		return noExpr, err
	}
	return m.addExpr(exprNode{op: kind, a: left, b: right}), nil
}

func (m *Model) parseOperand(tok string) (int, error) {
	if tok == "" {
		return noExpr, fmt.Errorf("missing operand")
	}
	if tok[0] == '"' || tok[0] == '\'' {
		return m.addExpr(exprNode{op: opLit, text: unquote(tok)}), nil
	}
	switch tok {
	case "y", "n", "m":
		return m.addExpr(exprNode{op: opLit, text: tok}), nil
	}
	if _, err := strconv.ParseInt(tok, 0, 64); err == nil {
		return m.addExpr(exprNode{op: opLit, text: tok}), nil
	}
	return m.addExpr(exprNode{op: opRef, text: tok}), nil
}

func (m *Model) nameOfExpr(idx int) (string, bool) {
	if idx < 0 {
		return "", false
	}
	e := m.exprs[idx]
	if e.op != opRef {
		return "", false
	}
	return e.text, true
}

func unquote(tok string) string {
	if len(tok) < 2 || (tok[0] != '"' && tok[0] != '\'') {
		return tok
	}
	inner := tok[1 : len(tok)-1]
	if !strings.Contains(inner, "\\") {
		return inner
	}
	var b strings.Builder
	for i := 0; i < len(inner); i++ {
		if inner[i] == '\\' && i+1 < len(inner) {
			i++
		}
		b.WriteByte(inner[i])
	}
	return b.String()
}
