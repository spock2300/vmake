package kconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// parser walks Kconfig files and builds the menu tree. Blocks nest through a
// stack of node indices; property lines attach to the last config or choice.
type parser struct {
	m     *Model
	stack []int
	last  int // node that accepts properties, or -1
}

func (p *parser) cur() int { return p.stack[len(p.stack)-1] }

func (p *parser) parseFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("kconfig: read %s: %w", path, err)
	}
	depth := len(p.stack)
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		// A trailing backslash joins the next line without a separator, the
		// way the kernel's Kconfig preprocessor does.
		for strings.HasSuffix(raw, "\\") && i+1 < len(lines) {
			i++
			raw = raw[:len(raw)-1] + lines[i]
		}
		line := stripComment(raw)
		if strings.TrimSpace(line) == "" {
			continue
		}
		// A bare macro call is allowed for its side effects, and must expand
		// to nothing (Linux uses $(error-if,...) this way).
		if strings.HasPrefix(strings.TrimSpace(line), "$(") {
			if _, err := p.m.expandText(strings.TrimSpace(line), path, i+1); err != nil {
				return p.errAt(path, i+1, err)
			}
			continue
		}
		if name, op, value, ok := splitAssignment(line); ok {
			if err := p.assign(name, op, value, path, i+1); err != nil {
				return p.errAt(path, i+1, err)
			}
			continue
		}
		p.m.curFile, p.m.curLine = path, i+1
		word, rest := splitKeyword(line)
		// A default value is expanded by parseValue, not here: a macro that
		// occupies the whole value is one token, and its expansion may contain
		// spaces (the compiler version strings in init/Kconfig do).
		if word != "help" && word != "---help---" && word != "default" {
			expanded, err := p.m.expandText(rest, path, i+1)
			if err != nil {
				return p.errAt(path, i+1, err)
			}
			rest = expanded
		}
		switch word {
		case "mainmenu":
			prompt, _, err := p.m.parsePrompt(rest)
			if err != nil {
				return p.errAt(path, i+1, err)
			}
			p.m.mainmenu = prompt
		case "menu":
			prompt, cond, err := p.m.parsePrompt(rest)
			if err != nil {
				return p.errAt(path, i+1, err)
			}
			p.push(Node{kind: KindMenu, prompt: prompt, promptCond: cond, sym: -1, choice: -1, visibleIf: noExpr, indent: leadingSpace(raw)})
		case "endmenu":
			if err := p.pop(KindMenu, path, i+1); err != nil {
				return err
			}
		case "comment":
			prompt, cond, err := p.m.parsePrompt(rest)
			if err != nil {
				return p.errAt(path, i+1, err)
			}
			p.last = p.attach(Node{kind: KindComment, prompt: prompt, promptCond: cond, sym: -1, choice: -1, visibleIf: noExpr, indent: leadingSpace(raw)})
		case "choice":
			c := len(p.m.choices)
			p.m.choices = append(p.m.choices, Choice{userSelection: -1, selection: -1, dep: noExpr, promptCond: noExpr})
			p.push(Node{kind: KindChoice, choice: c, sym: -1, visibleIf: noExpr, indent: leadingSpace(raw)})
		case "endchoice":
			if err := p.pop(KindChoice, path, i+1); err != nil {
				return err
			}
		case "if":
			cond, err := p.m.parseExpr(rest)
			if err != nil {
				return p.errAt(path, i+1, err)
			}
			p.push(Node{kind: KindIf, localDeps: []int{cond}, sym: -1, choice: -1, visibleIf: noExpr, indent: leadingSpace(raw)})
		case "endif":
			if err := p.pop(KindIf, path, i+1); err != nil {
				return err
			}
		case "source", "rsource", "osource", "orsource":
			if err := p.source(word, rest, path, i+1); err != nil {
				return err
			}
		case "config", "menuconfig":
			name := strings.TrimSpace(rest)
			if name == "" {
				return p.errAt(path, i+1, fmt.Errorf("config without a name"))
			}
			idx := p.m.get(name)
			s := &p.m.syms[idx]
			if !s.defined {
				s.defined = true
				s.order = len(p.m.defs)
				p.m.defs = append(p.m.defs, idx)
			}
			n := Node{kind: KindConfig, sym: idx, choice: -1, indent: leadingSpace(raw), promptCond: noExpr, dep: noExpr, visibleIf: noExpr}
			p.attach(n)
			// The just-attached node is the last one appended.
			nodeIdx := len(p.m.nodes) - 1
			if ci := p.enclosingChoice(); ci >= 0 {
				p.m.syms[idx].choice = ci
				p.m.choices[ci].members = append(p.m.choices[ci].members, idx)
			}
			p.last = nodeIdx
		case "help", "---help---":
			block, next := helpBlock(lines, i)
			if p.last >= 0 {
				p.m.nodes[p.last].help = block
				if ci := p.m.nodes[p.last].choice; ci >= 0 {
					p.m.choices[ci].help = block
				}
			}
			i = next - 1
		default:
			if p.last < 0 {
				return p.errAt(path, i+1, fmt.Errorf("unexpected %q", word))
			}
			if err := p.property(p.last, word, rest); err != nil {
				return p.errAt(path, i+1, err)
			}
		}
	}
	if len(p.stack) != depth {
		return fmt.Errorf("kconfig: %s: unclosed %v block", displayPath(p.m.in.Repo, path), p.m.nodes[p.cur()].kind)
	}
	return nil
}

func (p *parser) errAt(path string, line int, err error) error {
	return fmt.Errorf("kconfig: %s:%d: %w", displayPath(p.m.in.Repo, path), line, err)
}

// attach appends a child of the current block and returns its index.
func (p *parser) attach(n Node) int {
	parent := p.cur()
	n.parent = parent
	idx := p.m.addNode(n)
	p.m.nodes[parent].kids = append(p.m.nodes[parent].kids, idx)
	return idx
}

func (p *parser) push(n Node) {
	idx := p.attach(n)
	p.stack = append(p.stack, idx)
	p.last = idx
}

func (p *parser) pop(kind nodeKind, path string, line int) error {
	cur := p.cur()
	if p.m.nodes[cur].kind != kind {
		return p.errAt(path, line, fmt.Errorf("unexpected block end, open block is %v", p.m.nodes[cur].kind))
	}
	p.stack = p.stack[:len(p.stack)-1]
	p.last = -1
	// After a block ends the enclosing block may still accept properties.
	for i := len(p.stack) - 1; i >= 0; i-- {
		k := p.m.nodes[p.stack[i]].kind
		if k == KindChoice || k == KindMenu {
			p.last = p.stack[i]
			break
		}
	}
	return nil
}

func (p *parser) enclosingChoice() int {
	for i := len(p.stack) - 1; i >= 0; i-- {
		idx := p.stack[i]
		if p.m.nodes[idx].kind == KindChoice {
			return p.m.nodes[idx].choice
		}
	}
	return -1
}

// lastIndent is the indentation of the node whose help block is starting.
func (p *parser) lastIndent() int {
	if p.last < 0 {
		return 0
	}
	return p.m.nodes[p.last].indent
}

// property handles one property line of the node last.
func (p *parser) property(node int, key, rest string) error {
	n := &p.m.nodes[node]
	isChoice := n.kind == KindChoice
	switch key {
	case "bool", "boolean":
		return p.setType(node, Bool, rest)
	case "tristate":
		return p.setType(node, Tristate, rest)
	case "def_bool":
		return p.setTypeAndDefault(node, Bool, rest)
	case "def_tristate":
		return p.setTypeAndDefault(node, Tristate, rest)
	case "def_string":
		return p.setTypeAndDefault(node, String, rest)
	case "def_int":
		return p.setTypeAndDefault(node, Int, rest)
	case "def_hex":
		return p.setTypeAndDefault(node, Hex, rest)
	case "modules":
		return p.setModules(node)
	case "transitional":
		if n := &p.m.nodes[node]; n.sym < 0 {
			return fmt.Errorf("transitional outside a config block")
		} else {
			p.m.syms[n.sym].transitional = true
		}
		return nil
	case "string":
		return p.setType(node, String, rest)
	case "int":
		return p.setType(node, Int, rest)
	case "hex":
		return p.setType(node, Hex, rest)
	case "prompt":
		prompt, cond, err := p.m.parsePrompt(rest)
		if err != nil {
			return err
		}
		n.prompt, n.promptCond = prompt, cond
		return nil
	case "default":
		value, cond, err := p.m.parseValue(rest)
		if err != nil {
			return err
		}
		if isChoice {
			ci := n.choice
			p.m.choices[ci].defaults = append(p.m.choices[ci].defaults, Default{Value: value, Cond: cond, Owner: node})
			return nil
		}
		if n.sym < 0 {
			return fmt.Errorf("default outside a config block")
		}
		si := n.sym
		p.m.syms[si].defaults = append(p.m.syms[si].defaults, Default{Value: value, Cond: cond, Owner: node})
		return nil
	case "depends":
		rest = strings.TrimSpace(rest)
		if !strings.HasPrefix(rest, "on") {
			return fmt.Errorf("expected `depends on`, got %q", rest)
		}
		cond, err := p.m.parseExpr(strings.TrimSpace(rest[2:]))
		if err != nil {
			return err
		}
		n.localDeps = append(n.localDeps, cond)
		return nil
	case "select":
		if n.sym < 0 {
			return fmt.Errorf("select outside a config block")
		}
		target, cond, err := p.m.parseValue(rest)
		if err != nil {
			return err
		}
		name, ok := p.m.nameOfExpr(target)
		if !ok {
			return fmt.Errorf("select expects a symbol name")
		}
		ti := p.m.get(name)
		si := n.sym
		p.m.syms[si].selects = append(p.m.syms[si].selects, Select{Target: ti, Cond: cond, Owner: node})
		return nil
	case "imply":
		if n.sym < 0 {
			return fmt.Errorf("imply outside a config block")
		}
		target, cond, err := p.m.parseValue(rest)
		if err != nil {
			return err
		}
		name, ok := p.m.nameOfExpr(target)
		if !ok {
			return fmt.Errorf("imply expects a symbol name")
		}
		si := n.sym
		p.m.syms[si].implies = append(p.m.syms[si].implies, Select{Target: p.m.get(name), Cond: cond, Owner: node})
		return nil
	case "range":
		low, high, cond, err := p.m.parseRange(rest)
		if err != nil {
			return err
		}
		if n.sym < 0 {
			return fmt.Errorf("range outside a config block")
		}
		si := n.sym
		p.m.syms[si].ranges = append(p.m.syms[si].ranges, Range{Low: low, High: high, Cond: cond, Owner: node})
		return nil
	case "optional":
		if !isChoice {
			return fmt.Errorf("optional is only valid for choices")
		}
		p.m.choices[n.choice].optional = true
		return nil
	case "visible":
		rest = strings.TrimSpace(rest)
		if !strings.HasPrefix(rest, "if") {
			return fmt.Errorf("expected `visible if`, got %q", rest)
		}
		if n.kind != KindMenu {
			return fmt.Errorf("visible if is only valid for menus")
		}
		cond, err := p.m.parseExpr(strings.TrimSpace(rest[2:]))
		if err != nil {
			return err
		}
		n.visibleIf = cond
		return nil
	case "option":
		return p.option(node, strings.TrimSpace(rest))
	}
	return fmt.Errorf("unknown property %q", key)
}

// setTypeAndDefault implements def_bool/def_tristate/def_string/def_int/
// def_hex: a type line plus one unconditional default.
func (p *parser) setTypeAndDefault(node int, t Type, rest string) error {
	if p.m.nodes[node].sym < 0 {
		return fmt.Errorf("%s outside a config block", t)
	}
	value, cond, err := p.m.parseValue(rest)
	if err != nil {
		return err
	}
	if err := p.setType(node, t, ""); err != nil {
		return err
	}
	si := p.m.nodes[node].sym
	p.m.syms[si].defaults = append(p.m.syms[si].defaults, Default{Value: value, Cond: cond, Owner: node})
	return nil
}

// setModules marks the symbol as MODULES. Values of m are only usable while
// MODULES is not n.
func (p *parser) setModules(node int) error {
	n := &p.m.nodes[node]
	if n.sym < 0 {
		return fmt.Errorf("modules outside a config block")
	}
	p.m.modules = n.sym
	if name := p.m.syms[n.sym].Name; name != "MODULES" {
		p.m.warnf("%s carries `modules`; the symbol should be named MODULES", name)
	}
	return nil
}

// option handles the legacy `option ...` forms.
func (p *parser) option(node int, rest string) error {
	n := &p.m.nodes[node]
	switch {
	case rest == "modules":
		return p.setModules(node)
	case rest == "defconfig_list":
		if n.sym >= 0 && p.m.defconfigList < 0 {
			p.m.defconfigList = n.sym
			return nil
		}
	case rest == "allnoconfig_y":
		if n.sym >= 0 {
			p.m.syms[n.sym].allnoconfigY = true
			return nil
		}
	case strings.HasPrefix(rest, "env="):
		name, err := envVarName(strings.TrimSpace(rest[len("env="):]))
		if err != nil {
			return err
		}
		if n.sym < 0 {
			return fmt.Errorf("option env outside a config block")
		}
		si := n.sym
		p.m.syms[si].envVar = name
		if value, ok := p.m.in.Env[name]; ok {
			p.m.syms[si].defaults = append(p.m.syms[si].defaults, Default{
				Value: p.m.addExpr(exprNode{op: opLit, text: value}),
				Cond:  noExpr,
				Owner: node,
			})
		} else {
			p.m.warnf("%s has option env=%q but the variable is not set", p.m.syms[si].Name, name)
		}
		return nil
	}
	p.m.warnf("option %s is not modelled; ignoring it", rest)
	return nil
}

// envVarName reads the variable name of `option env="VAR"`.
func envVarName(rest string) (string, error) {
	if rest == "" || (rest[0] != '"' && rest[0] != '\'') {
		return "", fmt.Errorf("option env expects a quoted variable name")
	}
	end := closingQuote(rest)
	if end < 0 {
		return "", fmt.Errorf("unterminated option env name")
	}
	return unquote(rest[:end+1]), nil
}

func (p *parser) setType(node int, t Type, rest string) error {
	n := &p.m.nodes[node]
	if n.sym < 0 && n.choice < 0 {
		return fmt.Errorf("type declaration outside a config or choice block")
	}
	prompt, cond, err := p.m.parsePrompt(rest)
	if err != nil {
		return err
	}
	if n.sym >= 0 {
		si := n.sym
		s := &p.m.syms[si]
		if s.Type != Unknown && s.Type != t {
			// kconfiglib warns and lets the last definition win.
			p.m.warnf("%s: defined with multiple types (%s and %s); using %s", s.Name, s.Type, t, t)
		}
		s.Type = t
	}
	if prompt != "" {
		n.prompt, n.promptCond = prompt, cond
	}
	return nil
}

// parsePrompt splits `"text" [if COND]` or `[if COND]`.
func (m *Model) parsePrompt(rest string) (string, int, error) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", noExpr, nil
	}
	var text string
	if rest[0] == '"' || rest[0] == '\'' {
		end := closingQuote(rest)
		if end < 0 {
			return "", noExpr, fmt.Errorf("unterminated prompt string")
		}
		text = unquote(rest[:end+1])
		rest = strings.TrimSpace(rest[end+1:])
	}
	if rest == "" {
		return text, noExpr, nil
	}
	if !strings.HasPrefix(rest, "if") {
		return "", noExpr, fmt.Errorf("unexpected %q after prompt", rest)
	}
	cond, err := m.parseExpr(strings.TrimSpace(rest[2:]))
	if err != nil {
		return "", noExpr, err
	}
	return text, cond, nil
}

// parseValue splits `<value> [if COND]` and parses the value as a full
// expression: `default A && B` is the expression the language describes, not a
// symbol named A followed by tokens that are silently dropped.
func (m *Model) parseValue(rest string) (int, int, error) {
	valueText, condText := splitIf(rest)
	if valueText == "" {
		return noExpr, noExpr, fmt.Errorf("missing value")
	}
	value, err := m.parseValueText(valueText)
	if err != nil {
		return noExpr, noExpr, err
	}
	cond := noExpr
	if condText != "" {
		expanded, err := m.expandHere(condText)
		if err != nil {
			return noExpr, noExpr, err
		}
		cond, err = m.parseExpr(expanded)
		if err != nil {
			return noExpr, noExpr, err
		}
	}
	return value, cond, nil
}

// parseValueText expands and parses one default value. A macro that makes up
// the whole value is a single token: its expansion is a literal string, which
// is why `default $(shell,cmd)` can hold spaces and quotes safely.
func (m *Model) parseValueText(text string) (int, error) {
	if isMacroOnly(text) {
		out, err := m.expandHere(text)
		if err != nil {
			return noExpr, err
		}
		return m.addExpr(exprNode{op: opLit, text: out}), nil
	}
	expanded, err := m.expandHere(text)
	if err != nil {
		return noExpr, err
	}
	return m.parseExprMode(expanded, false)
}

// isMacroOnly reports whether text is exactly one $(...) call.
func isMacroOnly(text string) bool {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "$(") {
		return false
	}
	end, err := macroEnd(text, 2)
	return err == nil && end == len(text)-1
}

// splitIf splits `<value> [if COND]` at the top-level `if` keyword. Quoted
// strings and $(...) calls are skipped, so a `default "if"` and a macro
// containing " if " keep their value.
func splitIf(rest string) (string, string) {
	for i := 0; i < len(rest); {
		switch {
		case rest[i] == '"' || rest[i] == '\'':
			end := closingQuote(rest[i:])
			if end < 0 {
				return strings.TrimSpace(rest), ""
			}
			i += end + 1
		case rest[i] == '$' && i+1 < len(rest) && rest[i+1] == '(':
			end, err := macroEnd(rest, i+2)
			if err != nil {
				return strings.TrimSpace(rest), ""
			}
			i = end + 1
		case strings.HasPrefix(rest[i:], "if") && (i == 0 || isSpace(rest[i-1])) &&
			(i+2 == len(rest) || isSpace(rest[i+2])):
			return strings.TrimSpace(rest[:i]), strings.TrimSpace(rest[i+2:])
		default:
			i++
		}
	}
	return strings.TrimSpace(rest), ""
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' }

func (m *Model) parseRange(rest string) (int, int, int, error) {
	sc := newExprScanner(rest)
	lowTok, err := sc.next()
	if err != nil {
		return noExpr, noExpr, noExpr, err
	}
	highTok, err := sc.next()
	if err != nil {
		return noExpr, noExpr, noExpr, err
	}
	low, err := m.parseOperand(lowTok)
	if err != nil {
		return noExpr, noExpr, noExpr, err
	}
	high, err := m.parseOperand(highTok)
	if err != nil {
		return noExpr, noExpr, noExpr, err
	}
	save := sc.pos
	next, err := sc.next()
	if err != nil {
		return noExpr, noExpr, noExpr, err
	}
	if next != "if" {
		sc.pos = save
		return low, high, noExpr, nil
	}
	cond, err := m.parseExpr(strings.TrimSpace(rest[sc.pos:]))
	if err != nil {
		return noExpr, noExpr, noExpr, err
	}
	return low, high, cond, nil
}

// source reads an included file at the current position.
func (p *parser) source(kind, rest, from string, line int) error {
	path, err := sourcePath(kind, rest)
	if err != nil {
		return p.errAt(from, line, err)
	}
	var full string
	if filepath.IsAbs(path) {
		full = filepath.Clean(path)
	} else if kind == "rsource" || kind == "orsource" {
		full = filepath.Join(filepath.Dir(from), path)
	} else {
		full = filepath.Join(p.m.in.Repo, path)
	}
	optional := kind == "osource" || kind == "orsource"
	if matches, _ := filepath.Glob(full); len(matches) > 0 {
		for _, match := range matches {
			if err := p.parseFile(match); err != nil {
				return err
			}
		}
		return nil
	}
	if _, err := os.Stat(full); err == nil {
		// Files outside the checkout are read when they exist: that is how the
		// board package's Kconfig arrives through $(DEVICE_PATH).
		return p.parseFile(full)
	}
	if optional {
		return nil
	}
	if isExternal(path) {
		// OpenHarmony trees the kernel sources but this project does not check
		// out (the HDF core, device/board, device/soc). The upstream build
		// satisfies them with a staged symlink tree and an empty stub; here
		// they simply contribute nothing.
		return nil
	}
	return p.errAt(from, line, fmt.Errorf("source %q not found", displayPath(p.m.in.Repo, full)))
}

// isExternal reports whether an outside-the-checkout path is one of the
// OpenHarmony trees this project intentionally does not have, as opposed to a
// typo.
func isExternal(path string) bool {
	return strings.Contains(path, "drivers/hdf_core") ||
		strings.Contains(path, "device/board") ||
		strings.Contains(path, "device/soc")
}

func sourcePath(kind, rest string) (string, error) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", fmt.Errorf("%s without a path", kind)
	}
	if rest[0] == '"' || rest[0] == '\'' {
		end := closingQuote(rest)
		if end < 0 {
			return "", fmt.Errorf("unterminated %s path", kind)
		}
		return unquote(rest[:end+1]), nil
	}
	return rest, nil
}

// closingQuote returns the index of the quote closing the string that starts at
// 0, or -1. Both quote styles are accepted, as the language reference lists
// them.
func closingQuote(s string) int {
	quote := s[0]
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == quote {
			return i
		}
	}
	return -1
}

// helpBlock reads the lines after a help keyword. The block is delimited by
// the indentation of the first non-blank help line, as kconfiglib does: text
// may be indented exactly like the `help` keyword itself (init/Kconfig does
// that), and an indented choice body ends the block (kernel/Kconfig.hz).
func helpBlock(lines []string, keyword int) (string, int) {
	i := keyword + 1
	indent := 0
	for ; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			continue
		}
		indent = leadingSpace(lines[i])
		break
	}
	if indent == 0 {
		return "", i
	}
	var out []string
	for ; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" {
			out = append(out, "")
			continue
		}
		if leadingSpace(line) < indent {
			break
		}
		out = append(out, strings.TrimSpace(line))
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n"), i
}

// leadingSpace is the display column of the first non-blank character, with
// tabs expanded to multiples of eight like kconfiglib's expandtabs().
func leadingSpace(s string) int {
	n := 0
	for _, r := range s {
		switch r {
		case ' ':
			n++
		case '\t':
			n += 8 - n%8
		default:
			return n
		}
	}
	return n
}

// stripComment removes a # comment, leaving quoted text alone.
func stripComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		switch {
		case quote != 0:
			if s[i] == '\\' {
				i++
			} else if s[i] == quote {
				quote = 0
			}
		case s[i] == '"' || s[i] == '\'':
			quote = s[i]
		case s[i] == '#':
			return s[:i]
		}
	}
	return s
}

// splitKeyword splits the first word from the rest of a line.
func splitKeyword(line string) (string, string) {
	line = strings.TrimSpace(line)
	if i := strings.IndexAny(line, " \t"); i >= 0 {
		return line[:i], strings.TrimSpace(line[i:])
	}
	return line, ""
}

// propagate computes each node's effective dependency and pushes it into the
// node's properties, the way kconfiglib does: a `depends on` bounds the prompt,
// every default, every select and every range of the node.
func (m *Model) propagate(node int, parent []int) {
	n := &m.nodes[node]
	deps := make([]int, 0, len(parent)+len(n.localDeps))
	deps = append(deps, parent...)
	deps = append(deps, n.localDeps...)
	dep := noExpr
	for _, d := range deps {
		dep = m.andWith(dep, d)
	}
	n.dep = dep
	// Copy the prompt and dependency onto the symbol/choice so resolution does
	// not have to walk back into the tree. A symbol may be defined more than
	// once; the first prompt is the one the editor shows, and its node’s
	// dependencies are the ones that bound that prompt.
	if n.sym >= 0 {
		s := &m.syms[n.sym]
		// directDep is what kconfiglib calls direct_dep: a weak reverse
		// dependency (imply) only takes effect when it holds. It is the OR of
		// every definition's dependencies, including the ones without a
		// prompt.
		s.directDep = m.orWith(s.directDep, dep)
		if n.prompt != "" {
			s.prompts = append(s.prompts, promptDef{prompt: n.prompt, cond: n.promptCond, dep: dep})
			if s.prompt == "" {
				s.prompt, s.promptCond, s.dep = n.prompt, n.promptCond, dep
			}
		}
	}
	if n.choice >= 0 {
		m.choices[n.choice].prompt = n.prompt
		m.choices[n.choice].promptCond = n.promptCond
		m.choices[n.choice].dep = dep
	}
	if dep != noExpr {
		// Only this definition’s own properties inherit this node’s
		// dependencies; a `depends on` under one definition must not bound the
		// defaults of another.
		if n.sym >= 0 {
			s := &m.syms[n.sym]
			for i := range s.defaults {
				if s.defaults[i].Owner == node {
					s.defaults[i].Cond = m.andWith(s.defaults[i].Cond, dep)
				}
			}
			for i := range s.selects {
				if s.selects[i].Owner == node {
					s.selects[i].Cond = m.andWith(s.selects[i].Cond, dep)
				}
			}
			for i := range s.ranges {
				if s.ranges[i].Owner == node {
					s.ranges[i].Cond = m.andWith(s.ranges[i].Cond, dep)
				}
			}
		}
		if n.choice >= 0 {
			for i := range m.choices[n.choice].defaults {
				if m.choices[n.choice].defaults[i].Owner == node {
					m.choices[n.choice].defaults[i].Cond = m.andWith(m.choices[n.choice].defaults[i].Cond, dep)
				}
			}
		}
	}
	for _, kid := range n.kids {
		m.propagate(kid, deps)
	}
}

// parseInt is strconv.ParseInt with a narrower signature for Set.
func parseInt(s string, base int) (int64, error) { return strconv.ParseInt(s, base, 64) }
