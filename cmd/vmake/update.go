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

const (
	moduleRoot = "github.com/spock2300/vmake"
	modulePath = moduleRoot + "/cmd/vmake"
)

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
		targetVer = args[0]
		fatalErr(validateRequestedVersion(targetVer))
	} else {
		versions, err := listAvailableVersions()
		fatalErr(err)
		targetVer = pickLatestStable(versions)
		app.printf("Available versions: %s\n", strings.Join(versions, " "))
		app.printf("Selected latest: %s\n", targetVer)
	}

	app.printf("Installing vmake@%s...\n", targetVer)
	fatalErr(iexec.RunToStdout("", goCmd, "install", fmt.Sprintf("%s@%s", modulePath, targetVer)))
	app.printf("Update to %s completed!\n", targetVer)
}

func listAvailableVersions() ([]string, error) {
	gitCmd, err := iexec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("git not found: %w", err)
	}
	output, err := iexec.RunWithOptions(gitCmd, gitcmd.Args("ls-remote", "--tags", "https://"+moduleRoot+".git"), iexec.RunOptions{Quiet: true})
	if err != nil {
		return nil, fmt.Errorf("failed to list remote tags: %w", err)
	}
	versions := compatibleVersions(parseRemoteTags(iexec.TrimOutput(output)))
	if len(versions) == 0 {
		return nil, fmt.Errorf("no published versions found")
	}
	return versions, nil
}

func parseRemoteTags(output string) []string {
	var tags []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasSuffix(line, "^{}") {
			continue
		}
		idx := strings.Index(line, "refs/tags/")
		if idx < 0 {
			continue
		}
		tags = append(tags, line[idx+len("refs/tags/"):])
	}
	return tags
}

func compatibleVersions(versions []string) []string {
	var compatible []string
	for _, v := range versions {
		if pv, ok := api.ParseVersion(v); ok && versionMajorCompatible(pv.Major) {
			compatible = append(compatible, v)
		}
	}
	return compatible
}

func pickLatestStable(versions []string) string {
	var stable []string
	for _, v := range versions {
		pv, ok := api.ParseVersion(v)
		if ok && pv.Pre == "" && versionMajorCompatible(pv.Major) {
			stable = append(stable, v)
		}
	}
	result, ok := api.MatchVersion(stable, ">=0.0.0")
	if !ok {
		fatalMsg("no stable version available")
	}
	return result
}

func validateRequestedVersion(v string) error {
	pv, ok := api.ParseVersion(v)
	if !ok {
		return nil
	}
	if !versionMajorCompatible(pv.Major) {
		return fmt.Errorf("version %s is not installable from %s: module path requires major version %d", v, modulePath, moduleMajor())
	}
	return nil
}

func versionMajorCompatible(major int) bool {
	want := moduleMajor()
	return major == want || (want == 1 && major == 0)
}

func moduleMajor() int {
	base := path.Base(moduleRoot)
	if len(base) > 1 && base[0] == 'v' {
		if major, err := strconv.Atoi(base[1:]); err == nil && major >= 2 {
			return major
		}
	}
	return 1
}
