package main

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/pkg/catalog"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/lockfile"
	"github.com/spock2300/vmake/pkg/plugin"
	"github.com/spock2300/vmake/pkg/repo"
)

type shellHandler struct {
	generate    func(io.Writer)
	installDir  []string
	installFile string
	postInstall func(home string)
}

func (app *cliApp) newCompletionCmd() *cobra.Command {
	var shellOverride string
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
		ValidArgsFunction: completeStatic("bash", "zsh", "fish", "powershell"),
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
		Run: func(cmd *cobra.Command, args []string) {
			app.runCompletionInstall(shellOverride)
		},
	}
	installCmd.Flags().StringVar(&shellOverride, "shell", "", "override shell detection (bash, zsh, fish)")
	cmd.AddCommand(installCmd)
	app.shells = map[string]shellHandler{
		"bash": {
			generate:    func(w io.Writer) { app.root.GenBashCompletionV2(w, true) },
			installDir:  []string{".local", "share", "bash-completion", "completions"},
			installFile: "vmake",
		},
		"zsh": {
			generate:    func(w io.Writer) { app.root.GenZshCompletion(w) },
			installDir:  []string{".zsh", "completions"},
			installFile: "_vmake",
			postInstall: func(home string) {
				zshrc := filepath.Join(home, ".zshrc")
				if ensureLineInFile(zshrc, "fpath=(~/.zsh/completions $fpath)") {
					app.printf("Added fpath entry to %s\n", zshrc)
				}
			},
		},
		"fish": {
			generate:    func(w io.Writer) { app.root.GenFishCompletion(w, true) },
			installDir:  []string{".config", "fish", "completions"},
			installFile: "vmake.fish",
		},
		"powershell": {
			generate: func(w io.Writer) { app.root.GenPowerShellCompletionWithDesc(w) },
		},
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

func (app *cliApp) runCompletionInstall(shellOverride string) {
	shell := detectShell(shellOverride)
	entry, ok := app.shells[shell]
	if !ok || entry.installFile == "" {
		fatalMsg("unsupported shell: %s (supported: bash, zsh, fish). Use --shell to override.", shell)
	}
	home := homeDir()
	dir := filepath.Join(append([]string{home}, entry.installDir...)...)
	path := filepath.Join(dir, entry.installFile)
	if err := os.MkdirAll(dir, 0755); err != nil {
		fatalErr(fmt.Errorf("create %s: %w", dir, err))
	}
	var buf bytes.Buffer
	entry.generate(&buf)
	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		fatalErr(fmt.Errorf("write %s: %w", path, err))
	}
	app.printf("Installed %s completion to %s\n", shell, path)
	app.printf("Restart your shell or run: exec %s\n", shell)
	if entry.postInstall != nil {
		entry.postInstall(home)
	}
}

func detectShell(override string) string {
	if override != "" {
		return override
	}
	return filepath.Base(os.Getenv("SHELL"))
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
	if err != nil || bytes.Contains(content, []byte(line)) {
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

func completeStatic(values ...string) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return values, cobra.ShellCompDirectiveNoFileComp
	}
}

func (app *cliApp) completeToolchain(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	tcs, err := app.toolchainManager().ListToolchains()
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}
	return slices.Collect(maps.Keys(tcs)), cobra.ShellCompDirectiveNoFileComp
}

var completeInstallType = completeStatic(
	"runtime\tInstall binaries and shared libraries only",
	"sdk\tInstall all artifacts including headers and static libraries",
)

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

func (app *cliApp) completeCatalogPkgRef(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	mgr := repo.NewRepoManager(getReposDir())
	depsDir := ""
	if projectDir := app.findProjectDirSoft(); projectDir != "" {
		depsDir = filepath.Join(projectDir, ".vmake_deps")
	}
	var refs []string
	for _, info := range mgr.ListInfo() {
		var names []string
		if info.Native {
			if depsDir == "" {
				continue
			}
			names, _ = catalog.ListNativePackagesAt(depsDir, info.Name)
		} else {
			var err error
			names, err = mgr.ListPackages(info.Name)
			if err != nil {
				continue
			}
		}
		for _, name := range names {
			refs = append(refs, info.Name+"/"+name)
		}
	}
	return refs, cobra.ShellCompDirectiveNoFileComp
}

func (app *cliApp) completePkgRef(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	projectDir := app.findProjectDirSoft()
	if projectDir == "" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	seen := make(map[string]bool)
	addRef := func(raw string) {
		if ref, ok := repo.OwnerRefFromSourceKey(raw); ok {
			repoName, pkgPart, _ := strings.Cut(ref, "/")
			if validPkgRefComponent(repoName) && validPkgRefComponent(pkgPart) {
				seen[ref] = true
			}
		}
	}
	if refs, err := repo.NewSourceStore(getDepsDirAt(projectDir), "").ListRemoteOwners(); err == nil {
		for _, ref := range refs {
			addRef(ref)
		}
	}
	if l, err := lockfile.Load(getLockfilePathAt(projectDir)); err == nil {
		for _, name := range l.SortedContainerNames() {
			addRef(name)
		}
		for _, name := range l.SortedSourceNames() {
			addRef(name)
		}
	}
	return slices.Sorted(maps.Keys(seen)), cobra.ShellCompDirectiveNoFileComp
}

func (app *cliApp) completeLinkedPkgRef(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	projectDir := app.findProjectDirSoft()
	if projectDir == "" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	local, err := config.LoadLocal(projectDir)
	if err != nil || len(local.Links) == 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return slices.Sorted(maps.Keys(local.Links)), cobra.ShellCompDirectiveNoFileComp
}
