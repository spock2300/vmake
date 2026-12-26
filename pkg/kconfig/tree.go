package kconfig

import "github.com/spock2300/vmake/pkg/api"

type ValueType int

const (
	ValueBool ValueType = iota
	ValueTristate
	ValueString
	ValueInt
	ValueHex
)

func (t ValueType) String() string {
	switch t {
	case ValueBool:
		return "bool"
	case ValueTristate:
		return "tristate"
	case ValueString:
		return "string"
	case ValueInt:
		return "int"
	case ValueHex:
		return "hex"
	default:
		return "unknown"
	}
}

type NodeKind int

const (
	KindMenu NodeKind = iota
	KindSymbol
	KindChoice
	KindComment
)

func (k NodeKind) String() string {
	switch k {
	case KindMenu:
		return "menu"
	case KindSymbol:
		return "config"
	case KindChoice:
		return "choice"
	case KindComment:
		return "comment"
	default:
		return "unknown"
	}
}

type Tree struct {
	root *Node
}

func NewTree() *Tree {
	return &Tree{root: &Node{kind: KindMenu, id: "root"}}
}

func (t *Tree) Root() *Node {
	if t == nil {
		return nil
	}
	return t.root
}

func (t *Tree) AddMenu(prompt string) *Node {
	return t.Root().AddMenu(prompt)
}

func (t *Tree) AddConfig(name string) *Node {
	return t.Root().AddConfig(name)
}

func (t *Tree) AddChoice(prompt string) *Node {
	return t.Root().AddChoice(prompt)
}

func (t *Tree) AddComment(text string) *Node {
	return t.Root().AddComment(text)
}

type Node struct {
	kind       NodeKind
	id         string
	prompt     string
	help       string
	typ        ValueType
	defaultVal string
	children   []*Node
}

func (n *Node) add(child *Node) *Node {
	n.children = append(n.children, child)
	return child
}

func (n *Node) AddMenu(prompt string) *Node {
	return n.add(&Node{kind: KindMenu, id: "menu:" + prompt, prompt: prompt})
}

func (n *Node) AddConfig(name string) *Node {
	return n.add(&Node{kind: KindSymbol, id: name})
}

func (n *Node) AddChoice(prompt string) *Node {
	return n.add(&Node{kind: KindChoice, id: "choice:" + prompt, prompt: prompt})
}

func (n *Node) AddComment(text string) *Node {
	return n.add(&Node{kind: KindComment, id: "comment:" + text, prompt: text})
}

func (n *Node) SetID(id string) *Node {
	n.id = id
	return n
}

func (n *Node) SetPrompt(prompt string) *Node {
	n.prompt = prompt
	return n
}

func (n *Node) SetHelp(help string) *Node {
	n.help = help
	return n
}

func (n *Node) SetType(typ ValueType) *Node {
	n.typ = typ
	return n
}

func (n *Node) SetDefault(value string) *Node {
	n.defaultVal = value
	return n
}

func (n *Node) Kind() NodeKind    { return n.kind }
func (n *Node) ID() string        { return n.id }
func (n *Node) Prompt() string    { return n.prompt }
func (n *Node) Help() string      { return n.help }
func (n *Node) Type() ValueType   { return n.typ }
func (n *Node) Default() string   { return n.defaultVal }
func (n *Node) Children() []*Node { return append([]*Node(nil), n.children...) }

type NodeState struct {
	ID       string
	Hidden   bool
	Disabled bool
	Value    string
}

type EvalResult struct {
	States      []NodeState
	Diagnostics []api.Diagnostic
}

type LoadResult struct {
	Values      map[string]string
	Diagnostics []api.Diagnostic
}

type EditorBinding struct {
	Tree   *Tree
	Eval   func(map[string]string) EvalResult
	Render func(map[string]string) api.RenderResult
	Load   func(string) LoadResult
}
