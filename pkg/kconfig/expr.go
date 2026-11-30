package kconfig

import (
	"fmt"
	"strconv"
	"strings"
)

// Expressions are stored in a flat table and referenced by index. The
// alternative -- an Expr interface holding sub-expressions -- is what the
// package used first, and yaegi (which interprets this package when vmake runs
// build.go) miscompiles interface calls made from methods over the model. An
// index table keeps every value that crosses a call plain ints and strings.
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

// noExpr is the index of "no condition", which always holds.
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

// evalTri is the tristate value of an expression (n=0, m=1, y=2). An index of
// noExpr means "no condition" and is y.
func (m *Model) evalTri(idx int) int {
	if idx < 0 {
		return 2
	}
	e := m.exprs[idx]
	switch e.op {
	case opLit:
		switch e.text {
		case "y":
			return 2
		case "m":
			return 1
		}
		// Strings and numbers are n in a logical context, which is what
		// kconfiglib does (with a warning).
		return 0
	case opRef:
		return m.refTri(e.text)
	case opNot:
		return 2 - m.evalTri(e.a)
	case opAnd:
		a := m.evalTri(e.a)
		if a == 0 {
			return 0
		}
		b := m.evalTri(e.b)
		if b < a {
			return b
		}
		return a
	case opOr:
		a := m.evalTri(e.a)
		if a == 2 {
			return 2
		}
		b := m.evalTri(e.b)
		if b > a {
			return b
		}
		return a
	}
	return m.compare(e)
}

// evalStr is the string value of an expression: a literal's text or a symbol's
// own value.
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
	return itoa(m.evalTri(idx))
}

// compare evaluates the relational operators. Numbers compare numerically only
// when both sides are numeric; two string symbols are compared lexicographically,
// which is what the reference specifies.
func (m *Model) compare(e exprNode) int {
	as, bs := m.evalStr(e.a), m.evalStr(e.b)
	cmp := 0
	if m.numericOperand(e.a) && m.numericOperand(e.b) {
		an, aerr := strconv.ParseInt(as, 0, 64)
		bn, berr := strconv.ParseInt(bs, 0, 64)
		if aerr == nil && berr == nil {
			switch {
			case an < bn:
				cmp = -1
			case an > bn:
				cmp = 1
			}
		}
	}
	if cmp == 0 {
		cmp = strings.Compare(as, bs)
	}
	ok := false
	switch e.op {
	case opEq:
		ok = cmp == 0
	case opNe:
		ok = cmp != 0
	case opLt:
		ok = cmp < 0
	case opLe:
		ok = cmp <= 0
	case opGt:
		ok = cmp > 0
	case opGe:
		ok = cmp >= 0
	}
	if ok {
		return 2
	}
	return 0
}

// orWith builds `a || b`, dropping absent conditions.
func (m *Model) orWith(a, b int) int {
	if a < 0 {
		return b
	}
	if b < 0 {
		return a
	}
	return m.addExpr(exprNode{op: opOr, a: a, b: b})
}

// conditionM rewrites a bare m constant in a conditional expression to
// `m && MODULES`, as kconfiglib does. Default values keep m as a plain
// tristate constant and are promoted to y later when modules are disabled.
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

// numericOperand reports whether an operand takes part in numeric comparison:
// a numeric literal, or a reference to an int/hex symbol.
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
		return m.syms[i].Type == Int || m.syms[i].Type == Hex
	}
	return false
}

// andWith builds `a && b`, dropping absent conditions.
func (m *Model) andWith(a, b int) int {
	if a < 0 {
		return b
	}
	if b < 0 {
		return a
	}
	return m.addExpr(exprNode{op: opAnd, a: a, b: b})
}

// exprScanner turns expression text into tokens.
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

// next returns the next token, or "" at the end. Quoted strings keep their
// quotes so a literal cannot be mistaken for a symbol name.
func (sc *exprScanner) next() (string, error) {
	sc.skipSpace()
	if sc.pos >= len(sc.s) {
		return "", nil
	}
	c := sc.s[sc.pos]
	if c == '"' || c == '\'' {
		start := sc.pos
		i := start + 1
		for i < len(sc.s) {
			if sc.s[i] == '\\' && i+1 < len(sc.s) {
				i += 2
				continue
			}
			if sc.s[i] == c {
				sc.pos = i + 1
				return sc.s[start : i+1], nil
			}
			i++
		}
		return "", fmt.Errorf("unterminated string in %q", sc.s[start:])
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

// parseExpr parses a conditional expression (`depends on`, `if`, `visible
// if`, ...). In that context the m constant means `m && MODULES`, which is how
// kconfiglib and the C implementation keep m unusable when modules are off.
func (m *Model) parseExpr(text string) (int, error) {
	return m.parseExprMode(text, true)
}

// parseExprMode parses an expression. cond selects the conditional rules; a
// `default` value uses cond=false, where m is a plain tristate constant.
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

func (m *Model) parseOr(sc *exprScanner, cond bool) (int, error) {
	left, err := m.parseAnd(sc, cond)
	if err != nil {
		return noExpr, err
	}
	for {
		tok, err := sc.next()
		if err != nil {
			return noExpr, err
		}
		if tok != "||" {
			sc.pos -= len(tok)
			return left, nil
		}
		right, err := m.parseAnd(sc, cond)
		if err != nil {
			return noExpr, err
		}
		left = m.addExpr(exprNode{op: opOr, a: left, b: right})
	}
}

func (m *Model) parseAnd(sc *exprScanner, cond bool) (int, error) {
	left, err := m.parseUnary(sc, cond)
	if err != nil {
		return noExpr, err
	}
	for {
		tok, err := sc.next()
		if err != nil {
			return noExpr, err
		}
		if tok != "&&" {
			sc.pos -= len(tok)
			return left, nil
		}
		right, err := m.parseUnary(sc, cond)
		if err != nil {
			return noExpr, err
		}
		left = m.addExpr(exprNode{op: opAnd, a: left, b: right})
	}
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
	var kind exprOp
	switch op {
	case "=":
		kind = opEq
	case "!=":
		kind = opNe
	case "<":
		kind = opLt
	case "<=":
		kind = opLe
	case ">":
		kind = opGt
	case ">=":
		kind = opGe
	default:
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

// nameOfExpr reports the symbol name a `select` target refers to.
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

func itoa(v int) string {
	switch v {
	case 2:
		return "y"
	case 1:
		return "m"
	}
	return "n"
}

// unquote strips the quotes a quoted token carries and resolves backslash
// escapes, matching kconfiglib's unescape().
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
