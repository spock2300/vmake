package kconfig

import "strings"

const configPrefix = "CONFIG_"

func (m *Model) Autoconf() string {
	var b strings.Builder
	for _, i := range m.defs {
		s := m.syms[i]
		if !s.writeToConf {
			continue
		}
		name := m.prefix + s.name
		switch s.typ {
		case Bool:
			if s.tri == triY {
				b.WriteString("#define " + name + " 1\n")
			}
		case Tristate:
			switch s.tri {
			case triY:
				b.WriteString("#define " + name + " 1\n")
			case triM:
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

func (m *Model) Config() string {
	var b strings.Builder
	afterEnd := false
	visited := make(map[int]bool, len(m.defs))
	var walk func(nodeIdx int)
	walk = func(nodeIdx int) {
		for _, kid := range m.nodes[nodeIdx].kids {
			n := &m.nodes[kid]
			switch n.kind {
			case kindIf:
				walk(kid)
			case kindMenu:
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
			case kindComment:
				if n.visible {
					b.WriteString("\n#\n# " + n.prompt + "\n#\n")
					afterEnd = false
				}
			case kindChoice:
				walk(kid)
			case kindConfig:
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

func (m *Model) configString(s symbol) string {
	switch s.typ {
	case Bool, Tristate:
		switch s.tri {
		case triY:
			return m.prefix + s.name + "=y\n"
		case triM:
			return m.prefix + s.name + "=m\n"
		}
		return "# " + m.prefix + s.name + " is not set\n"
	case String:
		return m.prefix + s.name + `="` + escape(s.str) + "\"\n"
	case Int, Hex:
		return m.prefix + s.name + "=" + s.str + "\n"
	}
	return ""
}

func escape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`)
}
