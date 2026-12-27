package main

import (
	"bufio"
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/gitcmd"
	"github.com/spock2300/vmake/pkg/api"
)

type gitTagOptions struct {
	minor  bool
	major  bool
	noPush bool
	msg    string
}

func (app *cliApp) newGitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "git",
		Short: "Git version management commands",
	}
	cmd.AddCommand(app.newGitTagCmd())
	return cmd
}

func (app *cliApp) newGitTagCmd() *cobra.Command {
	var opts gitTagOptions
	cmd := &cobra.Command{
		Use:   "tag [version]",
		Short: "Create version tag, update latest, and push",
		Long: `Create a new version tag, move the 'latest' tag to point to it, and push to remote.

Examples:
  vmake git tag              Bump patch version (v1.0.0 -> v1.0.1)
  vmake git tag --minor      Bump minor version (v1.0.0 -> v1.1.0)
  vmake git tag --major      Bump major version (v1.0.0 -> v2.0.0)
  vmake git tag v1.2.3       Create specific version
  vmake git tag --no-push    Create tags without pushing`,
		Args: cobra.MaximumNArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			app.runGitTag(args, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.minor, "minor", false, "bump minor version")
	cmd.Flags().BoolVar(&opts.major, "major", false, "bump major version")
	cmd.Flags().BoolVar(&opts.noPush, "no-push", false, "create tags without pushing")
	cmd.Flags().StringVarP(&opts.msg, "message", "m", "", "custom tag message")
	return cmd
}

func (app *cliApp) runGitTag(args []string, opts gitTagOptions) {
	dir := ""
	if app.projectOverride != "" {
		dir = app.findProjectDir()
	}
	fatalErr(checkStagedChanges(dir))

	var newVersion string
	if len(args) > 0 {
		var err error
		newVersion, err = normalizeVersion(args[0])
		fatalErr(err)
	} else {
		latestTag, err := getLatestTag(dir)
		fatalErr(err)
		newVersion, err = bumpVersion(latestTag, opts.major, opts.minor)
		fatalErr(err)
	}
	fatalErr(validateTagVersion(dir, newVersion))

	msg := cmp.Or(opts.msg, fmt.Sprintf("Release %s", newVersion))

	commit, err := iexec.RunInDir("git", dir, gitcmd.Args("rev-parse", "--short", "HEAD")...)
	fatalErr(err)

	pushInfo := "no (local only)"
	if !opts.noPush {
		remote, err := getRemoteName(dir)
		if err == nil {
			pushInfo = fmt.Sprintf("yes (%s)", remote)
		} else {
			pushInfo = "yes (no remote found)"
		}
	}

	app.printf("  Version:   %s\n", newVersion)
	app.printf("  Message:   %s\n", msg)
	app.printf("  Commit:    %s\n", strings.TrimSpace(string(commit)))
	app.printf("  Push:      %s\n", pushInfo)

	if !app.yesFlag {
		app.printf("Confirm? [y/N]: ")
		reader := bufio.NewReader(os.Stdin)
		answer, err := reader.ReadString('\n')
		if err != nil {
			fatalErr(fmt.Errorf("failed to read input: %w", err))
		}
		answer = strings.TrimSpace(strings.ToLower(answer))
		if answer != "y" && answer != "yes" {
			app.printf("Aborted.\n")
			return
		}
	}

	app.printf("Creating tag %s...\n", newVersion)

	fatalErr(iexec.RunToStdout(dir, "git", gitcmd.Args("tag", "-a", newVersion, "-m", msg)...))
	app.printf("  Created tag: %s\n", newVersion)

	fatalErr(iexec.RunToStdout(dir, "git", gitcmd.Args("tag", "-f", "latest")...))
	app.printf("  Updated tag: latest -> %s\n", newVersion)

	if !opts.noPush {
		fatalErr(pushTags(dir, newVersion))
		app.printf("  Pushed to remote\n")
	}

	app.printf("Done!\n")
}

var strictVersionRe = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

func checkStagedChanges(dir string) error {
	if _, err := iexec.RunInDir("git", dir, gitcmd.Args("diff", "--cached", "--quiet")...); err != nil {
		return fmt.Errorf("staging area has uncommitted changes, please commit first")
	}
	return nil
}

func getLatestTag(dir string) (string, error) {
	output, err := iexec.RunInDir("git", dir, gitcmd.Args("tag", "--sort=-v:refname")...)
	if err != nil {
		return "", fmt.Errorf("failed to list tags: %w", err)
	}
	for line := range strings.SplitSeq(string(output), "\n") {
		line = strings.TrimSpace(line)
		if strictVersionRe.MatchString(line) {
			return line, nil
		}
	}
	return "v0.0.0", nil
}

func normalizeVersion(s string) (string, error) {
	v := s
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	if !strictVersionRe.MatchString(v) {
		return "", fmt.Errorf("invalid version format '%s', expected vX.Y.Z", s)
	}
	return v, nil
}

func validateTagVersion(dir, version string) error {
	if !strictVersionRe.MatchString(version) {
		return fmt.Errorf("invalid version format '%s', expected vX.Y.Z", version)
	}
	pv, ok := api.ParseVersion(version)
	if !ok {
		return fmt.Errorf("invalid version format '%s', expected vX.Y.Z", version)
	}
	if modPath, hasGoMod, err := readTargetGoModulePath(dir); err != nil {
		return err
	} else if hasGoMod && !goModuleMajorCompatible(modPath, pv.Major) {
		return fmt.Errorf("version %s does not match go.mod module path %s (major %d); Go modules require a /vN module path for major >= 2", version, modPath, goModuleMajor(modPath))
	}
	return nil
}

func readTargetGoModulePath(dir string) (string, bool, error) {
	goMod := "go.mod"
	if dir != "" {
		goMod = filepath.Join(dir, "go.mod")
	}
	data, err := os.ReadFile(goMod)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("read %s: %w", goMod, err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "module"); ok && (len(rest) == 0 || rest[0] == ' ' || rest[0] == '\t') {
			modPath, _, _ := strings.Cut(strings.TrimSpace(rest), "//")
			modPath = strings.Trim(strings.TrimSpace(modPath), `"`)
			if modPath != "" {
				return modPath, true, nil
			}
		}
	}
	return "", false, nil
}

func bumpVersion(tag string, major, minor bool) (string, error) {
	tag = strings.TrimPrefix(tag, "v")
	if tag == "0.0.0" {
		return "v0.0.1", nil
	}

	parts := strings.Split(tag, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("invalid version format: %s", tag)
	}

	majorNum, _ := strconv.Atoi(parts[0])
	minorNum, _ := strconv.Atoi(parts[1])
	patchNum, _ := strconv.Atoi(parts[2])

	if major {
		majorNum++
		minorNum = 0
		patchNum = 0
	} else if minor {
		minorNum++
		patchNum = 0
	} else {
		patchNum++
	}

	return fmt.Sprintf("v%d.%d.%d", majorNum, minorNum, patchNum), nil
}

func pushTags(dir, version string) error {
	remote, err := getRemoteName(dir)
	if err != nil {
		return err
	}
	if err := iexec.RunToStdout(dir, "git", gitcmd.Args("push", "--atomic", remote, "HEAD", version)...); err != nil {
		return err
	}
	return iexec.RunToStdout(dir, "git", gitcmd.Args("push", "--force", remote, "latest")...)
}

func getRemoteName(dir string) (string, error) {
	output, err := iexec.RunInDir("git", dir, gitcmd.Args("remote")...)
	if err != nil {
		return "", fmt.Errorf("failed to get remote: %w", err)
	}
	remotes := strings.Fields(string(output))
	if slices.Contains(remotes, "origin") {
		return "origin", nil
	}
	if len(remotes) > 0 {
		return remotes[0], nil
	}
	return "", fmt.Errorf("no git remote found")
}
