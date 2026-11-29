package api

// KConfigType is the declared type of a Kconfig symbol.
type KConfigType int

const (
	KConfigBool KConfigType = iota
	KConfigTristate
	KConfigString
	KConfigInt
	KConfigHex
)

func (t KConfigType) String() string {
	switch t {
	case KConfigBool:
		return "bool"
	case KConfigTristate:
		return "tristate"
	case KConfigString:
		return "string"
	case KConfigInt:
		return "int"
	case KConfigHex:
		return "hex"
	default:
		return "unknown"
	}
}

// KConfigKind is the shape of a node in a Kconfig tree.
type KConfigKind int

const (
	KConfigKindMenu KConfigKind = iota
	KConfigKindSymbol
	KConfigKindChoice
	KConfigKindComment
)

func (k KConfigKind) String() string {
	switch k {
	case KConfigKindMenu:
		return "menu"
	case KConfigKindSymbol:
		return "config"
	case KConfigKindChoice:
		return "choice"
	case KConfigKindComment:
		return "comment"
	default:
		return "unknown"
	}
}

// KConfigTree is the render model a build script hands to vmake. The host
// renders it but does not interpret Kconfig semantics.
type KConfigTree struct {
	root *KConfigNode
}

func NewKConfigTree() *KConfigTree {
	return &KConfigTree{root: &KConfigNode{kind: KConfigKindMenu, id: "root"}}
}

func (t *KConfigTree) Root() *KConfigNode {
	if t == nil {
		return nil
	}
	return t.root
}

func (t *KConfigTree) AddMenu(prompt string) *KConfigNode {
	return t.Root().AddMenu(prompt)
}

func (t *KConfigTree) AddConfig(name string) *KConfigNode {
	return t.Root().AddConfig(name)
}

func (t *KConfigTree) AddChoice(prompt string) *KConfigNode {
	return t.Root().AddChoice(prompt)
}

func (t *KConfigTree) AddComment(text string) *KConfigNode {
	return t.Root().AddComment(text)
}

// KConfigNode is one menu, symbol, choice or comment in a KConfigTree.
type KConfigNode struct {
	kind       KConfigKind
	id         string
	prompt     string
	help       string
	typ        KConfigType
	defaultVal string
	children   []*KConfigNode
}

func (n *KConfigNode) add(child *KConfigNode) *KConfigNode {
	n.children = append(n.children, child)
	return child
}

func (n *KConfigNode) AddMenu(prompt string) *KConfigNode {
	return n.add(&KConfigNode{kind: KConfigKindMenu, id: "menu:" + prompt, prompt: prompt})
}

func (n *KConfigNode) AddConfig(name string) *KConfigNode {
	return n.add(&KConfigNode{kind: KConfigKindSymbol, id: name})
}

func (n *KConfigNode) AddChoice(prompt string) *KConfigNode {
	return n.add(&KConfigNode{kind: KConfigKindChoice, id: "choice:" + prompt, prompt: prompt})
}

func (n *KConfigNode) AddComment(text string) *KConfigNode {
	return n.add(&KConfigNode{kind: KConfigKindComment, id: "comment:" + text, prompt: text})
}

func (n *KConfigNode) SetID(id string) *KConfigNode {
	n.id = id
	return n
}

func (n *KConfigNode) SetPrompt(prompt string) *KConfigNode {
	n.prompt = prompt
	return n
}

func (n *KConfigNode) SetHelp(help string) *KConfigNode {
	n.help = help
	return n
}

func (n *KConfigNode) SetType(typ KConfigType) *KConfigNode {
	n.typ = typ
	return n
}

func (n *KConfigNode) SetDefault(value string) *KConfigNode {
	n.defaultVal = value
	return n
}

func (n *KConfigNode) Kind() KConfigKind        { return n.kind }
func (n *KConfigNode) ID() string               { return n.id }
func (n *KConfigNode) Prompt() string           { return n.prompt }
func (n *KConfigNode) Help() string             { return n.help }
func (n *KConfigNode) Type() KConfigType        { return n.typ }
func (n *KConfigNode) Default() string          { return n.defaultVal }
func (n *KConfigNode) Children() []*KConfigNode { return append([]*KConfigNode(nil), n.children...) }

// Diagnostic is a non-fatal problem reported by a Kconfig callback.
type Diagnostic struct {
	NodeID  string
	Message string
}

// NodeState is the host-visible state of one node. Zero values mean visible
// and enabled; callbacks only report the exceptions.
type NodeState struct {
	ID       string
	Hidden   bool
	Disabled bool
	Value    string
}

// EvalResult is returned by the eval callback after a value change.
type EvalResult struct {
	States      []NodeState
	Diagnostics []Diagnostic
}

// RenderResult is returned by the render callback before saving.
type RenderResult struct {
	Text        string
	Diagnostics []Diagnostic
}

// LoadResult is returned by the load callback when a page opens.
type LoadResult struct {
	Values      map[string]string
	Diagnostics []Diagnostic
}
