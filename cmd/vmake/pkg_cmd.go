package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/gitboundary"
	"github.com/spock2300/vmake/pkg/buildreport"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/repo"
)

func (app *cliApp) newPkgCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pkg",
		Short: "Discover packages and manage project sources",
		Long:  `Search registered repositories for available packages and manage packages materialized in this project.`,
	}
	clean := app.newPkgCleanCmd()
	clean.ValidArgsFunction = app.completePkgRef

	search := app.newPkgSearchCmd()
	search.RegisterFlagCompletionFunc("repo", completeRepoName)

	show := app.newPkgShowCmd()
	show.ValidArgsFunction = app.completeCatalogPkgRef

	unlink := app.newPkgUnlinkCmd()
	unlink.ValidArgsFunction = app.completeLinkedPkgRef

	cmd.AddCommand(app.newPkgListCmd(), search, show, clean, app.newPkgLinkCmd(), unlink)
	return cmd
}

func (app *cliApp) newPkgListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List packages materialized in this project",
		Long: `List package working trees under .vmake_deps, including trees no longer needed by the active configuration.

Active source links are printed first. A linked package builds directly from its
worktree, so no tag or version bump is required. Packages without a materialized
src directory are not listed under Package sources; their remaining outputs and
third-party sources stay on disk.`,
		Run: func(cmd *cobra.Command, args []string) {
			root := app.findProjectDir()
			local, err := config.LoadLocal(root)
			fatalErr(err)
			printSourceLinks(cmd.OutOrStdout(), local.Links)
			listPackageSources(cmd.OutOrStdout(), getDepsDirAt(root), local.Links)
		},
	}
}

func printSourceLinks(w io.Writer, links map[string]string) {
	if len(links) == 0 {
		return
	}
	fmt.Fprintln(w, "Source links:")
	for _, name := range slices.Sorted(maps.Keys(links)) {
		fmt.Fprintf(w, "  %s -> %s\n", name, links[name])
	}
}

func (app *cliApp) newPkgSearchCmd() *cobra.Command {
	var opts pkgSearchOptions
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "search [pattern]",
		Short: "Search registered repositories for packages",
		Long: `Search package sources by repository directory layout.

Registry packages are listed from <VMAKE_HOME>/repos/<repo>/packages/.
Native module containers are listed from this project's .vmake_deps/src/<repo>/<module>/src/
(plus active .vmake/local.json links). Native repositories have no global catalog,
so modules that are not cached or linked in the current project cannot be listed.
Member packages inside a native module container are discovered through their container.

The pattern matches repository and package/module names. Use --details to read
container metadata (and build.go descriptions, licenses and versions when a root
build.go is present); details require the repository to be trusted and are skipped
with a warning otherwise.

--for-project adds cached, locked and installed status. Installed status comes
from the default <project>/install/manifest.json; packages installed with a
custom --prefix are not detected.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.runPkgSearch(cmd, args, opts, jsonOut)
		},
	}
	cmd.Flags().StringVar(&opts.repo, "repo", "", "limit the search to one repository")
	cmd.Flags().BoolVar(&opts.details, "details", false, "read build.go; also match description, license and version")
	cmd.Flags().BoolVar(&opts.forProject, "for-project", false, "include cached, locked and installed status")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	return cmd
}

func (app *cliApp) newPkgShowCmd() *cobra.Command {
	var forProject, jsonOut bool
	cmd := &cobra.Command{
		Use:   "show <repo/pkg>[@version]",
		Short: "Show package metadata",
		Long: `Show package or native module container metadata.

Registry packages are read from the repository checkout. Native module containers
must already be cached in this project's .vmake_deps/src/ or linked in .vmake/local.json.
Remote scripts run only when their repository is trusted; otherwise only path and
trust status are shown.

Requires lists dependencies discovered without configuration values; options may
make some of them conditional. Options and targets are resolved only when the
package is part of a project; use 'vmake inspect' and 'vmake config explain' for
those.

Use --for-project to include cached, locked and installed state. Installed
status comes from the default <project>/install/manifest.json; packages
installed with a custom --prefix are not detected. Member packages inside a
native module container are managed through their <repo>/<module> container.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return app.runPkgShow(cmd, args, forProject, jsonOut)
		},
	}
	cmd.Flags().BoolVar(&forProject, "for-project", false, "include cached, locked and installed status")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print machine-readable JSON")
	return cmd
}

func listPackageSources(w io.Writer, depsDir string, links map[string]string) {
	store := repo.NewSourceStore(depsDir, "")
	keys, err := store.ListMaterialized()
	if err != nil {
		fatalErr(err)
	}

	lines := make([]string, 0, len(keys))
	for _, key := range keys {
		line := "  " + key
		if _, linked := links[key]; linked {
			line += " (linked; stale materialized source)"
		}
		lines = append(lines, line)
	}

	if len(lines) == 0 {
		fmt.Fprintln(w, "No package sources")
		return
	}
	fmt.Fprintln(w, "Package sources:")
	for _, line := range lines {
		fmt.Fprintln(w, line)
	}
}

func (app *cliApp) newPkgCleanCmd() *cobra.Command {
	var cleanAll bool
	cmd := &cobra.Command{
		Use:   "clean <repo/name>",
		Short: "Clean package build outputs",
		Long:  `Remove the package build outputs. Use --all to also remove the package working tree.`,
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			pkgRef := args[0]
			_, pkgName := mustSplitPkgRef(pkgRef)
			if strings.Contains(pkgName, "/") {
				fatalMsg("Error: sub-packages are cleaned through their parent package: %s", pkgRef)
			}
			app.commandStorageLocks()
			root := app.findProjectDir()
			fatalErr(kconfig.CheckRecovery(root))
			fatalErr(buildreport.InvalidateReports(root))

			fatalErr(pipeline.CleanPackage(root, getDepsDirAt(root), pkgRef, cleanAll))
			app.printf("Cleaned outputs for '%s'\n", pkgRef)
			if cleanAll {
				app.printf("Cleaned source for '%s'\n", pkgRef)
			}
		},
	}
	cmd.Flags().BoolVarP(&cleanAll, "all", "a", false, "also clean source code")
	return cmd
}

func (app *cliApp) newPkgLinkCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "link <container|pkg> <path>",
		Short: "Build a container or SetGit package from a local working tree",
		Long: `Link a native module container (<repo>/<module>), registry package (<repo>/<pkg>),
native SetGit member (<repo>/<module>/<path>), or local SetGit package (//<path>)
to a local git working tree.

A linked native container loads its vmake.json, member build.go scripts, OnConfig
options and flags/defines from the linked tree. A linked registry package or SetGit
member keeps its wrapper build.go and replaces only the upstream source tree. Links
are machine-local, stored in .vmake/local.json, and ignore versions, tags and version
constraints.

While linked, edit the worktree and rerun the build; uncommitted edits are
compiled, and no commit, tag, version bump or 'vmake deps update' is required.
The existing lock entry is kept unchanged until you unlink.

Linking removes any existing materialized src/state for the target under
.vmake_deps. Per-build outputs and own-Git third-party source trees are kept.
After unlink, the next build uses the existing lock entry when present.`,
		Args: cobra.ExactArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			app.commandStorageLocks()
			projectDir := app.findProjectDir()
			depsDir := getDepsDirAt(projectDir)
			fatalErr(kconfig.CheckRecovery(projectDir))
			name, path := args[0], args[1]
			abs, err := pipeline.ValidateSourceLink(context.Background(), projectDir, depsDir, getReposDir(), name, path)
			fatalErr(err)
			if err := ensureLocalLinkIgnored(projectDir); err != nil {
				fatalErr(err)
			}
			local, err := config.LoadLocal(projectDir)
			fatalErr(err)
			local.Links[name] = abs
			fatalErr(config.SaveLocal(projectDir, local))

			sourceStore := repo.NewSourceStoreFromManager(repo.NewSourceManager(depsDir, getCacheDir()).WithSession(app.commandStorageLocks()))
			if err := pipeline.ReleasePackageSource(projectDir, sourceStore, name); err != nil {
				fatalErr(fmt.Errorf("link saved for %s, but removing materialized source failed: %w", name, err))
			}
			app.printf("Linked %s -> %s\n", name, abs)
			app.println("Removed the materialized src/state for this target; build outputs and third-party sources are kept.")
			app.println("The linked tree supplies the source while linked; its vmake.lock entry is ignored until 'vmake pkg unlink'.")
		},
	}
}

func (app *cliApp) newPkgUnlinkCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unlink <container|pkg>",
		Short: "Remove a local source link",
		Long: `Remove the local source link. The next build uses the package's vmake.lock
entry when present; otherwise it resolves and writes one. Untagged working-tree
HEADs are not selected after unlink. Run 'vmake deps update' only if you want
to re-resolve newer versions; project pins and version constraints still apply.`,
		Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			app.commandStorageLocks()
			projectDir := app.findProjectDir()
			name := args[0]
			local, err := config.LoadLocal(projectDir)
			fatalErr(err)
			if _, ok := local.Links[name]; !ok {
				fatalMsg("package %s is not linked", name)
			}
			delete(local.Links, name)
			fatalErr(config.SaveLocal(projectDir, local))
			app.printf("Unlinked %s; the next build uses the existing vmake.lock entry when present.\n", name)
			app.println("Run 'vmake deps update' only if you want to re-resolve newer versions.")
		},
	}
}

func ensureLocalLinkIgnored(projectDir string) error {
	rel := filepath.ToSlash(filepath.Join(".vmake", config.LocalFileName))
	root, ok, err := gitboundary.GitProjectTopLevel(context.Background(), projectDir, projectDir)
	if err != nil {
		return err
	}
	if ok {
		out, err := gitboundary.Run([]string{"ls-files", "--", rel}, iexec.RunOptions{Dir: root, Quiet: true})
		if err != nil {
			return err
		}
		if len(out) != 0 {
			return fmt.Errorf("%s is tracked by git; add it to .gitignore before linking", rel)
		}
	}
	_, err = ensureGitignoreEntry(projectDir, rel, rel, ".vmake/", ".vmake", ".vmake/*")
	return err
}
