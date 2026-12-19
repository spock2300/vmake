package kconfig

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

const (
	maxSourceDepth = 64
	maxSourceFiles = 10000
)

type parser struct {
	m           *Model
	stack       []int
	last        int
	active      []string
	parsedFiles int
}

func (p *parser) cur() int { return p.stack[len(p.stack)-1] }

func (p *parser) parseFile(path string) error {
	return p.parseFileFrom(path, nil)
}

func (p *parser) parseFileFrom(path string, origin *sourcePos) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return p.readError(path, origin, err)
	}
	canonical, err := resolvePathAllowMissing(abs, 0)
	if err != nil {
		return p.readError(path, origin, err)
	}
	if !withinDir(p.m.in.Repo, canonical) {
		err := fmt.Errorf("Kconfig path %q escapes the Kconfig repository root via a symbolic link (%s)", displayPath(p.m.in.Repo, path), canonical)
		if origin != nil {
			return p.errAt(*origin, err)
		}
		return fmt.Errorf("kconfig: %w", err)
	}
	for i, active := range p.active {
		if active == canonical {
			chain := append(append([]string(nil), p.active[i:]...), canonical)
			names := make([]string, len(chain))
			for j, file := range chain {
				names[j] = displayPath(p.m.in.Repo, file)
			}
			err := fmt.Errorf("Kconfig source cycle: %s", strings.Join(names, " -> "))
			if origin != nil {
				return p.errAt(*origin, err)
			}
			return fmt.Errorf("kconfig: %w", err)
		}
	}
	if len(p.active) > maxSourceDepth {
		err := fmt.Errorf("Kconfig source nesting depth exceeds %d", maxSourceDepth)
		if origin != nil {
			return p.errAt(*origin, err)
		}
		return fmt.Errorf("kconfig: %w", err)
	}
	p.parsedFiles++
	if p.parsedFiles > maxSourceFiles {
		err := fmt.Errorf("Kconfig source file limit exceeded (%d files)", maxSourceFiles)
		if origin != nil {
			return p.errAt(*origin, err)
		}
		return fmt.Errorf("kconfig: %w", err)
	}
	p.active = append(p.active, canonical)
	defer func() { p.active = p.active[:len(p.active)-1] }()
	data, err := os.ReadFile(canonical)
	if err != nil {
		return p.readError(canonical, origin, err)
	}
	path = canonical
	depth := len(p.stack)
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		for strings.HasSuffix(raw, "\\") && i+1 < len(lines) {
			i++
			raw = raw[:len(raw)-1] + lines[i]
		}
		line := stripComment(raw)
		if strings.TrimSpace(line) == "" {
			continue
		}
		pos := sourcePos{file: path, line: i + 1}
		if strings.HasPrefix(strings.TrimSpace(line), "$(") {
			if _, err := p.m.expandText(strings.TrimSpace(line), pos); err != nil {
				return p.errAt(pos, err)
			}
			continue
		}
		if name, op, value, ok := splitAssignment(line); ok {
			if err := p.assign(name, op, value, pos); err != nil {
				return p.errAt(pos, err)
			}
			continue
		}
		p.m.curPos = pos
		word, rest := splitKeyword(line)
		if word != "help" && word != "---help---" && word != "default" {
			expanded, err := p.m.expandText(rest, pos)
			if err != nil {
				return p.errAt(pos, err)
			}
			rest = expanded
		}
		switch word {
		case "mainmenu":
			if _, _, err := p.m.parsePrompt(rest); err != nil {
				return p.errAt(pos, err)
			}
		case "menu":
			prompt, cond, err := p.m.parsePrompt(rest)
			if err != nil {
				return p.errAt(pos, err)
			}
			p.push(node{kind: kindMenu, prompt: prompt, promptCond: cond, sym: -1, choice: -1, visibleIf: noExpr})
		case "endmenu":
			if err := p.pop(kindMenu, pos); err != nil {
				return err
			}
		case "comment":
			prompt, cond, err := p.m.parsePrompt(rest)
			if err != nil {
				return p.errAt(pos, err)
			}
			p.last = p.attach(node{kind: kindComment, prompt: prompt, promptCond: cond, sym: -1, choice: -1, visibleIf: noExpr})
		case "choice":
			c := len(p.m.choices)
			p.m.choices = append(p.m.choices, choice{userSelection: -1, selection: -1, dep: noExpr, promptCond: noExpr})
			p.push(node{kind: kindChoice, choice: c, sym: -1, visibleIf: noExpr})
		case "endchoice":
			if err := p.pop(kindChoice, pos); err != nil {
				return err
			}
		case "if":
			cond, err := p.m.parseExpr(rest)
			if err != nil {
				return p.errAt(pos, err)
			}
			p.push(node{kind: kindIf, localDeps: []int{cond}, sym: -1, choice: -1, visibleIf: noExpr})
		case "endif":
			if err := p.pop(kindIf, pos); err != nil {
				return err
			}
		case "source", "rsource", "osource", "orsource":
			if err := p.source(word, rest, pos); err != nil {
				return err
			}
		case "config", "menuconfig":
			name := strings.TrimSpace(rest)
			if name == "" {
				return p.errAt(pos, fmt.Errorf("config without a name"))
			}
			idx := p.m.get(name)
			s := &p.m.syms[idx]
			if !s.defined {
				s.defined = true
				p.m.defs = append(p.m.defs, idx)
			}
			nodeIdx := p.attach(node{kind: kindConfig, sym: idx, choice: -1, promptCond: noExpr, dep: noExpr, visibleIf: noExpr})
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
				return p.errAt(pos, fmt.Errorf("unexpected %q", word))
			}
			if err := p.property(p.last, word, rest); err != nil {
				return p.errAt(pos, err)
			}
		}
	}
	if len(p.stack) != depth {
		return fmt.Errorf("kconfig: %s: unclosed %v block", displayPath(p.m.in.Repo, path), p.m.nodes[p.cur()].kind)
	}
	return nil
}

func (p *parser) errAt(pos sourcePos, err error) error {
	return fmt.Errorf("kconfig: %s:%d: %w", displayPath(p.m.in.Repo, pos.file), pos.line, err)
}

func (p *parser) readError(path string, origin *sourcePos, err error) error {
	msg := fmt.Errorf("read %s: %w", displayPath(p.m.in.Repo, path), err)
	if origin != nil {
		return p.errAt(*origin, msg)
	}
	return fmt.Errorf("kconfig: %w", msg)
}

func (p *parser) attach(n node) int {
	parent := p.cur()
	idx := p.m.addNode(n)
	p.m.nodes[parent].kids = append(p.m.nodes[parent].kids, idx)
	return idx
}

func (p *parser) push(n node) {
	idx := p.attach(n)
	p.stack = append(p.stack, idx)
	p.last = idx
}

func (p *parser) pop(kind nodeKind, pos sourcePos) error {
	cur := p.cur()
	if p.m.nodes[cur].kind != kind {
		return p.errAt(pos, fmt.Errorf("unexpected block end, open block is %v", p.m.nodes[cur].kind))
	}
	p.stack = p.stack[:len(p.stack)-1]
	p.last = -1
	for i := len(p.stack) - 1; i >= 0; i-- {
		k := p.m.nodes[p.stack[i]].kind
		if k == kindChoice || k == kindMenu {
			p.last = p.stack[i]
			break
		}
	}
	return nil
}

func (p *parser) enclosingChoice() int {
	for i := len(p.stack) - 1; i >= 0; i-- {
		idx := p.stack[i]
		if p.m.nodes[idx].kind == kindChoice {
			return p.m.nodes[idx].choice
		}
	}
	return -1
}

func (p *parser) property(nodeIdx int, key, rest string) error {
	n := &p.m.nodes[nodeIdx]
	isChoice := n.kind == kindChoice
	switch key {
	case "bool", "boolean":
		return p.setType(nodeIdx, Bool, rest)
	case "tristate":
		return p.setType(nodeIdx, Tristate, rest)
	case "def_bool":
		return p.setTypeAndDefault(nodeIdx, Bool, rest)
	case "def_tristate":
		return p.setTypeAndDefault(nodeIdx, Tristate, rest)
	case "def_string":
		return p.setTypeAndDefault(nodeIdx, String, rest)
	case "def_int":
		return p.setTypeAndDefault(nodeIdx, Int, rest)
	case "def_hex":
		return p.setTypeAndDefault(nodeIdx, Hex, rest)
	case "modules":
		return p.setModules(nodeIdx)
	case "transitional":
		if n.sym < 0 {
			return fmt.Errorf("transitional outside a config block")
		}
		p.m.syms[n.sym].transitional = true
		return nil
	case "string":
		return p.setType(nodeIdx, String, rest)
	case "int":
		return p.setType(nodeIdx, Int, rest)
	case "hex":
		return p.setType(nodeIdx, Hex, rest)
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
			p.m.choices[ci].defaults = append(p.m.choices[ci].defaults, defaultDef{value: value, cond: cond, owner: nodeIdx})
			return nil
		}
		if n.sym < 0 {
			return fmt.Errorf("default outside a config block")
		}
		si := n.sym
		p.m.syms[si].defaults = append(p.m.syms[si].defaults, defaultDef{value: value, cond: cond, owner: nodeIdx})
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
	case "select", "imply":
		return p.addReverseDep(nodeIdx, key, rest)
	case "range":
		low, high, cond, err := p.m.parseRange(rest)
		if err != nil {
			return err
		}
		if n.sym < 0 {
			return fmt.Errorf("range outside a config block")
		}
		si := n.sym
		p.m.syms[si].ranges = append(p.m.syms[si].ranges, rangeDef{low: low, high: high, cond: cond, owner: nodeIdx})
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
		if n.kind != kindMenu {
			return fmt.Errorf("visible if is only valid for menus")
		}
		cond, err := p.m.parseExpr(strings.TrimSpace(rest[2:]))
		if err != nil {
			return err
		}
		n.visibleIf = cond
		return nil
	case "option":
		return p.option(nodeIdx, strings.TrimSpace(rest))
	}
	return fmt.Errorf("unknown property %q", key)
}

func (p *parser) addReverseDep(nodeIdx int, key, rest string) error {
	si := p.m.nodes[nodeIdx].sym
	if si < 0 {
		return fmt.Errorf("%s outside a config block", key)
	}
	target, cond, err := p.m.parseValue(rest)
	if err != nil {
		return err
	}
	name, ok := p.m.nameOfExpr(target)
	if !ok {
		return fmt.Errorf("%s expects a symbol name", key)
	}
	rel := selectDep{target: p.m.get(name), cond: cond, owner: nodeIdx}
	if key == "select" {
		p.m.syms[si].selects = append(p.m.syms[si].selects, rel)
	} else {
		p.m.syms[si].implies = append(p.m.syms[si].implies, rel)
	}
	return nil
}

func (p *parser) setTypeAndDefault(nodeIdx int, t Type, rest string) error {
	if p.m.nodes[nodeIdx].sym < 0 {
		return fmt.Errorf("%s outside a config block", t)
	}
	value, cond, err := p.m.parseValue(rest)
	if err != nil {
		return err
	}
	if err := p.setType(nodeIdx, t, ""); err != nil {
		return err
	}
	si := p.m.nodes[nodeIdx].sym
	p.m.syms[si].defaults = append(p.m.syms[si].defaults, defaultDef{value: value, cond: cond, owner: nodeIdx})
	return nil
}

func (p *parser) setModules(nodeIdx int) error {
	n := &p.m.nodes[nodeIdx]
	if n.sym < 0 {
		return fmt.Errorf("modules outside a config block")
	}
	p.m.modules = n.sym
	if name := p.m.syms[n.sym].name; name != "MODULES" {
		p.m.warnf("%s carries `modules`; the symbol should be named MODULES", name)
	}
	return nil
}

func (p *parser) option(nodeIdx int, rest string) error {
	n := &p.m.nodes[nodeIdx]
	switch {
	case rest == "modules":
		return p.setModules(nodeIdx)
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
			p.m.syms[si].defaults = append(p.m.syms[si].defaults, defaultDef{
				value: p.m.addExpr(exprNode{op: opLit, text: value}),
				cond:  noExpr,
				owner: nodeIdx,
			})
		} else {
			p.m.warnf("%s has option env=%q but the variable is not set", p.m.syms[si].name, name)
		}
		return nil
	}
	p.m.warnf("option %s is not modelled; ignoring it", rest)
	return nil
}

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

func (p *parser) setType(nodeIdx int, t Type, rest string) error {
	n := &p.m.nodes[nodeIdx]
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
		if s.typ != Unknown && s.typ != t {
			p.m.warnf("%s: defined with multiple types (%s and %s); using %s", s.name, s.typ, t, t)
		}
		s.typ = t
	}
	if prompt != "" {
		n.prompt, n.promptCond = prompt, cond
	}
	return nil
}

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

func isMacroOnly(text string) bool {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "$(") {
		return false
	}
	end, err := macroEnd(text, 2)
	return err == nil && end == len(text)-1
}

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

func (p *parser) source(kind, rest string, pos sourcePos) error {
	path, err := sourcePath(kind, rest)
	if err != nil {
		return p.errAt(pos, err)
	}
	if err := validateSourcePath(path); err != nil {
		return p.errAt(pos, fmt.Errorf("%s %q: %w", kind, path, err))
	}
	base := p.m.in.Repo
	if kind == "rsource" || kind == "orsource" {
		base = filepath.Dir(pos.file)
	}
	full := filepath.Clean(filepath.Join(base, filepath.FromSlash(path)))
	if !withinDir(p.m.in.Repo, full) {
		return p.errAt(pos, fmt.Errorf("%s %q escapes the Kconfig repository root", kind, path))
	}
	optional := kind == "osource" || kind == "orsource"
	matches, err := filepath.Glob(full)
	if err != nil {
		return p.errAt(pos, fmt.Errorf("%s %q: invalid pattern: %w", kind, path, err))
	}
	if len(matches) == 0 {
		if optional {
			return nil
		}
		return p.errAt(pos, fmt.Errorf("source %q not found", displayPath(p.m.in.Repo, full)))
	}
	for _, match := range matches {
		real, err := resolvePathAllowMissing(match, 0)
		if err != nil {
			return p.errAt(pos, fmt.Errorf("%s %q: %w", kind, path, err))
		}
		if !withinDir(p.m.in.Repo, real) {
			return p.errAt(pos, fmt.Errorf("%s %q escapes the Kconfig repository root via a symbolic link (%s)", kind, path, displayPath(p.m.in.Repo, real)))
		}
		if _, err := os.Stat(real); err != nil {
			if isMissingPathError(err) {
				if optional {
					continue
				}
				return p.errAt(pos, fmt.Errorf("source %q not found", displayPath(p.m.in.Repo, full)))
			}
			return p.errAt(pos, fmt.Errorf("%s %q: %w", kind, path, err))
		}
		if err := p.parseFileFrom(real, &pos); err != nil {
			return err
		}
	}
	return nil
}

func validateSourcePath(path string) error {
	if path == "" {
		return fmt.Errorf("empty source path")
	}
	if strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return fmt.Errorf("source path contains control characters")
	}
	if strings.Contains(path, `\`) {
		return fmt.Errorf("source path must use / separators inside the Kconfig repository")
	}
	if filepath.IsAbs(path) || filepath.VolumeName(path) != "" || strings.HasPrefix(path, "/") || (len(path) >= 2 && isASCIIAlpha(path[0]) && path[1] == ':') {
		return fmt.Errorf("source path must be relative inside the Kconfig repository root")
	}
	return nil
}

func isASCIIAlpha(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func withinDir(root, path string) bool {
	root = filepath.Clean(root)
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
		path = strings.ToLower(path)
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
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

func splitKeyword(line string) (string, string) {
	line = strings.TrimSpace(line)
	if i := strings.IndexAny(line, " \t"); i >= 0 {
		return line[:i], strings.TrimSpace(line[i:])
	}
	return line, ""
}

func (m *Model) propagate(nodeIdx int, parent []int) {
	n := &m.nodes[nodeIdx]
	deps := make([]int, 0, len(parent)+len(n.localDeps))
	deps = append(deps, parent...)
	deps = append(deps, n.localDeps...)
	dep := noExpr
	for _, d := range deps {
		dep = m.andWith(dep, d)
	}
	n.dep = dep
	if n.sym >= 0 {
		s := &m.syms[n.sym]
		s.directDep = m.orWith(s.directDep, dep)
		if n.prompt != "" {
			s.prompts = append(s.prompts, promptDef{cond: n.promptCond, dep: dep})
		}
	}
	if n.choice >= 0 {
		m.choices[n.choice].prompt = n.prompt
		m.choices[n.choice].promptCond = n.promptCond
		m.choices[n.choice].dep = dep
	}
	if dep != noExpr {
		if n.sym >= 0 {
			s := &m.syms[n.sym]
			for i := range s.defaults {
				if s.defaults[i].owner == nodeIdx {
					s.defaults[i].cond = m.andWith(s.defaults[i].cond, dep)
				}
			}
			for i := range s.selects {
				if s.selects[i].owner == nodeIdx {
					s.selects[i].cond = m.andWith(s.selects[i].cond, dep)
				}
			}
			for i := range s.ranges {
				if s.ranges[i].owner == nodeIdx {
					s.ranges[i].cond = m.andWith(s.ranges[i].cond, dep)
				}
			}
		}
		if n.choice >= 0 {
			for i := range m.choices[n.choice].defaults {
				if m.choices[n.choice].defaults[i].owner == nodeIdx {
					m.choices[n.choice].defaults[i].cond = m.andWith(m.choices[n.choice].defaults[i].cond, dep)
				}
			}
		}
	}
	for _, kid := range n.kids {
		m.propagate(kid, deps)
	}
}
