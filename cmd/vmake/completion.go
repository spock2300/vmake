package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/catalog"
	"github.com/spock2300/vmake/pkg/plugin"
	"github.com/spock2300/vmake/pkg/repo"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type shellHandler struct {
	generate func(io.Writer)
	install  func()
}

var completionShell string

func (app *cliApp) newCompletionCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "completion [shell]",
		Short: "Generate shell completion script",
		Long: `Generate shell autocompletion script.

  Print to stdout:
    vmake completion bash  > /etc/bash_completion.d/vmake
    vmake completion zsh   > ~/.zsh/completions/_vmake
    vmake completion fish  > ~/.config/fish/completions/vmake.fish

  Auto-install to your shell profile:
    vmake completion install`,
		Args:              cobra.ExactArgs(1),
		ValidArgs:         []string{"bash", "zsh", "fish", "powershell"},
		ValidArgsFunction: completeCompletionShell,
		Run: func(cmd *cobra.Command, args []string) {
			app.generateCompletion(args[0], app.stdout)
		},
	}
	installCmd := &cobra.Command{
		Use:   "install",
		Short: "Install shell completion to your profile",
		Long: `Detect your shell and install completion automatically.

  bash:  ~/.local/share/bash-completion/completions/vmake
  zsh:   ~/.zsh/completions/_vmake  (appends fpath to an existing ~/.zshrc)
  fish:  ~/.config/fish/completions/vmake.fish`,
		Run: app.runCompletionInstall,
	}
	installCmd.Flags().StringVar(&completionShell, "shell", "", "override shell detection (bash, zsh, fish)")
	cmd.AddCommand(installCmd)
	app.shells = map[string]shellHandler{
		"bash":       {func(w io.Writer) { app.root.GenBashCompletionV2(w, true) }, app.installBashCompletion},
		"zsh":        {func(w io.Writer) { app.root.GenZshCompletion(w) }, app.installZshCompletion},
		"fish":       {func(w io.Writer) { app.root.GenFishCompletion(w, true) }, app.installFishCompletion},
		"powershell": {func(w io.Writer) { app.root.GenPowerShellCompletionWithDesc(w) }, nil},
	}
	return cmd
}

func (app *cliApp) generateCompletion(shell string, w io.Writer) {
	entry, ok := app.shells[shell]
	if !ok || entry.generate == nil {
		fatalMsg("unsupported shell: %s (supported: bash, zsh, fish, powershell)", shell)
	}
	entry.generate(w)
}

func completeCompletionShell(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return []string{"bash", "zsh", "fish", "powershell"}, cobra.ShellCompDirectiveNoFileComp
}

func (app *cliApp) runCompletionInstall(cmd *cobra.Command, args []string) {
	shell := detectShell()
	entry, ok := app.shells[shell]
	if !ok || entry.install == nil {
		fatalMsg("unsupported shell: %s (supported: bash, zsh, fish). Use --shell to override.", shell)
	}
	entry.install()
}

func detectShell() string {
	if completionShell != "" {
		return completionShell
	}
	return filepath.Base(os.Getenv("SHELL"))
}

func (app *cliApp) installCompletion(dir, filename, shell, shellName string) string {
	path := filepath.Join(dir, filename)

	if err := os.MkdirAll(dir, 0755); err != nil {
		fatalErr(fmt.Errorf("create %s: %w", dir, err))
	}

	app.writeCompletionToFile(path, shell)
	app.printf("Installed %s completion to %s\n", shellName, path)
	app.printf("Restart your shell or run: exec %s\n", shellName)
	return path
}

func (app *cliApp) installBashCompletion() {
	home := homeDir()
	app.installCompletion(
		filepath.Join(home, ".local", "share", "bash-completion", "completions"),
		"vmake", "bash", "bash",
	)
}

func (app *cliApp) installZshCompletion() {
	home := homeDir()
	app.installCompletion(
		filepath.Join(home, ".zsh", "completions"),
		"_vmake", "zsh", "zsh",
	)

	zshrc := filepath.Join(home, ".zshrc")
	fpathLine := "fpath=(~/.zsh/completions $fpath)"

	if ensureLineInFile(zshrc, fpathLine) {
		app.printf("Added fpath entry to %s\n", zshrc)
	}
}

func (app *cliApp) installFishCompletion() {
	home := homeDir()
	app.installCompletion(
		filepath.Join(home, ".config", "fish", "completions"),
		"vmake.fish", "fish", "fish",
	)
}

func (app *cliApp) writeCompletionToFile(path, shell string) {
	var buf bytes.Buffer
	app.generateCompletion(shell, &buf)
	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		fatalErr(fmt.Errorf("write %s: %w", path, err))
	}
}

func homeDir() string {
	dir, err := os.UserHomeDir()
	if err != nil {
		fatalMsg("cannot determine home directory: %v", err)
	}
	return dir
}

func ensureLineInFile(path, line string) bool {
	content, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	if bytes.Contains(content, []byte(line)) {
		return false
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0644)
	if err != nil {
		return false
	}
	defer f.Close()

	fmt.Fprintf(f, "\n%s\n", line)
	return true
}

func completeMapKeys[V any](m map[string]V) ([]string, cobra.ShellCompDirective) {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

func completeSlice(s []string) ([]string, cobra.ShellCompDirective) {
	return s, cobra.ShellCompDirectiveNoFileComp
}

func completeToolchain(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	tcs, err := toolchain.GetManager().ListToolchains()
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	return completeMapKeys(tcs)
}

func completeInstallType(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return []string{
		"runtime\tInstall binaries and shared libraries only",
		"sdk\tInstall all artifacts including headers and static libraries",
	}, cobra.ShellCompDirectiveNoFileComp
}

func completeSliceField[T any](items []T, getName func(T) string) ([]string, cobra.ShellCompDirective) {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, getName(item))
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

func completeRepoName(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeSliceField(repo.NewRepoManager(getReposDir()).ListInfo(), func(i repo.RepoInfo) string { return i.Name })
}

func completeExtRepoName(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return completeSliceField(plugin.NewManager(vmakeDir).ListRepos(), func(r plugin.ExtensionRepo) string { return r.Name })
}

func completeCatalogPkgRef(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	mgr := repo.NewRepoManager(getReposDir())
	depsDir := ""
	if projectDir := findProjectDirSoft(); projectDir != "" {
		depsDir = filepath.Join(projectDir, ".vmake_deps")
	}
	var refs []string
	for _, info := range mgr.ListInfo() {
		if info.Native {
			if depsDir == "" {
				continue
			}
			names, _ := catalog.ListNativePackagesAt(depsDir, info.Name)
			for _, name := range names {
				refs = append(refs, info.Name+"/"+name)
			}
			continue
		}
		names, err := mgr.ListPackages(info.Name)
		if err != nil {
			continue
		}
		for _, name := range names {
			refs = append(refs, info.Name+"/"+name)
		}
	}
	return refs, cobra.ShellCompDirectiveNoFileComp
}

func completePkgRef(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	depsDir := getDepsDir()
	repoEntries, err := fs.ListDirEntries(depsDir)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var refs []string
	for _, repoEntry := range repoEntries {
		repoName := repoEntry.Name()
		pkgEntries, err := fs.ListDirEntries(filepath.Join(depsDir, repoName))
		if err != nil {
			continue
		}
		for _, pkgEntry := range pkgEntries {
			refs = append(refs, repoName+"/"+pkgEntry.Name())
		}
	}
	return refs, cobra.ShellCompDirectiveNoFileComp
}
