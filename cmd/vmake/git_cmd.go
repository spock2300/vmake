package main

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/gitcmd"
	"github.com/spock2300/vmake/pkg/api"
)

var (
	gitTagMinor  bool
	gitTagMajor  bool
	gitTagNoPush bool
	gitTagMsg    string
)

func (app *cliApp) newGitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "git",
		Short: "Git version management commands",
	}
	cmd.AddCommand(app.newGitTagCmd())
	return cmd
}

func (app *cliApp) newGitTagCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tag [version]",
		Short: "Create version tag, update latest, and push",
		Long: `Create a new version tag, move the 'latest' tag to point to it, and push to remote.

Examples:
  vmake git tag              Bump patch version (v1.0.0 -> v1.0.1)
  vmake git tag --minor      Bump minor version (v1.0.0 -> v1.1.0)
  vmake git tag --major      Bump major version (requires a /vN module path)
  vmake git tag v1.2.3       Create specific version
  vmake git tag --no-push    Create tags without pushing`,
		Args: cobra.MaximumNArgs(1),
		Run:  app.runGitTag,
	}
	cmd.Flags().BoolVar(&gitTagMinor, "minor", false, "bump minor version")
	cmd.Flags().BoolVar(&gitTagMajor, "major", false, "bump major version")
	cmd.Flags().BoolVar(&gitTagNoPush, "no-push", false, "create tags without pushing")
	cmd.Flags().StringVarP(&gitTagMsg, "message", "m", "", "custom tag message")
	return cmd
}

func (app *cliApp) runGitTag(cmd *cobra.Command, args []string) {
	dir := ""
	if projectOverride != "" {
		dir = findProjectDir()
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
		newVersion, err = bumpVersion(latestTag, gitTagMajor, gitTagMinor)
		fatalErr(err)
	}
	fatalErr(validateTagVersion(newVersion))

	msg := gitTagMsg
	if msg == "" {
		msg = fmt.Sprintf("Release %s", newVersion)
	}

	commit, err := iexec.RunInDir("git", dir, gitcmd.Args("rev-parse", "--short", "HEAD")...)
	fatalErr(err)

	pushInfo := "no (local only)"
	if !gitTagNoPush {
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

	fatalErr(createAnnotatedTag(dir, newVersion, msg))
	app.printf("  Created tag: %s\n", newVersion)

	fatalErr(updateLatestTag(dir))
	app.printf("  Updated tag: latest -> %s\n", newVersion)

	if !gitTagNoPush {
		fatalErr(pushTags(dir, newVersion))
		app.printf("  Pushed to remote\n")
	}

	app.printf("Done!\n")
}

func checkStagedChanges(dir string) error {
	_, err := iexec.RunInDir("git", dir, gitcmd.Args("diff", "--cached", "--quiet")...)
	if err != nil {
		return fmt.Errorf("staging area has uncommitted changes, please commit first")
	}
	return nil
}

func getLatestTag(dir string) (string, error) {
	output, err := iexec.RunInDir("git", dir, gitcmd.Args("tag", "--sort=-v:refname")...)
	if err != nil {
		return "", fmt.Errorf("failed to list tags: %w", err)
	}

	lines := strings.Split(string(output), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || line == "latest" {
			continue
		}
		if isValidVersion(line) {
			return line, nil
		}
	}

	return "v0.0.0", nil
}

func isValidVersion(s string) bool {
	matched, _ := regexp.MatchString(`^v\d+\.\d+\.\d+$`, s)
	return matched
}

func normalizeVersion(s string) (string, error) {
	matched, _ := regexp.MatchString(`^v?\d+\.\d+\.\d+$`, s)
	if !matched {
		return "", fmt.Errorf("invalid version format '%s', expected vX.Y.Z", s)
	}
	if !strings.HasPrefix(s, "v") {
		s = "v" + s
	}
	return s, nil
}

func validateTagVersion(version string) error {
	pv, ok := api.ParseVersion(version)
	if !ok {
		return fmt.Errorf("invalid version format '%s', expected vX.Y.Z", version)
	}
	if !versionMajorCompatible(pv.Major) {
		return fmt.Errorf("version %s does not match module path %s (major %d); major releases require a /vN module path", version, moduleRoot, moduleMajor())
	}
	return nil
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

func createAnnotatedTag(dir, version, msg string) error {
	return iexec.RunToStdout(dir, "git", gitcmd.Args("tag", "-a", version, "-m", msg)...)
}

func updateLatestTag(dir string) error {
	return iexec.RunToStdout(dir, "git", gitcmd.Args("tag", "-f", "latest")...)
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
	for _, r := range remotes {
		if r == "origin" {
			return "origin", nil
		}
	}

	if len(remotes) > 0 {
		return remotes[0], nil
	}

	return "", fmt.Errorf("no git remote found")
}
