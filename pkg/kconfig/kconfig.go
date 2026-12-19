package kconfig

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Type int

const (
	Unknown Type = iota
	Bool
	Tristate
	String
	Int
	Hex
)

func (t Type) String() string {
	switch t {
	case Bool:
		return "bool"
	case Tristate:
		return "tristate"
	case String:
		return "string"
	case Int:
		return "int"
	case Hex:
		return "hex"
	}
	return "unknown"
}

type tristate int

const (
	triN tristate = iota
	triM
	triY
)

func (v tristate) String() string {
	switch v {
	case triY:
		return "y"
	case triM:
		return "m"
	}
	return "n"
}

type sourcePos struct {
	file string
	line int
}

type nodeKind int

const (
	kindRoot nodeKind = iota
	kindMenu
	kindComment
	kindChoice
	kindConfig
	kindIf
)

type Inputs struct {
	Repo         string
	Env          map[string]string
	Seed         []byte
	Prefix       string
	AllowShell   bool
	ShellTimeout time.Duration
}

type defaultDef struct {
	value int
	cond  int
	owner int
}

type selectDep struct {
	target int
	cond   int
	owner  int
}

type rangeDef struct {
	low, high int
	cond      int
	owner     int
}

type promptDef struct {
	cond int
	dep  int
}

type symbol struct {
	name string
	typ  Type

	prompts   []promptDef
	directDep int

	choice int

	defaults []defaultDef
	selects  []selectDep
	implies  []selectDep
	ranges   []rangeDef

	userValue    string
	userSet      bool
	forced       bool
	forceValue   string
	defined      bool
	envVar       string
	allnoconfigY bool
	transitional bool

	tri         tristate
	str         string
	visible     bool
	writeToConf bool
}

type choice struct {
	prompt     string
	promptCond int
	dep        int
	members    []int
	help       string
	defaults   []defaultDef
	optional   bool

	userSelection int
	selection     int
	vis           tristate
}

type node struct {
	kind       nodeKind
	prompt     string
	promptCond int
	localDeps  []int
	help       string

	sym    int
	choice int

	kids []int

	dep       int
	visibleIf int
	visible   bool
}

type Model struct {
	in            Inputs
	nodes         []node
	syms          []symbol
	choices       []choice
	byName        map[string]int
	defs          []int
	modules       int
	defconfigList int
	exprs         []exprNode
	vars          map[string]variable
	shellCache    map[string]string
	modulesRef    int
	curPos        sourcePos
	prefix        string
	selectsTo     map[int][]reverseDep
	impliesTo     map[int][]reverseDep
	root          int
	warn          []string
}

func Load(in Inputs) (*Model, error) {
	if in.Repo == "" {
		return nil, fmt.Errorf("kconfig: no kernel checkout")
	}
	if abs, err := filepath.Abs(in.Repo); err == nil {
		in.Repo = abs
	}
	if real, err := filepath.EvalSymlinks(in.Repo); err == nil {
		in.Repo = real
	}
	if in.Prefix == "" {
		in.Prefix = configPrefix
	}
	m := &Model{
		in:            in,
		byName:        map[string]int{},
		vars:          map[string]variable{},
		shellCache:    map[string]string{},
		modulesRef:    -1,
		prefix:        in.Prefix,
		modules:       -1,
		defconfigList: -1,
	}
	m.root = m.addNode(node{kind: kindRoot, sym: -1, choice: -1, promptCond: noExpr, dep: noExpr, visibleIf: noExpr})
	p := &parser{m: m, stack: []int{m.root}, last: -1}
	if err := p.parseFile(filepath.Join(in.Repo, "Kconfig")); err != nil {
		return nil, err
	}
	for _, kid := range m.nodes[m.root].kids {
		m.propagate(kid, nil)
	}
	m.indexReverseDeps()
	m.loadSeed(in.Seed)
	m.resolve()
	return m, nil
}

func (m *Model) addNode(n node) int {
	m.nodes = append(m.nodes, n)
	return len(m.nodes) - 1
}

func (m *Model) Resolved() map[string]string {
	out := make(map[string]string, len(m.defs))
	for _, i := range m.defs {
		out[m.syms[i].name] = m.syms[i].str
	}
	return out
}

func (m *Model) Warnings() []string { return m.warn }

func (m *Model) warnf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if !slices.Contains(m.warn, msg) {
		m.warn = append(m.warn, msg)
	}
}

func (m *Model) get(name string) int {
	if i, ok := m.byName[name]; ok {
		return i
	}
	m.syms = append(m.syms, symbol{name: name, typ: Unknown, choice: -1, directDep: noExpr})
	m.byName[name] = len(m.syms) - 1
	return len(m.syms) - 1
}

func (m *Model) refTri(name string) tristate {
	if i, ok := m.byName[name]; ok {
		return m.syms[i].tri
	}
	return triN
}

func (m *Model) refStr(name string) string {
	if i, ok := m.byName[name]; ok {
		return m.syms[i].str
	}
	return name
}

func (m *Model) symIdx(name string) int {
	if i, ok := m.byName[name]; ok {
		return i
	}
	return -1
}

type ItemKind int

const (
	ItemMenu ItemKind = iota
	ItemComment
	ItemChoice
	ItemConfig
)

type Item struct {
	Kind    ItemKind
	ID      string
	Depth   int
	Name    string
	Prompt  string
	Help    string
	Type    Type
	Value   string
	Values  []string
	Visible bool
}

func (m *Model) Items() []Item {
	var out []Item
	seen := make(map[int]bool)
	var walk func(nodeIdx, depth int)
	walk = func(nodeIdx, depth int) {
		for _, kid := range m.nodes[nodeIdx].kids {
			n := &m.nodes[kid]
			switch n.kind {
			case kindIf:
				walk(kid, depth)
			case kindMenu:
				out = append(out, Item{Kind: ItemMenu, ID: "menu:" + strconv.Itoa(kid), Depth: depth, Prompt: n.prompt, Visible: n.visible})
				walk(kid, depth+1)
			case kindComment:
				out = append(out, Item{Kind: ItemComment, ID: "comment:" + strconv.Itoa(kid), Depth: depth, Prompt: n.prompt, Visible: n.visible})
			case kindChoice:
				if n.choice < 0 || m.choices[n.choice].prompt == "" {
					walk(kid, depth)
					break
				}
				c := m.choices[n.choice]
				item := Item{Kind: ItemChoice, ID: "choice:" + strconv.Itoa(kid), Depth: depth, Prompt: c.prompt, Help: c.help, Visible: c.vis > triN}
				for _, member := range c.members {
					item.Values = append(item.Values, m.syms[member].name)
				}
				if c.selection >= 0 {
					item.Value = m.syms[c.selection].name
				}
				out = append(out, item)
				walk(kid, depth+1)
			case kindConfig:
				s := m.syms[n.sym]
				if n.prompt == "" || seen[n.sym] {
					break
				}
				seen[n.sym] = true
				out = append(out, Item{
					Kind:    ItemConfig,
					ID:      s.name,
					Depth:   depth,
					Name:    s.name,
					Prompt:  n.prompt,
					Help:    n.help,
					Type:    m.effectiveType(n.sym),
					Value:   s.str,
					Visible: s.visible,
				})
			}
		}
	}
	walk(m.root, 0)
	return out
}

func Values(text string) map[string]string {
	return ValuesPrefix(text, configPrefix)
}

func ValuesPrefix(text, prefix string) map[string]string {
	values := make(map[string]string)
	parseConfigLines(text, func(name, value string) {
		values[strings.TrimPrefix(name, prefix)] = value
	}, nil)
	return values
}

func (m *Model) Force(values map[string]string) {
	for name, value := range values {
		name = strings.TrimPrefix(name, m.prefix)
		if i := m.symIdx(name); i >= 0 {
			m.syms[i].forced = true
			m.syms[i].forceValue = value
		}
	}
	m.resolve()
}

func (m *Model) Reset() {
	for i := range m.syms {
		m.syms[i].userValue = ""
		m.syms[i].userSet = false
	}
	for i := range m.choices {
		m.choices[i].userSelection = -1
	}
	m.resolve()
}

func (m *Model) Apply(values map[string]string) {
	for _, name := range slices.Sorted(maps.Keys(values)) {
		m.setUser(name, values[name])
	}
	m.resolve()
}

func displayPath(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}
