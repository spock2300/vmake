package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	stdfs "io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/version"
)

//go:embed skills/vmake/SKILL.md
//go:embed skills/vmake/references
//go:embed skills/vmake/examples
var skillFS embed.FS

const skillManifestName = ".vmake-skill.json"

type skillManifest struct {
	SchemaVersion int    `json:"schemaVersion"`
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	BuildDate     string `json:"buildDate,omitempty"`
	SkillDigest   string `json:"skillDigest"`
	InstalledAt   string `json:"installedAt"`
}

func (app *cliApp) newSkillCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Manage AI coding assistant skills",
		Long:  "Install, uninstall, or show path for VMake AI skill.",
	}
	install := app.newSkillInstallCmd()
	install.Flags().StringP("project", "p", "", "Also install to <dir>/.agents/skills/ (path used verbatim)")
	cmd.AddCommand(install, app.newSkillUninstallCmd(), app.newSkillPathCmd())
	return cmd
}

func (app *cliApp) newSkillInstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "Install VMake skill for AI assistants",
		Long: `Installs the VMake skill to ~/.agents/skills/vmake/
so that AI coding assistants (Claude Code, OpenCode, Cursor, etc.) can assist
with VMake build configuration.

Use --project <dir> to also install to <dir>/.agents/skills/vmake/. The path is
used verbatim; it does not search upward for a project root. The install
records the running vmake version and a digest of the skill content, so
vmake doctor can report a copy left behind by an older binary.`,
		Run: func(cmd *cobra.Command, args []string) {
			app.installSkill(cmd.Flag("project").Value.String())
		},
	}
}

func (app *cliApp) newSkillUninstallCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "uninstall",
		Short: "Uninstall VMake skill",
		Run: func(cmd *cobra.Command, args []string) {
			app.uninstallSkill()
		},
	}
}

func (app *cliApp) newSkillPathCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Show skill installation paths",
		Run: func(cmd *cobra.Command, args []string) {
			app.println("Installation paths:")
			app.printf("  Agents: %s\n", getSkillPath())
		},
	}
}

func getSkillPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".agents", "skills", "vmake")
}

func (app *cliApp) installSkill(projectPath string) {
	targets := []string{getSkillPath()}
	if projectPath != "" {
		targets = append(targets, filepath.Join(projectPath, ".agents", "skills", "vmake"))
	}

	wasInstalled := isAlreadyInstalled(targets)

	if err := app.installSkillTargets(targets); err != nil {
		fatalMsg("Failed to install skill: %v", err)
	}

	action := "installed"
	if wasInstalled {
		action = "updated"
	}
	app.printf("VMake skill %s successfully to:\n", action)
	for _, target := range targets {
		app.printf("  %s\n", target)
	}
}

func (app *cliApp) installSkillTargets(targets []string) error {
	if err := copyEmbedToTargets(targets); err != nil {
		return err
	}

	cliRef := generateCLIRef(app.root)
	for _, target := range targets {
		cliPath := filepath.Join(target, "references", "cli.md")
		if err := os.MkdirAll(filepath.Dir(cliPath), 0755); err != nil {
			return fmt.Errorf("create references dir: %w", err)
		}
		if err := os.WriteFile(cliPath, []byte(cliRef), 0644); err != nil {
			return fmt.Errorf("write cli.md: %w", err)
		}
		if err := writeSkillManifest(target); err != nil {
			return fmt.Errorf("write manifest: %w", err)
		}
	}
	return nil
}

func embeddedSkillDigest() (string, error) {
	h := sha256.New()
	err := stdfs.WalkDir(skillFS, "skills/vmake", func(path string, d stdfs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		rel := strings.TrimPrefix(path, "skills/vmake/")
		if rel == "references/cli.md" {
			return nil
		}
		content, err := skillFS.ReadFile(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%s\x00", rel, content)
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeSkillManifest(dir string) error {
	digest, err := embeddedSkillDigest()
	if err != nil {
		return err
	}
	m := skillManifest{
		SchemaVersion: 1,
		Version:       version.Version,
		Commit:        version.GitCommit,
		BuildDate:     version.BuildDate,
		SkillDigest:   digest,
		InstalledAt:   time.Now().UTC().Format(time.RFC3339),
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, skillManifestName), append(data, '\n'), 0644)
}

func readSkillManifest(dir string) (skillManifest, error) {
	data, err := os.ReadFile(filepath.Join(dir, skillManifestName))
	if err != nil {
		return skillManifest{}, err
	}
	var m skillManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return skillManifest{}, err
	}
	return m, nil
}

func (app *cliApp) uninstallSkill() {
	targets := []string{getSkillPath()}
	for _, target := range targets {
		if err := fs.RemoveAll(target); err != nil {
			fatalMsg("Failed to uninstall skill: %v", err)
		}
		app.printf("Removed %s\n", target)
	}
	app.println("VMake skill uninstalled.")
}

func isAlreadyInstalled(targets []string) bool {
	for _, target := range targets {
		if _, err := os.Stat(filepath.Join(target, "SKILL.md")); err == nil {
			return true
		}
	}
	return false
}

func copyEmbedToTargets(targets []string) error {
	return stdfs.WalkDir(skillFS, "skills", func(path string, d stdfs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".md") {
			return nil
		}

		content, err := skillFS.ReadFile(path)
		if err != nil {
			return err
		}

		for _, target := range targets {
			relPath := strings.TrimPrefix(path, "skills/vmake/")
			destPath := filepath.Join(target, relPath)
			if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
				return err
			}
			if err := os.WriteFile(destPath, content, 0644); err != nil {
				return err
			}
		}
		return nil
	})
}

func generateCLIRef(root *cobra.Command) string {
	var b strings.Builder
	b.WriteString("# CLI Reference\n\n")
	b.WriteString("Generated from the live command tree at install time, so installed\n")
	b.WriteString("extension plugin commands appear here too. For plugin details, run\n")
	b.WriteString("`vmake <plugin> --help`.\n\n")

	var walk func(cmd *cobra.Command, parentPath string, depth int)
	walk = func(cmd *cobra.Command, parentPath string, depth int) {
		if !cmd.IsAvailableCommand() || cmd.IsAdditionalHelpTopicCommand() {
			return
		}
		if cmd.Name() == "help" {
			return
		}

		indent := strings.Repeat("  ", depth)
		fullPath := cmd.Name()
		if parentPath != "" {
			fullPath = parentPath + " " + cmd.Name()
		}
		usage := fullPath
		if idx := strings.IndexAny(cmd.Use, " \t"); idx >= 0 {
			usage += cmd.Use[idx:]
		}
		local := cmd.LocalFlags()
		if local.HasFlags() {
			var flags []string
			local.VisitAll(func(f *pflag.Flag) {
				if f.Name == "help" {
					return
				}
				flag := "--" + f.Name
				if f.Value.Type() != "bool" {
					flag += " <value>"
				}
				if f.Shorthand != "" {
					flag += " -" + f.Shorthand
				}
				flags = append(flags, flag)
			})
			if len(flags) > 0 {
				usage += " [" + strings.Join(flags, " ") + "]"
			}
		}

		b.WriteString(fmt.Sprintf("%s`%s`", indent, usage))
		if cmd.Short != "" {
			b.WriteString(fmt.Sprintf(" - %s", cmd.Short))
		}
		b.WriteString("\n")

		for _, sub := range cmd.Commands() {
			walk(sub, fullPath, depth+1)
		}
	}

	walk(root, "", 0)
	return b.String()
}
