package kconfig

import "testing"

func TestTreeAndNodeBuildersAndStringers(t *testing.T) {
	var nilTree *Tree
	if nilTree.Root() != nil {
		t.Fatal("nil Tree.Root() should be nil")
	}

	for tc, want := range map[ValueType]string{
		ValueBool:     "bool",
		ValueTristate: "tristate",
		ValueString:   "string",
		ValueInt:      "int",
		ValueHex:      "hex",
		ValueType(99): "unknown",
	} {
		if got := tc.String(); got != want {
			t.Errorf("ValueType(%d).String() = %q, want %q", tc, got, want)
		}
	}

	for nk, want := range map[NodeKind]string{
		KindMenu:     "menu",
		KindSymbol:   "config",
		KindChoice:   "choice",
		KindComment:  "comment",
		NodeKind(99): "unknown",
	} {
		if got := nk.String(); got != want {
			t.Errorf("NodeKind(%d).String() = %q, want %q", nk, got, want)
		}
	}

	tree := NewTree()
	if tree.Root() == nil || tree.Root().Kind() != KindMenu || tree.Root().ID() != "root" {
		t.Fatalf("NewTree root = %+v", tree.Root())
	}

	menu := tree.AddMenu("System")
	if menu.Kind() != KindMenu || menu.ID() != "menu:System" || menu.Prompt() != "System" {
		t.Fatalf("menu = %+v", menu)
	}
	sym := tree.AddConfig("FOO").SetPrompt("Enable Foo").SetHelp("Foo help").SetType(ValueBool).SetDefault("y")
	if sym.Kind() != KindSymbol || sym.ID() != "FOO" || sym.Prompt() != "Enable Foo" || sym.Help() != "Foo help" || sym.Type() != ValueBool || sym.Default() != "y" {
		t.Fatalf("sym = %+v", sym)
	}
	choice := tree.AddChoice("Mode").SetID("CHOICE_MODE")
	if choice.Kind() != KindChoice || choice.ID() != "CHOICE_MODE" || choice.Prompt() != "Mode" {
		t.Fatalf("choice = %+v", choice)
	}
	optA := choice.AddConfig("MODE_A").SetType(ValueBool)
	if optA.ID() != "MODE_A" || len(choice.Children()) != 1 {
		t.Fatalf("choice children = %+v", choice.Children())
	}
	comment := tree.AddComment("Note")
	if comment.Kind() != KindComment || comment.ID() != "comment:Note" || comment.Prompt() != "Note" {
		t.Fatalf("comment = %+v", comment)
	}

	children := tree.Root().Children()
	if len(children) != 4 {
		t.Fatalf("root children = %d, want 4", len(children))
	}
	children[0] = nil
	if tree.Root().Children()[0] == nil {
		t.Fatal("Node.Children() did not return a defensive copy")
	}
}
