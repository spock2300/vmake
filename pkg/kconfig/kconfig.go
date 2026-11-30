// Package kconfig reads the LiteOS-M Kconfig tree, resolves it against a seed
// configuration, and writes the two files the kernel build consumes: the
// autoconf header and the resolved .config. Items turns the resolved tree into
// the flat menu a configuration editor draws, and Values/Apply convert between
// .config text and the values such an editor holds.
//
// It implements the Kconfig language the Linux kernel uses: bool, tristate,
// string, int and hex symbols; menus, comments, choices (including optional and
// tristate ones); if blocks; source/rsource/osource/orsource; line
// continuation; a make-like preprocessor (variables with `:=`/`=`, `+=`,
// $(shell,...), $(info,...), $(warning-if,...), $(error-if,...), $(filename),
// $(lineno), nested macros and $(1)..$(9)); depends on; default expressions
// with if; select; imply; range; visible if; help; the legacy `option` forms
// (env, defconfig_list, allnoconfig_y, modules); `modules`; `transitional`;
// def_bool/def_tristate/def_string/def_int/def_hex; and repeated definitions,
// where a symbol is visible when any of its prompts is (Items shows the first
// prompt's row). A `tristate` symbol behaves as a bool while MODULES is n, as
// the C implementation and kconfiglib do.
//
// The preprocessor runs $(shell,...) and the compiler probes in
// scripts/Kconfig.include against the host toolchain, exactly like the kernel
// build does; that is the one place where loading a tree is not hermetic.
//
// Not implemented: generating savedefconfig/allnoconfig presets (the options
// and symbols resolve, but no preset file is written), KCONFIG_FUNCTIONS
// plugins, and menuconfig's implicit submenu for a `menuconfig` symbol (values
// are identical; the editor lists its dependents as ordinary rows).
//
// `.config` names use Inputs.Prefix: CONFIG_ by default, or whatever prefix a
// project passes (the LiteOS-M kernel in this repository uses LOSCFG_).
//
// Numeric values accept the forms the .config rules allow (hex with or without
// 0x, negative ints) and are clamped to the active range with a warning, so an
// edited value cannot silently turn into a different default. kconfiglib falls
// back to the default for an out-of-range user value instead; the menu
// behaviour the reference documents is the clamp.
//
// The tree is stored as indices into slices rather than pointers between nodes,
// symbols and choices. That is not a style choice: vmake runs build.go through
// yaegi, and yaegi miscompiles functions over mutually recursive struct
// pointers, so an index-based model is what keeps this package usable from the
// build script.
//
// The package performs no I/O beyond reading the Kconfig files it is pointed
// at; it never imports vmake and never shells out, so a build needs neither
// python nor kconfiglib.
package kconfig

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Type is a symbol's declared type.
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

// nodeKind is the sort of tree node.
type nodeKind int

const (
	KindRoot nodeKind = iota
	KindMenu
	KindComment
	KindChoice
	KindConfig
	KindIf
)

// Inputs is everything Load needs. The caller applies build policy (the vmake
// mode overrides) to Seed before handing it over; this package only knows
// Kconfig.
type Inputs struct {
	// Repo is the kernel checkout: its Kconfig is the entry point and
	// `source "..."` paths are resolved against it.
	Repo string
	// Env holds the values of $(VAR) references. DEVICE_PATH and BOARD_COMPANY
	// are the only ones the tree uses.
	Env map[string]string
	// Seed is the .config text to resolve. Missing symbols fall back to their
	// Kconfig defaults, exactly as kconfiglib's load_config does.
	Seed []byte
	// Prefix is the .config symbol prefix. CONFIG_ is the default; a project
	// can pass its own (the LiteOS-M kernel in this repository uses LOSCFG_).
	Prefix string
}

// Default is `default <value> [if <cond>]`.
//
// Owner is the tree node that declared it. A symbol can be defined more than
// once, and each definition contributes its own dependencies to its own
// properties; the owner is what keeps `depends on` from one definition away
// from another definition’s defaults.
type Default struct {
	Value int // expression index
	Cond  int // expression index, or noExpr
	Owner int // node index
}

// Select is `select <target> [if <cond>]` or `imply <target> [if <cond>]`.
type Select struct {
	Target int // symbol index
	Cond   int // expression index, or noExpr
	Owner  int // node index
}

// Range is `range <low> <high> [if <cond>]`.
type Range struct {
	Low, High int // expression indices
	Cond      int // expression index, or noExpr
	Owner     int // node index
}

// promptDef is one `prompt` (or type line with a prompt) of a symbol.
type promptDef struct {
	prompt string
	cond   int
	dep    int
}

// Symbol is one config entry.
type Symbol struct {
	Name  string
	Type  Type
	order int

	// Prompt information is copied from the defining nodes: the symbol does
	// not point back into the tree. A symbol may be defined several times with
	// a prompt each time; visibility is the maximum over the prompts, and the
	// first prompt is the row the editor shows.
	prompts    []promptDef
	prompt     string
	promptCond int
	dep        int // the first prompt node's dependency
	directDep  int // OR over every definition's dependency; gates imply

	choice int // choice index, or -1

	defaults []Default
	selects  []Select
	implies  []Select
	ranges   []Range

	userValue    string
	userSet      bool
	forced       bool // build policy pinned by Force, bypasses visibility
	forceValue   string
	defined      bool
	envVar       string // option env="VAR": the value comes from the environment
	allnoconfigY bool   // option allnoconfig_y
	transitional bool   // `transitional`: resolved but not written

	// resolved
	tri         int
	str         string
	visible     bool
	writeToConf bool
}

// Choice is a choice block. Choices nest in arch/arm/Kconfig; an outer choice
// with no direct symbol members has no selection of its own and only gates the
// choices inside it, which is what kconfiglib does with that file.
type Choice struct {
	prompt     string
	promptCond int
	dep        int   // the prompt node's dependency; bounds visibility
	directDep  int   // OR over every definition's dependency; gates imply
	members    []int // symbol indices
	help       string
	defaults   []Default
	optional   bool

	userSelection int
	selection     int
	vis           int
}

// Node is one entry in the menu tree. Emission and the menu both walk it.
type Node struct {
	kind       nodeKind
	prompt     string
	promptCond int
	localDeps  []int
	help       string

	sym    int // symbol index, or -1
	choice int // choice index, or -1

	parent int   // node index, or -1
	kids   []int // node indices

	// dep is the effective dependency: local depends-on ANDed with every
	// enclosing menu, choice and if block.
	dep int

	// visibleIf is the `visible if` condition of a menu, or noExpr. It only
	// affects display: children inherit dep, not visibleIf.
	visibleIf int

	// visible is the resolve-time answer to "would this row be shown".
	visible bool

	// indent is the column the node's keyword started at, used to find where a
	// help block ends.
	indent int
}

// Model is a parsed and resolved Kconfig tree.
type Model struct {
	in            Inputs
	nodes         []Node
	syms          []Symbol
	choices       []Choice
	byName        map[string]int
	defs          []int // symbol indices in definition order
	modules       int   // index of the MODULES symbol, or -1
	defconfigList int   // index of the option defconfig_list symbol, or -1
	exprs         []exprNode
	vars          map[string]variable
	shellCache    map[string]string
	modulesRef    int // expression index of the MODULES reference
	curFile       string
	curLine       int
	prefix        string
	selectsTo     map[int][]reverseDep
	impliesTo     map[int][]reverseDep
	mainmenu      string
	root          int
	warn          []string
}

// Load parses in.Repo's Kconfig tree, applies the seed and resolves every
// symbol.
func Load(in Inputs) (*Model, error) {
	if in.Repo == "" {
		return nil, fmt.Errorf("kconfig: no kernel checkout")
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
	m.root = m.addNode(Node{kind: KindRoot, sym: -1, choice: -1, parent: -1, indent: 0, promptCond: noExpr, dep: noExpr, visibleIf: noExpr})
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

func (m *Model) addNode(n Node) int {
	m.nodes = append(m.nodes, n)
	return len(m.nodes) - 1
}

// Resolved returns the value of every defined symbol, keyed by symbol name.
// Bool and tristate values are y/m/n; an unset string is "", and numbers are
// the canonical text the writer emits.
func (m *Model) Resolved() map[string]string {
	out := make(map[string]string, len(m.defs))
	for _, i := range m.defs {
		out[m.syms[i].Name] = m.syms[i].str
	}
	return out
}

// Warnings is the list of things that were tolerated while parsing or
// resolving. They never fail a build, matching kconfiglib's behaviour.
func (m *Model) Warnings() []string { return m.warn }

func (m *Model) warnf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	for _, w := range m.warn {
		if w == msg {
			// Resolution runs the same calculation on every iteration; report
			// a condition once instead of once per pass.
			return
		}
	}
	m.warn = append(m.warn, msg)
}

// get returns the symbol index, creating an undefined placeholder on first
// reference. Placeholders keep kconfiglib's behaviour for `select LOSCFG_SHELL`
// and friends.
func (m *Model) get(name string) int {
	if i, ok := m.byName[name]; ok {
		return i
	}
	m.syms = append(m.syms, Symbol{Name: name, Type: Unknown, order: -1, choice: -1, promptCond: noExpr, dep: noExpr, directDep: noExpr})
	m.byName[name] = len(m.syms) - 1
	return len(m.syms) - 1
}

// refTri is the tristate value of a name in an expression. Undefined names are
// n, and the lookup never mutates the model (expressions are evaluated while
// slices are being walked).
func (m *Model) refTri(name string) int {
	if i, ok := m.byName[name]; ok {
		return m.syms[i].tri
	}
	return 0
}

func (m *Model) refStr(name string) string {
	if i, ok := m.byName[name]; ok {
		return m.syms[i].str
	}
	return name
}

// symIdx returns the index of a defined symbol, or -1.
func (m *Model) symIdx(name string) int {
	if i, ok := m.byName[name]; ok {
		return i
	}
	return -1
}

// ItemKind is the kind of a resolved menu entry.
type ItemKind int

const (
	ItemMenu ItemKind = iota
	ItemComment
	ItemChoice
	ItemConfig
)

// Item is one entry of the resolved menu, in display order. Depth is the
// nesting level: the children of a menu or a choice are one deeper.
//
// The flat form is deliberate. The model itself refers to nodes, symbols and
// choices by index, which a caller outside this package cannot walk, and a
// pointer tree is the shape yaegi miscompiles. A UI gets everything it needs
// from the slice: what to show, how deep, and which value each row holds.
type Item struct {
	Kind    ItemKind
	ID      string // unique and stable: the symbol name, or menu:/comment:/choice:<n>
	Depth   int
	Name    string // symbol name; empty for menus, comments and choices
	Prompt  string
	Help    string
	Type    Type
	Value   string   // resolved value: y/n, text, a number, or the selected member
	Values  []string // choice members, in declaration order
	Visible bool     // whether the entry would be shown
}

// Items returns the menu the way a configuration editor shows it. Symbols
// without a prompt are derived values and do not appear; a choice appears as a
// choice item followed by one config item per member.
func (m *Model) Items() []Item {
	var out []Item
	seen := make(map[int]bool)
	var walk func(node, depth int)
	walk = func(node, depth int) {
		for _, kid := range m.nodes[node].kids {
			n := &m.nodes[kid]
			switch n.kind {
			case KindIf:
				walk(kid, depth)
			case KindMenu:
				out = append(out, Item{Kind: ItemMenu, ID: "menu:" + strconv.Itoa(kid), Depth: depth, Prompt: n.prompt, Visible: n.visible})
				walk(kid, depth+1)
			case KindComment:
				out = append(out, Item{Kind: ItemComment, ID: "comment:" + strconv.Itoa(kid), Depth: depth, Prompt: n.prompt, Visible: n.visible})
			case KindChoice:
				if n.choice < 0 || m.choices[n.choice].prompt == "" {
					// An invisible grouping choice only gates the choices
					// inside it; its members keep their own rows.
					walk(kid, depth)
					break
				}
				c := m.choices[n.choice]
				item := Item{Kind: ItemChoice, ID: "choice:" + strconv.Itoa(kid), Depth: depth, Prompt: c.prompt, Help: c.help, Visible: c.vis > 0}
				for _, member := range c.members {
					item.Values = append(item.Values, m.syms[member].Name)
				}
				if c.selection >= 0 {
					item.Value = m.syms[c.selection].Name
				}
				out = append(out, item)
				walk(kid, depth+1)
			case KindConfig:
				s := m.syms[n.sym]
				if n.prompt == "" || seen[n.sym] {
					break
				}
				// A repeated definition must not produce a second row with
				// the same ID; the first prompt is the one that is shown.
				seen[n.sym] = true
				out = append(out, Item{
					Kind:    ItemConfig,
					ID:      s.Name,
					Depth:   depth,
					Name:    s.Name,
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

// Values parses .config text into symbol values, the form Apply and Items use.
// Names carry no LOSCFG_ prefix and strings lose their quotes.
func Values(text string) map[string]string {
	return ValuesPrefix(text, configPrefix)
}

// ValuesPrefix is Values with an explicit .config symbol prefix.
func ValuesPrefix(text, prefix string) map[string]string {
	values := make(map[string]string)
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#") {
			if name, ok := notSetName(t); ok {
				values[strings.TrimPrefix(name, prefix)] = "n"
			}
			continue
		}
		eq := strings.Index(t, "=")
		if eq < 0 {
			continue
		}
		name := strings.TrimSpace(t[:eq])
		value := strings.TrimSpace(t[eq+1:])
		if strings.HasPrefix(value, `"`) {
			value = unquote(value)
		}
		values[strings.TrimPrefix(name, prefix)] = value
	}
	return values
}

// Reset drops every user value and choice selection, returning the model to
// the state a fresh Load of the same tree with no seed produces. The parsed
// tree, variables and cached command results stay, so a UI can load another
// profile without paying for the parse again.
// Force pins symbols to values regardless of their visibility. It is build
// policy (vmake's mode), not user input: the symbols stay out of the menu, but
// the value is written and every dependent resolves from it.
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

// Apply assigns user values and re-resolves. Only the symbols named in values
// change; everything else keeps following the tree, which is what a UI needs
// when it sends back the rows it shows.
func (m *Model) Apply(values map[string]string) {
	// Apply receives a map: walk it in a fixed order so warnings and the
	// "last member wins" rule cannot depend on Go's map iteration order.
	names := make([]string, 0, len(values))
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		m.setUser(name, values[name])
	}
	m.resolve()
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// displayPath shortens a path for error messages.
func displayPath(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return path
}
