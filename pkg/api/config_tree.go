package api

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

type KConfigNode struct {
	kind       KConfigKind
	id         string
	prompt     string
	help       string
	typ        KConfigType
	defaultVal string
	children   []*KConfigNode
}

func (n *KConfigNode) clone() *KConfigNode {
	if n == nil {
		return nil
	}
	out := *n
	out.children = n.Children()
	for i, child := range out.children {
		out.children[i] = child.clone()
	}
	return &out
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

type Diagnostic struct {
	NodeID  string
	Message string
}

type NodeState struct {
	ID       string
	Hidden   bool
	Disabled bool
	Value    string
}

type EvalResult struct {
	States      []NodeState
	Diagnostics []Diagnostic
}

type RenderResult struct {
	Text        string
	Diagnostics []Diagnostic
}

type LoadResult struct {
	Values      map[string]string
	Diagnostics []Diagnostic
}
