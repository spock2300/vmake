package main

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"go.yaml.in/yaml/v3"
)

var updateSkillCLIRef = flag.Bool("update-skill-ref", false, "rewrite the checked-in skill CLI reference snapshot")

var (
	skillBashFenceRE    = regexp.MustCompile("(?ms)```(?:bash|sh)[^\n]*\n(.*?)```")
	skillShellCommentRE = regexp.MustCompile(`\s+#.*$`)
)

func skillMarkdownFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := fs.WalkDir(skillFS, "skills", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		data, err := skillFS.ReadFile(path)
		if err != nil {
			return err
		}
		files[strings.TrimPrefix(path, "skills/vmake/")] = strings.ReplaceAll(string(data), "\r\n", "\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestSkillCLISnapshot(t *testing.T) {
	path := filepath.Join("skills", "vmake", "references", "cli.md")
	app := testApp(t)
	got := generateCLIRef(app.root)
	if *updateSkillCLIRef {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(want), "\r\n", "\n") != got {
		t.Fatalf("references/cli.md is stale; run: go test ./cmd/vmake -run '^TestSkillCLISnapshot$' -update-skill-ref")
	}
}

func TestSkillCLIExamples(t *testing.T) {
	app := testApp(t)
	for rel, content := range skillMarkdownFiles(t) {
		if rel == "references/cli.md" {
			continue
		}
		for _, example := range skillCLIExamples(content) {
			args := splitSkillShellArgs(example)
			if len(args) == 0 || args[0] != "vmake" {
				continue
			}
			if err := validateSkillCLICommand(app.root, args[1:]); err != nil {
				t.Errorf("%s: %v: %s", rel, err, example)
			}
		}
	}
}

func skillCLIExamples(content string) []string {
	var examples []string
	add := func(line string) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			return
		}
		line = strings.TrimPrefix(line, "$ ")
		line = strings.TrimSpace(skillShellCommentRE.ReplaceAllString(line, ""))
		for _, part := range strings.FieldsFunc(line, func(r rune) bool {
			return r == '&' || r == '|' || r == ';'
		}) {
			part = strings.TrimSpace(part)
			if part == "vmake" || strings.HasPrefix(part, "vmake ") {
				examples = append(examples, part)
			}
		}
	}
	for _, block := range skillBashFenceRE.FindAllStringSubmatch(content, -1) {
		for _, line := range strings.Split(block[1], "\n") {
			add(line)
		}
	}
	return examples
}

func splitSkillShellArgs(line string) []string {
	var args []string
	var current strings.Builder
	quote := rune(0)
	flush := func() {
		if current.Len() > 0 {
			args = append(args, current.String())
			current.Reset()
		}
	}
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				current.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t':
			flush()
		default:
			current.WriteRune(r)
		}
	}
	flush()
	return args
}

func validateSkillCLICommand(root *cobra.Command, args []string) error {
	cmd := root
	var positional []string
	for i := 0; i < len(args); i++ {
		token := strings.Trim(args[i], "[]")
		if token == "" {
			continue
		}
		if token == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(token, "-") && token != "-" {
			name, _, hasValue := splitSkillCLIFlag(token)
			flag := lookupSkillCLIFlag(cmd, name)
			if flag == nil {
				return fmt.Errorf("unknown flag %q for %q", token, cmd.CommandPath())
			}
			if !hasValue && flag.NoOptDefVal == "" {
				if i+1 >= len(args) {
					return fmt.Errorf("flag %q needs a value", token)
				}
				i++
			}
			continue
		}
		if sub := skillSubCommand(cmd, token); sub != nil {
			cmd = sub
			continue
		}
		if cmd.HasSubCommands() {
			return fmt.Errorf("unknown subcommand %q for %q", token, cmd.CommandPath())
		}
		positional = append(positional, token)
	}
	if cmd.Args != nil {
		if err := cmd.Args(cmd, positional); err != nil {
			return err
		}
	}
	return nil
}

func splitSkillCLIFlag(token string) (name, value string, hasValue bool) {
	body := strings.TrimLeft(token, "-")
	if idx := strings.IndexByte(body, '='); idx >= 0 {
		return body[:idx], body[idx+1:], true
	}
	if len(token) == 2 || strings.HasPrefix(token, "--") {
		return body, "", false
	}
	return body[:1], body[1:], true
}

func lookupSkillCLIFlag(cmd *cobra.Command, name string) *pflag.Flag {
	if flag := cmd.Flags().Lookup(name); flag != nil {
		return flag
	}
	if flag := cmd.PersistentFlags().Lookup(name); flag != nil {
		return flag
	}
	if flag := cmd.InheritedFlags().Lookup(name); flag != nil {
		return flag
	}
	if len(name) != 1 {
		return nil
	}
	if flag := cmd.Flags().ShorthandLookup(name); flag != nil {
		return flag
	}
	if flag := cmd.PersistentFlags().ShorthandLookup(name); flag != nil {
		return flag
	}
	return cmd.InheritedFlags().ShorthandLookup(name)
}

func skillSubCommand(cmd *cobra.Command, name string) *cobra.Command {
	for _, sub := range cmd.Commands() {
		if sub.Name() == name {
			return sub
		}
	}
	return nil
}

func TestSkillFrontmatter(t *testing.T) {
	dir := t.TempDir()
	if err := testApp(t).installSkillTargets([]string{dir}); err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatalf("read installed SKILL.md: %v", err)
	}
	embedded, err := skillFS.ReadFile("skills/vmake/SKILL.md")
	if err != nil {
		t.Fatalf("read embedded SKILL.md: %v", err)
	}
	if string(installed) != string(embedded) {
		t.Fatal("installed SKILL.md differs from embedded copy")
	}

	meta, err := parseSkillFrontmatter(string(installed))
	if err != nil {
		t.Fatalf("installed SKILL.md frontmatter is invalid YAML: %v", err)
	}
	if meta.Name != "vmake" {
		t.Errorf("frontmatter name = %q, want %q", meta.Name, "vmake")
	}
	if meta.Description == "" {
		t.Fatal("frontmatter description is empty")
	}
	if strings.ContainsAny(meta.Description, "\r\n") {
		t.Errorf("frontmatter description contains unexpected newline: %q", meta.Description)
	}
	for _, want := range []string{
		"VMake C/C++ build system with Go build.go scripts interpreted by yaegi.",
		"Authoritative over guesses: model projects as a two-level dependency graph extended through lifecycle hooks,",
		"and let vmake resolve toolchains internally instead of exporting PATH/CC/CFLAGS.",
	} {
		if !strings.Contains(meta.Description, want) {
			t.Errorf("frontmatter description missing %q; got %q", want, meta.Description)
		}
	}

	broken := "---\nname: vmake\n" +
		"description: VMake build system. Authoritative over guesses: model projects.\n" +
		"---\n# Body\n"
	if _, err := parseSkillFrontmatter(broken); err == nil {
		t.Fatal("expected unquoted ': ' in description to fail YAML parsing")
	}
}

type skillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

func parseSkillFrontmatter(doc string) (skillFrontmatter, error) {
	doc = strings.ReplaceAll(doc, "\r\n", "\n")
	if !strings.HasPrefix(doc, "---\n") {
		return skillFrontmatter{}, fmt.Errorf("missing opening --- delimiter on line 1")
	}
	rest := doc[len("---\n"):]
	lines := strings.Split(rest, "\n")
	closeIdx := -1
	for i, line := range lines {
		if line == "---" || line == "..." {
			closeIdx = i
			break
		}
	}
	if closeIdx < 0 {
		return skillFrontmatter{}, fmt.Errorf("missing closing --- delimiter")
	}

	var meta skillFrontmatter
	if err := yaml.Unmarshal([]byte(strings.Join(lines[:closeIdx], "\n")), &meta); err != nil {
		return skillFrontmatter{}, err
	}
	return meta, nil
}
