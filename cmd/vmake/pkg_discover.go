package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	quietpkg "github.com/spock2300/vmake/internal/quiet"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/buildscript"
	"github.com/spock2300/vmake/pkg/catalog"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/repo"
)

type pkgSearchOptions struct {
	pattern    string
	repo       string
	details    bool
	forProject bool
}

type (
	pkgStatus       = catalog.Status
	pkgSearchEntry  = catalog.SearchEntry
	pkgSearchResult = catalog.SearchResult
	pkgShowResult   = catalog.ShowResult
	pkgStatusReader = catalog.StatusReader
)

func (app *cliApp) runPkgSearch(cmd *cobra.Command, args []string, opts pkgSearchOptions, jsonOut bool) error {
	if len(args) > 0 {
		opts.pattern = args[0]
	}
	result, err := app.searchPackages(opts)
	if err != nil {
		return err
	}
	if jsonOut {
		return writePkgJSON(cmd.OutOrStdout(), result)
	}
	return writePkgSearchTable(cmd.OutOrStdout(), result, opts)
}

func (app *cliApp) runPkgShow(cmd *cobra.Command, args []string, forProject, jsonOut bool) error {
	repoName, pkgName, version, err := splitPkgShowArg(args[0])
	if err != nil {
		return &usageError{err: err}
	}
	var statuses *pkgStatusReader
	if forProject {
		statuses, err = app.newPkgStatusReader()
		if err != nil {
			return err
		}
	}
	result, err := app.loadPkgShow(repoName, pkgName, version)
	if err != nil {
		return err
	}
	if statuses != nil {
		result.Status = statuses.ForPackage(repoName, pkgName)
	}
	if jsonOut {
		return writePkgJSON(cmd.OutOrStdout(), result)
	}
	return writePkgShowTable(cmd.OutOrStdout(), result)
}

func (app *cliApp) searchPackages(opts pkgSearchOptions) (*pkgSearchResult, error) {
	mgr := repo.NewRepoManager(getReposDir())
	infos := mgr.ListInfo()
	if opts.repo != "" && !slices.ContainsFunc(infos, func(info repo.RepoInfo) bool { return info.Name == opts.repo }) {
		return nil, &usageError{err: fmt.Errorf("repository %q not found; run 'vmake repo list'", opts.repo)}
	}

	var statuses *pkgStatusReader
	if opts.forProject {
		var err error
		statuses, err = app.newPkgStatusReader()
		if err != nil {
			return nil, err
		}
	}

	result := &pkgSearchResult{
		SchemaVersion: 1,
		Packages:      []pkgSearchEntry{},
		Warnings:      []string{},
	}
	if len(infos) == 0 {
		result.Warnings = append(result.Warnings, "no repositories found; run 'vmake repo add'")
		return result, nil
	}

	for _, info := range infos {
		if opts.repo != "" && info.Name != opts.repo {
			continue
		}
		entries, warnings := catalog.Open(app.catalogEnv(mgr)).Search(info.Name, catalog.SearchOptions{
			Pattern:    opts.pattern,
			Repo:       opts.repo,
			Details:    opts.details,
			ForProject: opts.forProject,
		}, statuses)
		result.Packages = append(result.Packages, entries...)
		result.Warnings = append(result.Warnings, warnings...)
	}

	filtered := make([]pkgSearchEntry, 0, len(result.Packages))
	for _, entry := range result.Packages {
		if catalog.EntryMatches(entry, opts.pattern) {
			filtered = append(filtered, entry)
		}
	}
	result.Packages = filtered
	slices.SortFunc(result.Packages, func(a, b pkgSearchEntry) int {
		return cmp.Or(cmp.Compare(a.Repo, b.Repo), cmp.Compare(a.Name, b.Name))
	})
	return result, nil
}

func (app *cliApp) catalogEnv(mgr *repo.RepoManager) catalog.Env {
	return catalog.Env{
		Repo:        mgr,
		ProjectDir:  app.findProjectDirSoft(),
		CacheDir:    getCacheDir(),
		RepoTrusted: repoScriptTrusted,
		LoadScript:  loadPackageScript,
	}
}

func loadPackageScript(src buildscript.Source) (*api.Package, error) {
	restore := quietpkg.Enter(quietpkg.Script)
	defer restore()
	return catalog.LoadPackageScript(src, repoScriptTrusted)
}

func (app *cliApp) loadPkgShow(repoName, pkgName, version string) (*pkgShowResult, error) {
	res, isUsage, err := catalog.Open(app.catalogEnv(repo.NewRepoManager(getReposDir()))).Show(repoName, pkgName, version)
	if err != nil {
		if isUsage {
			return nil, &usageError{err: err}
		}
		return nil, err
	}
	return res, nil
}

func (app *cliApp) newPkgStatusReader() (*pkgStatusReader, error) {
	projectDir := app.findProjectDirSoft()
	if projectDir == "" {
		return nil, &usageError{err: fmt.Errorf("not inside a vmake project; --for-project requires a project")}
	}
	return newPkgStatusReaderAt(projectDir, filepath.Join(projectDir, ".vmake_deps"), getCacheDir())
}

func newPkgStatusReaderAt(projectDir, depsDir, cacheDir string) (*pkgStatusReader, error) {
	installed := map[string]bool{}
	manifest, err := pipeline.LoadInstallManifest(filepath.Join(projectDir, "install", "manifest.json"))
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("load install manifest: %w", err)
	}
	if manifest != nil {
		for _, entry := range manifest.Packages {
			installed[entry.Name] = true
		}
	}
	return catalog.NewStatusReaderAt(projectDir, depsDir, cacheDir, installed)
}

func splitPkgShowArg(arg string) (string, string, string, error) {
	version := ""
	if idx := strings.LastIndex(arg, "@"); idx > 0 {
		version = arg[idx+1:]
		arg = arg[:idx]
		if version == "" {
			return "", "", "", fmt.Errorf("empty version after '@' in %q", arg+"@")
		}
	}
	if strings.Count(arg, "/") > 1 {
		return "", "", "", fmt.Errorf("native container members are inspected via 'vmake inspect' or their module container: %s", arg)
	}
	repoName, pkgName, ok := api.SplitPackageRef(arg)
	if !ok || !validPkgRefComponent(repoName) || !validPkgRefComponent(pkgName) {
		return "", "", "", fmt.Errorf("invalid package reference: %s", arg)
	}
	return repoName, pkgName, version, nil
}

func pkgSearchSource(entry pkgSearchEntry) string {
	if entry.Cached {
		return entry.Source + " (cached)"
	}
	return entry.Source
}

func writePkgJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func writePkgSearchTable(w io.Writer, result *pkgSearchResult, opts pkgSearchOptions) error {
	for _, warning := range result.Warnings {
		vlog.Error("Warning: %s", warning)
	}
	if len(result.Packages) == 0 {
		if opts.pattern != "" {
			fmt.Fprintf(w, "No packages matching %q.\n", opts.pattern)
		} else {
			fmt.Fprintln(w, "No packages found.")
		}
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	header := []string{"REPO", "PACKAGE", "SOURCE"}
	if opts.details {
		header = append(header, "LATEST", "LICENSE", "DESCRIPTION")
	}
	if opts.forProject {
		header = append(header, "STATUS")
	}
	fmt.Fprintln(tw, strings.Join(header, "\t"))
	for _, entry := range result.Packages {
		row := []string{entry.Repo, entry.Name, pkgSearchSource(entry)}
		if opts.details {
			row = append(row, valueOrDash(inspectOneLine(entry.Latest)), valueOrDash(inspectOneLine(entry.License)), valueOrDash(inspectOneLine(entry.Description)))
		}
		if opts.forProject {
			row = append(row, catalog.StatusText(entry.Status))
		}
		fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	return tw.Flush()
}

func writePkgShowTable(w io.Writer, result *pkgShowResult) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(label, value string) {
		if value != "" {
			fmt.Fprintf(tw, "  %s\t%s\n", label, value)
		}
	}
	fmt.Fprintf(tw, "%s/%s\n", result.Repo, result.Name)
	row("Source", result.Source)
	row("Path", inspectOneLine(result.Path))
	if result.Linked {
		fmt.Fprintf(tw, "  Linked\t%s\n", inspectOneLine(result.LinkPath))
	}
	row("Trusted", yesNo(result.Trusted))
	row("Description", inspectOneLine(result.Description))
	row("License", inspectOneLine(result.License))
	row("Homepage", inspectOneLine(result.Homepage))
	row("Version", result.Version)
	if result.Ref != result.Version {
		row("Ref", result.Ref)
	}
	row("Latest", result.Latest)
	row("Versions", strings.Join(result.Versions, ", "))
	row("Git", inspectOneLine(strings.Join(result.Git, ", ")))
	if result.Trusted && result.Warning == "" {
		reqs := "(none)"
		if len(result.Requires) > 0 {
			reqs = inspectOneLine(strings.Join(result.Requires, ", "))
		}
		row("Requires (discovery)", reqs)
	}
	if result.Status != nil {
		row("Project", catalog.StatusText(result.Status))
	}
	row("Add", result.Add)
	row("Warning", inspectOneLine(result.Warning))
	return tw.Flush()
}

func valueOrDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}
