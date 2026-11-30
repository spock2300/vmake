package kconfig

import "strings"

// configPrefix is the default .config prefix; Load and Values use it when
// Inputs.Prefix is empty.
// It matches CONFIG_=LOSCFG_ in the upstream build and is fixed here so the
// package has no environment to consult.
const configPrefix = "CONFIG_"

// Autoconf returns the config.h contents.
func (m *Model) Autoconf() string {
	var b strings.Builder
	for _, i := range m.defs {
		s := m.syms[i]
		if !s.writeToConf {
			continue
		}
		name := m.prefix + s.Name
		switch s.Type {
		case Bool:
			if s.tri == 2 {
				b.WriteString("#define " + name + " 1\n")
			}
		case Tristate:
			switch s.tri {
			case 2:
				b.WriteString("#define " + name + " 1\n")
			case 1:
				b.WriteString("#define " + name + "_MODULE 1\n")
			}
		case String:
			b.WriteString("#define " + name + ` "` + escape(s.str) + "\"\n")
		case Int:
			b.WriteString("#define " + name + " " + s.str + "\n")
		case Hex:
			val := s.str
			if !strings.HasPrefix(val, "0x") && !strings.HasPrefix(val, "0X") {
				val = "0x" + val
			}
			b.WriteString("#define " + name + " " + val + "\n")
		}
	}
	return b.String()
}

// Config returns the resolved .config contents.
func (m *Model) Config() string {
	var b strings.Builder
	afterEnd := false
	visited := make(map[int]bool, len(m.defs))
	var walk func(node int)
	walk = func(node int) {
		for _, kid := range m.nodes[node].kids {
			n := &m.nodes[kid]
			switch n.kind {
			case KindIf:
				walk(kid)
			case KindMenu:
				show := n.visible
				if show {
					b.WriteString("\n#\n# " + n.prompt + "\n#\n")
					afterEnd = false
				}
				walk(kid)
				if show {
					b.WriteString("# end of " + n.prompt + "\n")
					afterEnd = true
				}
			case KindComment:
				if n.visible {
					b.WriteString("\n#\n# " + n.prompt + "\n#\n")
					afterEnd = false
				}
			case KindChoice:
				walk(kid)
			case KindConfig:
				si := n.sym
				if visited[si] {
					continue
				}
				visited[si] = true
				s := m.syms[si]
				if !s.writeToConf {
					continue
				}
				if afterEnd {
					b.WriteString("\n")
					afterEnd = false
				}
				b.WriteString(m.configString(s))
			}
		}
	}
	walk(m.root)
	return b.String()
}

// configString is one symbol's line in a .config file.
func (m *Model) configString(s Symbol) string {
	switch s.Type {
	case Bool, Tristate:
		switch s.tri {
		case 2:
			return m.prefix + s.Name + "=y\n"
		case 1:
			return m.prefix + s.Name + "=m\n"
		}
		return "# " + m.prefix + s.Name + " is not set\n"
	case String:
		return m.prefix + s.Name + `="` + escape(s.str) + "\"\n"
	case Int, Hex:
		return m.prefix + s.Name + "=" + s.str + "\n"
	}
	return ""
}

// escape protects a string for the .config and autoconf formats.
func escape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`)
}
