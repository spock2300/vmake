package main

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/gitcmd"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/version"
)

const moduleRoot = "github.com/spock2300/vmake"

func (app *cliApp) newUpdateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "update [version]",
		Short: "Update vmake to latest or specified version",
		Long: `Update vmake using go install.

Examples:
  vmake update          Update to latest stable version
  vmake update v1.2.3   Update to specific version`,
		Run: app.runUpdate,
	}
}

func (app *cliApp) runUpdate(cmd *cobra.Command, args []string) {
	app.printf("Current version: %s\n", version.Version)

	goCmd, err := iexec.LookPath("go")
	fatalErr(err)

	targetVer := ""
	if len(args) > 0 {
		targetVer = strings.TrimSpace(args[0])
		if targetVer == "" {
			fatalMsg("version argument must not be empty")
		}
	} else {
		versions, err := listAvailableVersions()
		fatalErr(err)
		targetVer = pickLatestStable(versions)
		app.printf("Available versions: %s\n", strings.Join(versions, " "))
		app.printf("Selected latest: %s\n", targetVer)
	}

	installTarget := fmt.Sprintf("%s@%s", installModulePath(targetVer), targetVer)
	app.printf("Installing vmake@%s...\n", targetVer)
	fatalErr(iexec.RunToStdout("", goCmd, "install", installTarget))
	app.printf("Update to %s completed!\n", targetVer)
}

func listAvailableVersions() ([]string, error) {
	gitCmd, err := iexec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("git not found: %w", err)
	}
	repoRoot := moduleBaseRoot(moduleRoot)
	output, err := iexec.RunWithOptions(gitCmd, gitcmd.Args("ls-remote", "--tags", "https://"+repoRoot+".git"), iexec.RunOptions{Quiet: true})
	if err != nil {
		return nil, fmt.Errorf("failed to list remote tags: %w", err)
	}
	versions := semverTags(parseRemoteTags(iexec.TrimOutput(output)))
	if len(versions) == 0 {
		return nil, fmt.Errorf("no published versions found")
	}
	return versions, nil
}

func parseRemoteTags(output string) []string {
	var tags []string
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasSuffix(line, "^{}") {
			continue
		}
		if _, tag, ok := strings.Cut(line, "refs/tags/"); ok {
			tags = append(tags, tag)
		}
	}
	return tags
}

func semverTags(versions []string) []string {
	var valid []string
	for _, v := range versions {
		if _, ok := api.ParseVersion(v); ok {
			valid = append(valid, v)
		}
	}
	return valid
}

func pickLatestStable(versions []string) string {
	var stable []string
	for _, v := range versions {
		pv, ok := api.ParseVersion(v)
		if ok && pv.Pre == "" {
			stable = append(stable, v)
		}
	}
	result, ok := api.MatchVersion(stable, ">=0.0.0")
	if !ok {
		fatalMsg("no stable version available")
	}
	return result
}

func installModulePath(ver string) string {
	return installModulePathForRoot(moduleRoot, ver)
}

func installModulePathForRoot(modRoot, ver string) string {
	base := moduleBaseRoot(modRoot)
	if pv, ok := api.ParseVersion(ver); ok && pv.Major >= 2 {
		return fmt.Sprintf("%s/v%d/cmd/vmake", base, pv.Major)
	}
	return base + "/cmd/vmake"
}

func moduleBaseRoot(modRoot string) string {
	if goModuleMajor(modRoot) >= 2 {
		return path.Dir(modRoot)
	}
	return modRoot
}

func goModuleMajorCompatible(modRoot string, major int) bool {
	want := goModuleMajor(modRoot)
	return major == want || (want == 1 && major == 0)
}

func goModuleMajor(modRoot string) int {
	base := path.Base(modRoot)
	if len(base) > 1 && base[0] == 'v' {
		if major, err := strconv.Atoi(base[1:]); err == nil && major >= 2 {
			return major
		}
	}
	return 1
}
