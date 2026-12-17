package kconfig

import (
	"strconv"
	"strings"
)

func parseConfigLines(text string, onEntry func(name, value string), onInvalid func(line string)) {
	for line := range strings.SplitSeq(text, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#") {
			if name, ok := notSetName(t); ok {
				onEntry(name, "n")
			}
			continue
		}
		name, value, ok := strings.Cut(t, "=")
		if !ok {
			if onInvalid != nil {
				onInvalid(t)
			}
			continue
		}
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, `"`) {
			value = unquote(value)
		}
		onEntry(name, value)
	}
}

func (m *Model) loadSeed(text []byte) {
	parseConfigLines(string(text), m.setUser, func(t string) {
		m.warnf("unexpected data in the config: %q", t)
	})
}

func notSetName(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "# ")
	if !ok {
		return "", false
	}
	name, ok := strings.CutSuffix(rest, " is not set")
	if !ok {
		return "", false
	}
	return strings.TrimSpace(name), true
}

func (m *Model) setUser(name, value string) {
	name = strings.TrimPrefix(name, m.prefix)
	i, ok := m.byName[name]
	if !ok {
		m.warnf("%s is set in the config but not defined by Kconfig", name)
		return
	}
	s := m.syms[i]
	if s.typ == Bool && userTri(value) == triM {
		m.warnf("%s: m is not a valid value for a bool symbol; ignoring it", s.name)
		return
	}
	s.userValue = value
	s.userSet = true
	m.syms[i] = s
	if s.choice >= 0 {
		if userTri(value) == triY {
			m.choices[s.choice].userSelection = i
		} else if m.choices[s.choice].userSelection == i {
			m.choices[s.choice].userSelection = -1
		}
	}
}

func (m *Model) resolve() {
	for iter := 0; iter < 100; iter++ {
		m.markVisibility(m.root)
		changed := false
		for i := range m.choices {
			if m.calcChoice(i) {
				changed = true
			}
		}
		for i := range m.syms {
			if m.calcSym(i) {
				changed = true
			}
		}
		if !changed {
			m.finalize()
			return
		}
	}
	m.warnf("kconfig: values did not settle after 100 iterations")
	m.finalize()
}

func (m *Model) finalize() {
	for i := range m.syms {
		s := m.syms[i]
		if s.envVar != "" || s.transitional || i == m.defconfigList {
			s.writeToConf = false
			m.syms[i] = s
		}
	}
}

func (m *Model) modulesValue() tristate {
	if m.modules < 0 || m.syms[m.modules].tri == triN {
		return triN
	}
	return triM
}

func (m *Model) effectiveType(i int) Type {
	s := m.syms[i]
	if s.typ != Tristate {
		return s.typ
	}
	if s.choice >= 0 && m.choices[s.choice].selection >= 0 {
		return Bool
	}
	if m.modulesValue() == triN {
		return Bool
	}
	return Tristate
}

func (m *Model) markVisibility(nodeIdx int) {
	n := m.nodes[nodeIdx]
	n.visible = m.evalTri(n.dep) > triN && m.evalTri(n.visibleIf) > triN
	m.nodes[nodeIdx] = n
	for _, kid := range n.kids {
		m.markVisibility(kid)
	}
}

func (m *Model) visibility(i int) tristate {
	vis := triN
	for _, p := range m.syms[i].prompts {
		if v := min(m.evalTri(p.cond), m.evalTri(p.dep)); v > vis {
			vis = v
		}
	}
	if vis == triM && m.effectiveType(i) != Tristate {
		vis = triY
	}
	return vis
}

type reverseDep struct {
	source int
	cond   int
}

func (m *Model) indexReverseDeps() {
	m.selectsTo = make(map[int][]reverseDep)
	m.impliesTo = make(map[int][]reverseDep)
	for i := range m.syms {
		for _, rel := range m.syms[i].selects {
			m.selectsTo[rel.target] = append(m.selectsTo[rel.target], reverseDep{source: i, cond: rel.cond})
		}
		for _, rel := range m.syms[i].implies {
			m.impliesTo[rel.target] = append(m.impliesTo[rel.target], reverseDep{source: i, cond: rel.cond})
		}
	}
}

func (m *Model) reverseValue(deps []reverseDep) tristate {
	best := triN
	for _, rel := range deps {
		if v := min(m.syms[rel.source].tri, m.evalTri(rel.cond)); v > best {
			best = v
		}
	}
	return best
}

func (m *Model) activeDefault(defs []defaultDef) (defaultDef, tristate, bool) {
	for _, d := range defs {
		if cond := m.evalTri(d.cond); cond > triN {
			return d, cond, true
		}
	}
	return defaultDef{}, triN, false
}

func userTri(value string) tristate {
	switch value {
	case "y":
		return triY
	case "m":
		return triM
	}
	return triN
}

func (m *Model) calcSym(i int) bool {
	before := m.syms[i]
	vis := m.visibility(i)
	m.syms[i].visible = vis > triN
	switch m.syms[i].typ {
	case Bool, Tristate:
		m.calcBool(i, vis)
	case String:
		m.calcString(i, vis)
	case Int, Hex:
		m.calcNumber(i, vis)
	default:
		m.syms[i].str = m.syms[i].name
		m.syms[i].tri = triN
		m.syms[i].writeToConf = false
	}
	return !symEq(m.syms[i], before)
}

func (m *Model) calcBool(i int, vis tristate) {
	sym := m.syms[i]
	if sym.forced {
		val := userTri(sym.forceValue)
		sym.tri = val
		sym.str = val.String()
		sym.writeToConf = true
		m.syms[i] = sym
		return
	}
	if sym.choice >= 0 {
		c := m.choices[sym.choice]
		selected := c.selection == i && vis > triN
		shown := c.vis > triN && (c.selection >= 0 || !c.optional) && vis > triN
		sym.tri = triN
		if selected {
			sym.tri = triY
		}
		sym.str = sym.tri.String()
		sym.writeToConf = shown
		m.syms[i] = sym
		return
	}

	val := triN
	write := vis != triN
	if vis > triN && sym.userSet {
		val = min(userTri(sym.userValue), vis)
	} else {
		if d, cond, ok := m.activeDefault(sym.defaults); ok {
			val = min(m.evalTri(d.value), cond)
			if val > triN {
				write = true
			}
		}
		if imp := m.reverseValue(m.impliesTo[i]); imp > triN && m.evalTri(sym.directDep) > triN {
			val = max(val, imp)
			write = true
		}
	}
	if sel := m.reverseValue(m.selectsTo[i]); sel > triN {
		val = max(val, sel)
		write = true
	}
	if val == triM && (m.effectiveType(i) == Bool || m.reverseValue(m.impliesTo[i]) == triY) {
		val = triY
	}
	sym.tri = val
	sym.str = val.String()
	sym.writeToConf = write
	m.syms[i] = sym
}

func (m *Model) calcString(i int, vis tristate) {
	sym := m.syms[i]
	if sym.forced {
		sym.str = sym.forceValue
		sym.writeToConf = true
		m.syms[i] = sym
		return
	}
	val := ""
	write := vis != triN
	if vis > triN && sym.userSet {
		val = sym.userValue
	} else if d, _, ok := m.activeDefault(sym.defaults); ok {
		val = m.evalStr(d.value)
		write = true
	}
	sym.str = val
	sym.writeToConf = write
	m.syms[i] = sym
}

func numBase(t Type) int {
	if t == Hex {
		return 16
	}
	return 10
}

func (m *Model) calcNumber(i int, vis tristate) {
	sym := m.syms[i]
	base := numBase(sym.typ)
	if sym.forced {
		if n, ok := parseNum(sym.forceValue, sym.typ); ok {
			sym.str = formatNum(n, base)
			sym.writeToConf = true
		} else {
			m.warnf("%s: forced value %q is not a valid %s; ignoring it", sym.name, sym.forceValue, sym.typ)
		}
		m.syms[i] = sym
		return
	}
	val := ""
	write := vis != triN
	low, high, hasRange := m.activeRange(sym)
	if vis > triN && sym.userSet {
		if n, ok := parseNum(sym.userValue, sym.typ); ok {
			n = m.clampNum(sym, n, low, high, hasRange, "user value")
			val = formatNum(n, base)
		} else {
			m.warnf("%s: user value %q is not a valid %s; ignoring it", sym.name, sym.userValue, sym.typ)
		}
	}
	if val == "" {
		if d, _, ok := m.activeDefault(sym.defaults); ok {
			if val = m.evalStr(d.value); val != "" {
				write = true
				if n, ok := parseNum(val, sym.typ); ok {
					n = m.clampNum(sym, n, low, high, hasRange, "default value")
					val = formatNum(n, base)
				}
			}
		}
	}
	sym.str = val
	sym.writeToConf = write
	m.syms[i] = sym
}

func (m *Model) clampNum(sym symbol, n, low, high int64, hasRange bool, what string) int64 {
	if !hasRange || (n >= low && n <= high) {
		return n
	}
	base := numBase(sym.typ)
	clamped := min(max(n, low), high)
	m.warnf("%s: %s %s is outside the range [%s, %s]; using %s",
		sym.name, what, formatNum(n, base), formatNum(low, base), formatNum(high, base), formatNum(clamped, base))
	return clamped
}

func parseNum(text string, t Type) (int64, bool) {
	text = strings.TrimSpace(text)
	if t != Hex {
		n, err := strconv.ParseInt(text, 10, 64)
		return n, err == nil
	}
	neg := false
	if strings.HasPrefix(text, "-") || strings.HasPrefix(text, "+") {
		neg = text[0] == '-'
		text = text[1:]
	}
	text = strings.TrimPrefix(strings.TrimPrefix(text, "0x"), "0X")
	if text == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(text, 16, 64)
	if err != nil {
		return 0, false
	}
	if neg {
		n = -n
	}
	return n, true
}

func symEq(a, b symbol) bool {
	return a.tri == b.tri && a.str == b.str && a.visible == b.visible && a.writeToConf == b.writeToConf
}

func formatNum(n int64, base int) string {
	if base == 16 {
		return "0x" + strconv.FormatInt(n, 16)
	}
	return strconv.FormatInt(n, 10)
}

func (m *Model) activeRange(s symbol) (low, high int64, ok bool) {
	for _, r := range s.ranges {
		if m.evalTri(r.cond) == triN {
			continue
		}
		l, err1 := strconv.ParseInt(m.evalStr(r.low), 0, 64)
		h, err2 := strconv.ParseInt(m.evalStr(r.high), 0, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		return l, h, true
	}
	return 0, 0, false
}

func (m *Model) calcChoice(ci int) bool {
	c := m.choices[ci]
	oldSel, oldVis := c.selection, c.vis

	c.vis = triN
	if c.prompt != "" {
		c.vis = min(m.evalTri(c.promptCond), m.evalTri(c.dep))
	}

	c.selection = -1
	if c.vis > triN {
		if c.userSelection >= 0 && m.syms[c.userSelection].visible {
			c.selection = c.userSelection
		} else if !c.optional {
			for _, d := range c.defaults {
				name, ok := m.nameOfExpr(d.value)
				if !ok || m.evalTri(d.cond) == triN {
					continue
				}
				if idx, ok := m.byName[name]; ok && m.syms[idx].visible {
					c.selection = idx
					break
				}
			}
			if c.selection < 0 {
				for _, member := range c.members {
					if m.syms[member].visible {
						c.selection = member
						break
					}
				}
			}
		}
	}
	m.choices[ci] = c
	return c.selection != oldSel || c.vis != oldVis
}
