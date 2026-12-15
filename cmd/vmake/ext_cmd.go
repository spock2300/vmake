package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/spock2300/vmake/internal/assets"
	"github.com/spock2300/vmake/internal/flock"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/plugin"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func (app *cliApp) newExtCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use: "ext", Short: "Manage extension repositories",
		Long: `Manage extension repositories that contain plugins and compiler definitions for vmake.`,
	}
	add, remove, list, update, provision := app.newExtAddCmd(), app.newExtRemoveCmd(), app.newExtListCmd(), app.newExtUpdateCmd(), app.newExtProvisionCmd()
	trust, untrust := app.newExtTrustCmd(), app.newExtUntrustCmd()
	remove.ValidArgsFunction = completeExtRepoName
	update.ValidArgsFunction = completeExtRepoName
	provision.ValidArgsFunction = completeExtRepoName
	trust.ValidArgsFunction = completeExtRepoName
	untrust.ValidArgsFunction = completeExtRepoName
	cmd.AddCommand(add, remove, list, update, provision, trust, untrust)
	return cmd
}

func (app *cliApp) newExtAddCmd() *cobra.Command {
	return &cobra.Command{
		Use: "add <name> <git-url>", Short: "Add an extension repository",
		Args: cobra.ExactArgs(2), Run: app.runExtAdd,
	}
}

func (app *cliApp) newExtRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use: "remove <name>", Short: "Remove an extension repository",
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			name := args[0]
			fatalErr(removeExtensionRepo(name))
			app.printf("Removed repository '%s'\n", name)
		},
	}
}

func removeExtensionRepo(name string) error {
	mgr := plugin.NewManager(vmakeDir)
	lock, err := mgr.LockRepo(name, true)
	if err != nil {
		return err
	}
	defer lock.Release()
	if err := mgr.RemoveRepo(name); err != nil {
		return err
	}
	if err := revokeExtension(name); err != nil {
		vlog.Error("reset trust for removed extension %s: %v", name, err)
	}
	return nil
}

func (app *cliApp) newExtTrustCmd() *cobra.Command {
	return &cobra.Command{
		Use: "trust <name>", Short: "Trust an extension repository and its future updates",
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			fatalErr(app.trustExtension(args[0]))
		},
	}
}

func (app *cliApp) newExtUntrustCmd() *cobra.Command {
	return &cobra.Command{
		Use: "untrust <name>", Short: "Revoke trust for an extension repository",
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			name := args[0]
			lock, err := plugin.NewManager(vmakeDir).LockRepo(name, true)
			fatalErr(err)
			defer lock.Release()
			fatalErr(revokeExtension(name))
			app.printf("Untrusted extension '%s'\n", name)
		},
	}
}

func (app *cliApp) newExtListCmd() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List extension repositories and plugins", Run: app.runExtList,
	}
}

func (app *cliApp) newExtUpdateCmd() *cobra.Command {
	return &cobra.Command{
		Use: "update [name]", Short: "Update extension repositories",
		Long: `Update extension repositories by pulling latest changes.
If no name is given, all repositories are updated.`, Run: app.runExtUpdate,
	}
}

func (app *cliApp) newExtProvisionCmd() *cobra.Command {
	return &cobra.Command{
		Use: "provision <name>", Short: "Install the current host's toolchains declared by an extension repository",
		Args: cobra.ExactArgs(1), Run: app.runExtProvision,
	}
}

func (app *cliApp) runExtAdd(cmd *cobra.Command, args []string) {
	name, gitURL := args[0], args[1]
	mgr := plugin.NewManager(vmakeDir)
	fatalErr(mgr.AddRepo(name, gitURL))
	app.printf("Added extension repository '%s' from %s\n", name, gitURL)
	if app.confirmTrust(fmt.Sprintf("The extension repository %q provides code that vmake will execute (full system access). Trusting it also trusts all future updates.", name)) {
		if err := app.trustExtension(name); err != nil {
			vlog.Error("record trust for extension %s: %v", name, err)
			app.printf("Extension '%s' remains untrusted; run 'vmake ext trust %s' after reviewing it.\n", name, name)
		}
	} else {
		app.printf("Extension '%s' is untrusted; plugins and toolchains will not load until you run 'vmake ext trust %s'.\n", name, name)
	}
	plugins, err := mgr.DiscoverPlugins()
	if err != nil {
		vlog.Error("%v", err)
	}
	for _, p := range plugins {
		if p.RepoName == name {
			app.printf("  Found plugin: %s\n", p.PluginName)
		}
	}
}

func (app *cliApp) runExtList(cmd *cobra.Command, args []string) {
	mgr := plugin.NewManager(vmakeDir)
	repos := mgr.ListRepos()
	if len(repos) == 0 {
		app.println("No extension repositories found")
		app.println("Use 'vmake ext add <name> <url>' to add one")
		return
	}
	app.println("Extension repositories:")
	for _, r := range repos {
		app.printf("  %s\n    URL: %s\n    Path: %s\n", r.Name, r.URL, r.Path)
		defs, err := toolchain.ScanRepoToolchains(r.Path)
		if err != nil {
			vlog.Error("%v", err)
		}
		for _, def := range defs {
			app.printf("    Compiler: %s (%s)\n", def.Name, def.Version)
			if def.TargetOS != "" || def.TargetTriple != "" {
				app.printf("    Targets:  os=%s triple=%s\n", def.TargetOS, def.TargetTriple)
			}
		}
	}
	plugins, err := mgr.DiscoverPlugins()
	if err != nil {
		vlog.Error("%v", err)
	}
	if len(plugins) > 0 {
		app.println("\nDiscovered plugins:")
		for _, p := range plugins {
			app.printf("  %s/%s (%s) - %s\n", p.RepoName, p.PluginName, p.Info.Version, p.Info.Description)
		}
	}
}

func (app *cliApp) runExtUpdate(cmd *cobra.Command, args []string) {
	mgr := plugin.NewManager(vmakeDir)
	if len(args) == 1 {
		name := args[0]
		app.printf("Updating extension repository '%s'...\n", name)
		fatalErr(updateExtensionRepo(mgr, name))
		app.printf("Updated '%s'.\n", name)
		app.println(trustKeptNotice)
		return
	}
	repos := mgr.ListRepos()
	if len(repos) == 0 {
		app.println("No extension repositories found")
		return
	}
	for _, r := range repos {
		app.printf("Updating '%s'...\n", r.Name)
		if err := updateExtensionRepo(mgr, r.Name); err != nil {
			vlog.Error("  Error: %v", err)
		}
	}
	app.println("Done.")
	app.println(trustKeptNotice)
}

func (app *cliApp) runExtProvision(cmd *cobra.Command, args []string) {
	name := args[0]
	mgr := plugin.NewManager(vmakeDir)
	if !mgr.Exists(name) {
		fatalErr(fmt.Errorf("extension repository '%s' not found", name))
	}
	repoDir := mgr.Path(name)
	lock, err := mgr.LockRepo(name, false)
	fatalErr(err)
	defs, scanErr := func() ([]toolchain.ToolchainDef, error) {
		defer lock.Release()
		trusted, err := extensionTrusted(name)
		fatalErr(err)
		if !trusted {
			fatalErr(fmt.Errorf("extension repository '%s' is not trusted; run 'vmake ext trust %s' after reviewing it", name, name))
		}
		return toolchain.ScanRepoToolchains(repoDir)
	}()
	if len(defs) == 0 && scanErr == nil {
		app.printf("Extension '%s' declares no toolchains\n", name)
		return
	}
	var failures []error
	counts := make(map[string]int, len(defs))
	for i := range defs {
		counts[defs[i].Name]++
	}
	duplicateReported := make(map[string]bool)
	installed, skipped := 0, 0
	for i := range defs {
		def := &defs[i]
		if counts[def.Name] > 1 {
			if !duplicateReported[def.Name] {
				failures = append(failures, fmt.Errorf("toolchain '%s' is defined more than once", def.Name))
				duplicateReported[def.Name] = true
			}
			continue
		}
		installation, err := def.Installation()
		if err != nil {
			app.printf("Skipping toolchain '%s': %v\n", def.Name, err)
			skipped++
			continue
		}
		if installation == nil {
			app.printf("Skipping toolchain '%s': no installations declared\n", def.Name)
			skipped++
			continue
		}
		tc, err := toolchain.Install(*def, repoDir, getToolchainsDir())
		if err != nil {
			failures = append(failures, fmt.Errorf("toolchain '%s': %w", def.Name, err))
			continue
		}
		installed++
		app.printf("Toolchain '%s' is ready at %s\n", def.Name, tc.InstallPath)
	}
	if scanErr != nil {
		failures = append(failures, scanErr)
	}
	app.printf("Provisioned %d toolchain(s) for %s/%s (%d skipped)\n", installed, runtime.GOOS, runtime.GOARCH, skipped)
	if len(failures) > 0 {
		fatalErr(errors.Join(failures...))
	}
}

func updateExtensionRepo(mgr *plugin.Manager, name string) error {
	lock, err := mgr.LockRepo(name, true)
	if err != nil {
		return err
	}
	defer lock.Release()
	return mgr.UpdateRepoLocked(name)
}

// loadedPluginCommands are the plugin commands of this process. Plugins are
// interpreted and registered once per process because toolchain registration is
// process-scoped; every later invocation attaches the same commands to its own
// tree.
var loadedPluginCommands []*cobra.Command

func loadPlugins(app *cliApp, definitionsOnly bool) {
	if pluginsLoaded {
		return
	}
	pluginsLoaded = !definitionsOnly
	mgr := plugin.NewManager(vmakeDir)
	tcMgr := toolchain.GetManager()
	trusted := make(map[string]bool)
	for _, repo := range mgr.ListRepos() {
		var lock *flock.FileLock
		var err error
		if definitionsOnly {
			lock, err = mgr.LockExisting(repo.Name)
		} else {
			lock, err = mgr.LockRepo(repo.Name, false)
		}
		if err != nil {
			vlog.Error("lock extension repository %s: %v", repo.Name, err)
			continue
		}
		ok, err := verifyExtension(repo.Name, definitionsOnly)
		if err != nil {
			_ = lock.Release()
			vlog.Error("extension repository %s: %v", repo.Name, err)
			continue
		}
		if !ok {
			_ = lock.Release()
			vlog.Error("extension repository '%s' is not trusted; plugins and toolchains were not loaded (run 'vmake ext trust %s')", repo.Name, repo.Name)
			continue
		}
		tcMgr.RegisterRepo(repo.Path, getToolchainsDir())
		if definitionsOnly {
			if !app.pluginFlagsUnknown {
				plugins, err := repo.DiscoverPlugins()
				app.pluginFlagsUnknown = err != nil || len(plugins) > 0
			}
			_ = lock.Release()
			continue
		}
		heldExtensionLocks = append(heldExtensionLocks, lock)
		trusted[repo.Name] = true
	}
	if definitionsOnly {
		return
	}
	plugins, err := mgr.DiscoverPlugins()
	if err != nil {
		vlog.Error("%v", err)
	}
	for _, p := range plugins {
		if !trusted[p.RepoName] {
			continue
		}
		if existing, _, err := app.root.Find([]string{p.PluginName}); err == nil && existing != app.root {
			vlog.Error("extension plugin %s/%s conflicts with command %s", p.RepoName, p.PluginName, existing.CommandPath())
			continue
		}
		loaded, err := plugin.Load(p.PluginDir)
		if err != nil {
			vlog.Error("extension plugin '%s' load failed: %v", p.PluginName, err)
			continue
		}
		pluginCmd := &cobra.Command{Use: p.PluginName, Short: p.Info.Description}
		registration := toolchain.NewRegistration(tcMgr)
		ctx := &plugin.Context{
			VMakeDir: vmakeDir, PluginDir: p.PluginDir,
			RepoDir: filepath.Dir(p.PluginDir), CommandName: p.PluginName,
			AddSubCommand:     func(cmd *cobra.Command) { pluginCmd.AddCommand(cmd) },
			RegisterToolchain: registration.RegisterToolchain,
			GetToolchains:     registration.GetToolchains,
			SetOnMissing:      func(name string, fn func(string) (*toolchain.Toolchain, error)) { registration.SetOnMissing(name, fn) },
			AddGlobalCFlags:   registration.AddGlobalCFlags,
			AddGlobalCxxFlags: registration.AddGlobalCxxFlags,
			AddGlobalLdFlags:  registration.AddGlobalLdFlags,
			DownloadFile:      assets.DownloadFile, ExtractToDir: assets.ExtractToDir, RunGitLFS: assets.RunGitLFS,
		}
		if err := plugin.RunMain(loaded, ctx); err != nil {
			registration.Abort()
			vlog.Error("%v", err)
			continue
		}
		if err := registration.Commit(); err != nil {
			registration.Abort()
			vlog.Error("plugin %s initialization: %v", p.PluginName, err)
			continue
		}
		wrapCommandArgs(pluginCmd)
		loadedPluginCommands = append(loadedPluginCommands, pluginCmd)
	}
	for _, err := range tcMgr.ToolchainErrors() {
		vlog.Error("Unavailable toolchain: %s", formatToolchainDefinitionError(err))
	}
}
