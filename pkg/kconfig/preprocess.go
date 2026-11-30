package kconfig

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// variable is one preprocessor assignment. A simple variable (`:=`) was
// expanded when it was defined; a recursive one (`=`) is expanded on every
// use, which is how Linux's scripts/Kconfig.include defines its macros.
type variable struct {
	value     string
	recursive bool
}

// expandText expands $(NAME), $(func,args...) and $(1)..$(9) references.
// file and line are only used for diagnostics and for $(filename)/$(lineno).
func (m *Model) expandText(s, file string, line int) (string, error) {
	return m.expandAt(s, nil, file, line, 0)
}

// expandHere is expandText at the line the parser is currently reading.
func (m *Model) expandHere(s string) (string, error) {
	return m.expandAt(s, nil, m.curFile, m.curLine, 0)
}

func (m *Model) expandAt(s string, args []string, file string, line, depth int) (string, error) {
	if depth > 100 {
		return "", fmt.Errorf("%s:%d: macro expansion is too deep", file, line)
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		j := strings.Index(s[i:], "$(")
		if j < 0 {
			b.WriteString(s[i:])
			break
		}
		j += i
		b.WriteString(s[i:j])
		end, err := macroEnd(s, j+2)
		if err != nil {
			return "", fmt.Errorf("%s:%d: %w", file, line, err)
		}
		name, rawArgs := splitCall(s[j+2 : end])
		expanded := make([]string, len(rawArgs))
		for k, arg := range rawArgs {
			v, err := m.expandAt(arg, args, file, line, depth+1)
			if err != nil {
				return "", err
			}
			expanded[k] = v
		}
		out, err := m.evalMacro(name, expanded, args, file, line, depth)
		if err != nil {
			return "", err
		}
		b.WriteString(out)
		i = end + 1
	}
	return b.String(), nil
}

// macroEnd returns the index of the parenthesis closing the call that opened
// just before start.
func macroEnd(s string, start int) (int, error) {
	nesting := 1
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '(':
			nesting++
		case ')':
			nesting--
			if nesting == 0 {
				return i, nil
			}
		}
	}
	return 0, fmt.Errorf("missing end parenthesis in macro expansion")
}

// splitCall splits the text inside a macro call into its name and arguments.
// Arguments are separated by commas at nesting level zero; $(comma) is the
// conventional way to pass a literal one.
func splitCall(inner string) (string, []string) {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, inner[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, inner[start:])
	return strings.TrimSpace(parts[0]), parts[1:]
}

func (m *Model) evalMacro(name string, args, outer []string, file string, line, depth int) (string, error) {
	// $(1)..$(9) are the arguments of the variable whose body is being
	// expanded.
	// positions[0] is the macro name, so $(1) is outer[1] (kconfiglib uses
	// the same convention).
	if n, err := strconv.Atoi(name); err == nil {
		if n >= 0 && n < len(outer) {
			return outer[n], nil
		}
		return "", nil
	}
	if v, ok := m.vars[name]; ok {
		callArgs := append([]string{name}, args...)
		return m.expandAt(v.value, callArgs, file, line, depth+1)
	}
	switch name {
	case "shell":
		return m.shell(args, file, line)
	case "info":
		if len(args) > 0 {
			fmt.Fprintln(os.Stderr, args[0])
		}
		return "", nil
	case "warning-if":
		if len(args) == 2 && args[0] == "y" {
			m.warnf("%s:%d: %s", file, line, args[1])
		}
		return "", nil
	case "error-if":
		if len(args) == 2 && args[0] == "y" {
			return "", fmt.Errorf("%s:%d: %s", file, line, args[1])
		}
		return "", nil
	case "filename":
		return file, nil
	case "lineno":
		return strconv.Itoa(line), nil
	}
	// Environment variables are tried last, as in kconfiglib.
	if v, ok := m.in.Env[name]; ok {
		return v, nil
	}
	if v, ok := os.LookupEnv(name); ok {
		return v, nil
	}
	return "", nil
}

// shell runs $(shell,command) with the kernel root as the working directory
// and normalizes the output the way kconfiglib does: newlines become spaces
// and the trailing newline is dropped. Results are cached, which matters for
// cc-option and friends: the Linux tree evaluates them dozens of times.
func (m *Model) shell(args []string, file string, line int) (string, error) {
	if len(args) != 1 {
		return "", fmt.Errorf("%s:%d: shell expects one argument, got %d", file, line, len(args))
	}
	command := args[0]
	if out, ok := m.shellCache[command]; ok {
		return out, nil
	}
	cmd := exec.Command("sh", "-c", command)
	if m.in.Repo != "" {
		cmd.Dir = m.in.Repo
	}
	// The command may refer to the compiler as $CC (single dollar, expanded by
	// the shell), so carry the Kconfig environment into it.
	cmd.Env = os.Environ()
	for k, v := range m.in.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	raw, _ := cmd.Output()
	if msg := stderr.String(); msg != "" {
		m.warnf("%s:%d: %q wrote to stderr: %s", file, line, command, strings.TrimSpace(msg))
	}
	out := strings.ReplaceAll(string(raw), "\r\n", "\n")
	out = strings.ReplaceAll(out, "\r", "\n")
	out = strings.TrimRight(out, "\n")
	out = strings.ReplaceAll(out, "\n", " ")
	m.shellCache[command] = out
	return out, nil
}

// splitAssignment recognizes a preprocessor assignment line. Property lines
// never match: they start with a keyword followed by whitespace, not by an
// assignment operator.
func splitAssignment(line string) (name, op, value string, ok bool) {
	i := 0
	for i < len(line) {
		c := line[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.' {
			i++
			continue
		}
		break
	}
	if i == 0 {
		return "", "", "", false
	}
	rest := strings.TrimLeft(line[i:], " \t")
	switch {
	case strings.HasPrefix(rest, ":="):
		return line[:i], ":=", strings.TrimSpace(rest[2:]), true
	case strings.HasPrefix(rest, "+="):
		return line[:i], "+=", strings.TrimSpace(rest[2:]), true
	case strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "=="):
		return line[:i], "=", strings.TrimSpace(rest[1:]), true
	}
	return "", "", "", false
}

// assign records a preprocessor assignment.
func (p *parser) assign(name, op, value, file string, line int) error {
	v, ok := p.m.vars[name]
	if op == ":=" {
		expanded, err := p.m.expandText(value, file, line)
		if err != nil {
			return err
		}
		p.m.vars[name] = variable{value: expanded}
		return nil
	}
	if !ok {
		// `+=` on an undefined variable defines a recursive one.
		p.m.vars[name] = variable{value: value, recursive: true}
		return nil
	}
	if op == "+=" {
		if !v.recursive {
			expanded, err := p.m.expandText(value, file, line)
			if err != nil {
				return err
			}
			v.value += " " + expanded
		} else {
			v.value += " " + value
		}
		p.m.vars[name] = v
		return nil
	}
	p.m.vars[name] = variable{value: value, recursive: true}
	return nil
}
