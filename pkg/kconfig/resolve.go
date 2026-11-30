package kconfig

import (
	"strconv"
	"strings"
)

// loadSeed applies a .config file to the symbols' user values. Missing symbols
// keep userSet=false and fall back to their defaults later, which is what
// kconfiglib's load_config does.
func (m *Model) loadSeed(text []byte) {
	for _, line := range strings.Split(string(text), "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#") {
			if name, ok := notSetName(t); ok {
				m.setUser(name, "n")
			}
			continue
		}
		eq := strings.Index(t, "=")
		if eq < 0 {
			m.warnf("unexpected data in the config: %q", t)
			continue
		}
		name := strings.TrimSpace(t[:eq])
		value := strings.TrimSpace(t[eq+1:])
		if strings.HasPrefix(value, `"`) {
			value = unquote(value)
		}
		m.setUser(name, value)
	}
}

func notSetName(line string) (string, bool) {
	const prefix = "# "
	const suffix = " is not set"
	if !strings.HasPrefix(line, prefix) || !strings.HasSuffix(line, suffix) {
		return "", false
	}
	return strings.TrimSpace(line[len(prefix) : len(line)-len(suffix)]), true
}

// setUser records a user value. The .config prefix is stripped from the name,
// matching kconfiglib's CONFIG_ handling.
func (m *Model) setUser(name, value string) {
	name = strings.TrimPrefix(name, m.prefix)
	i, ok := m.byName[name]
	if !ok {
		// A value for a symbol the tree no longer defines: kconfiglib warns
		// and keeps going.
		m.warnf("%s is set in the config but not defined by Kconfig", name)
		return
	}
	s := m.syms[i]
	if s.Type == Bool && userTri(value) == 1 {
		m.warnf("%s: m is not a valid value for a bool symbol; ignoring it", s.Name)
		return
	}
	s.userValue = value
	s.userSet = true
	m.syms[i] = s
	if s.choice >= 0 {
		// The last assignment wins, as it does when kconfiglib loads the
		// lines of a .config in order; a later "is not set" clears it again.
		if userTri(value) == 2 {
			m.choices[s.choice].userSelection = i
		} else if m.choices[s.choice].userSelection == i {
			m.choices[s.choice].userSelection = -1
		}
	}
}

// resolve computes every symbol's value to a fixed point. Selects create cycles
// that settle in a handful of iterations on this tree.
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

// finalize applies the write flags that do not depend on a symbol's value:
// `option env` symbols and the defconfig list symbol come from outside the
// configuration and are not written back.
func (m *Model) finalize() {
	for i := range m.syms {
		s := m.syms[i]
		if s.envVar != "" || s.transitional || i == m.defconfigList {
			s.writeToConf = false
			m.syms[i] = s
		}
	}
}

// modulesValue reports whether m is a usable value: kconfiglib rewrites the m
// constant to `m && MODULES`, so m is 1 only while MODULES is y or m.
func (m *Model) modulesValue() int {
	if m.modules < 0 || m.syms[m.modules].tri == 0 {
		return 0
	}
	return 1
}

// effectiveType is the type kconfiglib reports: a tristate symbol behaves as a
// bool when modules are disabled, and tristate members of a y-mode choice are
// booleans.
func (m *Model) effectiveType(i int) Type {
	s := m.syms[i]
	if s.Type != Tristate {
		return s.Type
	}
	if s.choice >= 0 && m.choices[s.choice].selection >= 0 {
		return Bool
	}
	if m.modulesValue() == 0 {
		return Bool
	}
	return Tristate
}

func (m *Model) markVisibility(node int) {
	n := m.nodes[node]
	n.visible = m.evalTri(n.dep) > 0 && m.evalTri(n.visibleIf) > 0
	m.nodes[node] = n
	for _, kid := range n.kids {
		m.markVisibility(kid)
	}
}

// visibility is the maximum prompt visibility of the symbol's definition,
// bounded by the effective dependencies.
func (m *Model) setVisible(i, vis int) { m.syms[i].visible = vis > 0 }

func (m *Model) visibility(i int) int {
	s := m.syms[i]
	vis := 0
	for _, p := range s.prompts {
		cond := 2
		if p.cond != noExpr {
			cond = m.evalTri(p.cond)
		}
		dep := 2
		if p.dep != noExpr {
			dep = m.evalTri(p.dep)
		}
		if v := minInt(cond, dep); v > vis {
			vis = v
		}
	}
	if vis == 1 && m.effectiveType(i) != Tristate {
		vis = 2
	}
	return vis
}

// selectValue is the OR of every `select SYM` that points at target, each
// limited by its condition and by the selecting symbol's own value.
func (m *Model) selectValue(target int) int {
	return m.reverseValue(target, false)
}

// implyValue is the same OR over `imply SYM`. Unlike select, it only raises the
// target's default, so calcBool applies it in the no-user-value branch.
func (m *Model) implyValue(target int) int {
	return m.reverseValue(target, true)
}

type reverseDep struct {
	source int
	cond   int
}

// indexReverseDeps groups select/imply relations by target. Without it every
// symbol would scan the whole symbol table, which is quadratic — fine for the
// 130-symbol LiteOS tree, far too slow for a Linux one.
func (m *Model) indexReverseDeps() {
	m.selectsTo = make(map[int][]reverseDep)
	m.impliesTo = make(map[int][]reverseDep)
	for i := range m.syms {
		for _, rel := range m.syms[i].selects {
			m.selectsTo[rel.Target] = append(m.selectsTo[rel.Target], reverseDep{source: i, cond: rel.Cond})
		}
		for _, rel := range m.syms[i].implies {
			m.impliesTo[rel.Target] = append(m.impliesTo[rel.Target], reverseDep{source: i, cond: rel.Cond})
		}
	}
}

func (m *Model) reverseValue(target int, imply bool) int {
	deps := m.selectsTo[target]
	if imply {
		deps = m.impliesTo[target]
	}
	best := 0
	for _, rel := range deps {
		cond := 2
		if rel.cond != noExpr {
			cond = m.evalTri(rel.cond)
		}
		if v := minInt(m.syms[rel.source].tri, cond); v > best {
			best = v
		}
	}
	return best
}

func userTri(value string) int {
	switch value {
	case "y":
		return 2
	case "m":
		return 1
	}
	return 0
}

// calcSym recomputes one symbol's value. It reports whether anything changed.
// The work is split per type: yaegi, which interprets this package when the
// build script calls it, mishandles one large function over these structures.
func (m *Model) calcSym(i int) bool {
	before := m.syms[i]
	vis := m.visibility(i)
	m.setVisible(i, vis)
	switch m.syms[i].Type {
	case Bool, Tristate:
		m.calcBool(i, vis)
	case String:
		m.calcString(i, vis)
	case Int, Hex:
		m.calcNumber(i, vis)
	default:
		m.syms[i].str = m.syms[i].Name
		m.syms[i].tri = 0
		m.syms[i].writeToConf = false
	}
	return !symEq(m.syms[i], before)
}

// calcBool resolves a bool symbol: user value, then the first active default,
// then selects.
func (m *Model) calcBool(i, vis int) {
	sym := m.syms[i]
	if sym.forced {
		val := userTri(sym.forceValue)
		sym.tri = val
		sym.str = itoa(val)
		sym.writeToConf = true
		m.syms[i] = sym
		return
	}
	if sym.choice >= 0 {
		// A choice member's value is decided by which member the choice
		// selected, not by its own defaults or user value. An unselected
		// choice hides its members: kconfiglib writes no line for them, which
		// is what leaves an optional choice out of the .config entirely.
		c := m.choices[sym.choice]
		selected := c.selection == i && vis > 0
		// A choice in y mode writes every member (the unselected ones as
		// "is not set"); an optional choice with no selection writes none,
		// and an invisible choice (its prompt condition is false) hides its
		// members the way kconfiglib does.
		shown := c.vis > 0 && (c.selection >= 0 || !c.optional) && vis > 0
		sym.tri = 0
		if selected {
			sym.tri = 2
		}
		sym.str = itoa(sym.tri)
		sym.writeToConf = shown
		m.syms[i] = sym
		return
	}

	val := 0
	write := vis != 0
	if vis > 0 && sym.userSet {
		val = minInt(userTri(sym.userValue), vis)
	} else {
		for _, d := range sym.defaults {
			cond := 2
			if d.Cond != noExpr {
				cond = m.evalTri(d.Cond)
			}
			if cond == 0 {
				continue
			}
			val = minInt(m.evalTri(d.Value), cond)
			if val > 0 {
				write = true
			}
			break
		}
		// A weak reverse dependency (imply) raises the default, but only
		// when the target's own dependencies hold and the user did not set a
		// value.
		if imp := m.implyValue(i); imp > 0 && m.evalTri(sym.directDep) > 0 {
			val = maxInt(val, imp)
			write = true
		}
	}
	if sel := m.selectValue(i); sel > 0 {
		val = maxInt(val, sel)
		write = true
	}
	if val == 1 && (m.effectiveType(i) == Bool || m.implyValue(i) == 2) {
		val = 2
	}
	sym.tri = val
	sym.str = itoa(val)
	sym.writeToConf = write
	m.syms[i] = sym
}

func (m *Model) calcString(i, vis int) {
	sym := m.syms[i]
	if sym.forced {
		sym.str = sym.forceValue
		sym.writeToConf = true
		m.syms[i] = sym
		return
	}
	val := ""
	write := vis != 0
	if vis > 0 && sym.userSet {
		val = sym.userValue
	} else {
		for _, d := range sym.defaults {
			cond := 2
			if d.Cond != noExpr {
				cond = m.evalTri(d.Cond)
			}
			if cond == 0 {
				continue
			}
			val = m.evalStr(d.Value)
			write = true
			break
		}
	}
	sym.str = val
	sym.writeToConf = write
	m.syms[i] = sym
}

func (m *Model) calcNumber(i, vis int) {
	sym := m.syms[i]
	if sym.forced {
		base := 10
		if sym.Type == Hex {
			base = 16
		}
		if n, ok := parseNum(sym.forceValue, sym.Type); ok {
			sym.str = formatNum(n, base)
			sym.writeToConf = true
		} else {
			m.warnf("%s: forced value %q is not a valid %s; ignoring it", sym.Name, sym.forceValue, sym.Type)
		}
		m.syms[i] = sym
		return
	}
	base := 10
	if sym.Type == Hex {
		base = 16
	}
	val := ""
	write := vis != 0
	low, high, hasRange := m.activeRange(sym)
	if vis > 0 && sym.userSet {
		if n, ok := parseNum(sym.userValue, sym.Type); ok {
			// A value the user typed outside the range is clamped, not
			// thrown away: the editor and the build must agree on what was
			// entered.
			n = m.clampNum(sym, n, low, high, hasRange, "user value")
			val = formatNum(n, base)
		} else {
			m.warnf("%s: user value %q is not a valid %s; ignoring it", sym.Name, sym.userValue, sym.Type)
		}
	}
	if val == "" {
		val = m.defaultStr(sym)
		if val != "" {
			write = true
			if n, ok := parseNum(val, sym.Type); ok {
				n = m.clampNum(sym, n, low, high, hasRange, "default value")
				val = formatNum(n, base)
			}
		}
	}
	sym.str = val
	sym.writeToConf = write
	m.syms[i] = sym
}

// clampNum bounds a numeric value to the active range, reporting the change so
// a configuration cannot silently differ from what was written.
func (m *Model) clampNum(sym Symbol, n, low, high int64, hasRange bool, what string) int64 {
	if !hasRange || (n >= low && n <= high) {
		return n
	}
	base := 10
	if sym.Type == Hex {
		base = 16
	}
	clamped := n
	if clamped < low {
		clamped = low
	}
	if clamped > high {
		clamped = high
	}
	m.warnf("%s: %s %s is outside the range [%s, %s]; using %s",
		sym.Name, what, formatNum(n, base), formatNum(low, base), formatNum(high, base), formatNum(clamped, base))
	return clamped
}

// parseNum reads an int or hex value. Hex accepts the 0x prefix the .config
// format allows to omit, and is always written back in canonical 0x form.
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

func (m *Model) defaultStr(sym Symbol) string {
	for _, d := range sym.defaults {
		cond := 2
		if d.Cond != noExpr {
			cond = m.evalTri(d.Cond)
		}
		if cond == 0 {
			continue
		}
		return m.evalStr(d.Value)
	}
	return ""
}

func symEq(a, b Symbol) bool {
	return a.tri == b.tri && a.str == b.str && a.visible == b.visible && a.writeToConf == b.writeToConf
}

func formatNum(n int64, base int) string {
	if base == 16 {
		return "0x" + strconv.FormatInt(n, 16)
	}
	return strconv.FormatInt(n, 10)
}

// activeRange returns the first range whose condition holds.
func (m *Model) activeRange(s Symbol) (low, high int64, ok bool) {
	for _, r := range s.ranges {
		if r.Cond != noExpr && m.evalTri(r.Cond) == 0 {
			continue
		}
		l, err1 := strconv.ParseInt(m.evalStr(r.Low), 0, 64)
		h, err2 := strconv.ParseInt(m.evalStr(r.High), 0, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		return l, h, true
	}
	return 0, 0, false
}

// calcChoice recomputes the choice's visibility and selection.
func (m *Model) calcChoice(ci int) bool {
	c := m.choices[ci]
	oldSel, oldVis := c.selection, c.vis

	c.vis = 0
	if c.prompt != "" {
		cond := 2
		if c.promptCond != noExpr {
			cond = m.evalTri(c.promptCond)
		}
		dep := 2
		if c.dep != noExpr {
			dep = m.evalTri(c.dep)
		}
		c.vis = minInt(cond, dep)
	}

	c.selection = -1
	if c.vis > 0 {
		if c.userSelection >= 0 && m.syms[c.userSelection].visible {
			c.selection = c.userSelection
		} else if !c.optional {
			// An optional choice may be left unselected; a non-optional one
			// falls back to its default or first visible member.
			for _, d := range c.defaults {
				name, ok := m.nameOfExpr(d.Value)
				if !ok {
					continue
				}
				if d.Cond != noExpr && m.evalTri(d.Cond) == 0 {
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
