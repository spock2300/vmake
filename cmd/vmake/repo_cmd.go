package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/repo"
)

var (
	repoAddNative    bool
	repoTrustURLFlag string
)

func (app *cliApp) newRepoCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "repo",
		Short: "Manage package repositories",
		Long:  `Manage package repositories that contain package definitions.`,
	}
	cmd.AddCommand(
		app.newRepoAddCmd(),
		app.newRepoRemoveCmd(),
		app.newRepoListCmd(),
		app.newRepoUpdateCmd(),
		app.newRepoTrustCmd(),
		app.newRepoUntrustCmd(),
	)
	return cmd
}

func (app *cliApp) newRepoAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <name> <git-url-or-template>",
		Short: "Add a package repository",
		Long: `Add a package repository.
  Registry repo: vmake repo add official https://github.com/user/vmake-packages
  Native repo:   vmake repo add --native myorg https://git.example.com/{name}.git`,
		Args: cobra.ExactArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			name, url := args[0], args[1]
			mgr := repo.NewRepoManager(getReposDir())
			if repoAddNative {
				fatalErr(mgr.AddNative(name, url))
				app.printf("Added native repository '%s' with URL template '%s'\n", name, repo.RedactURL(url))
			} else {
				fatalErr(mgr.Add(name, url))
				app.printf("Added repository '%s' from %s\n", name, repo.RedactURL(url))
			}
			if app.confirmTrust(fmt.Sprintf("The repository %q provides build.go scripts that vmake will execute (full system access). Trusting it also trusts all future updates.", name)) {
				if err := app.addTrustedRepo(name); err != nil {
					vlog.Error("record trust for repository %s: %v", name, err)
				}
			} else {
				app.printf("Repository '%s' is untrusted; run 'vmake repo trust %s' after reviewing it.\n", name, name)
			}
		},
	}
	cmd.Flags().BoolVarP(&repoAddNative, "native", "n", false, "add a native repository (URL template with {name} placeholder)")
	return cmd
}

func (app *cliApp) newRepoTrustCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "trust <name>",
		Short: "Trust a repository and its future updates",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			if !cmd.Flags().Changed("url") {
				fatalErr(app.addTrustedRepo(args[0]))
				return
			}
			if strings.TrimSpace(repoTrustURLFlag) == "" {
				fatalErr(fmt.Errorf("--url requires a non-empty repository origin URL or native URL template"))
			}
			fatalErr(app.addTrustedRepoWithURL(args[0], repoTrustURLFlag))
		},
	}
	cmd.Flags().StringVar(&repoTrustURLFlag, "url", "", "URL or native URL template for a repository declared in vmake.json")
	cmd.ValidArgsFunction = completeRepoName
	return cmd
}

func withLockedRepo(mgr *repo.RepoManager, name string, fn func() error) error {
	lock, err := mgr.Lock(name, true)
	if err != nil {
		return err
	}
	defer lock.Release()
	return fn()
}

func (app *cliApp) newRepoUntrustCmd() *cobra.Command {
	cmd := app.newActionCmd("untrust <name>", "Revoke trust for a repository", "Untrusted", "repository", func(name string) error {
		return withLockedRepo(repo.NewRepoManager(getReposDir()), name, func() error { return removeTrustedRepo(name) })
	})
	cmd.ValidArgsFunction = completeRepoName
	return cmd
}

func (app *cliApp) newRepoRemoveCmd() *cobra.Command {
	cmd := app.newActionCmd("remove <name>", "Remove a package repository", "Removed", "repository", func(name string) error {
		mgr := repo.NewRepoManager(getReposDir())
		return withLockedRepo(mgr, name, func() error {
			if err := mgr.Remove(name); err != nil {
				return err
			}
			revokeRepoTrustBestEffort(name)
			return nil
		})
	})
	cmd.ValidArgsFunction = completeRepoName
	return cmd
}

func (app *cliApp) newRepoListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all package repositories",
		Run: func(cmd *cobra.Command, args []string) {
			infos := repo.NewRepoManager(getReposDir()).ListInfo()
			if len(infos) == 0 {
				app.println("No repositories found")
				return
			}

			app.println("Repositories:")
			mgr := repo.NewRepoManager(getReposDir())
			for _, info := range infos {
				if info.Native {
					app.printf("  %s (native)\n", info.Name)
					continue
				}
				count, err := mgr.ListPackages(info.Name)
				if err != nil {
					app.printf("  %s (registry)\n", info.Name)
					continue
				}
				app.printf("  %s (registry, %d packages)\n", info.Name, len(count))
			}
		},
	}
}

func (app *cliApp) newRepoUpdateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update <name>",
		Short: "Update a package repository",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			name := args[0]
			mgr := repo.NewRepoManager(getReposDir())
			fatalErr(withLockedRepo(mgr, name, func() error { return mgr.UpdateLocked(name) }))
			app.printf("Updated repository '%s'\n", name)
			app.println(trustKeptNotice)
		},
	}
	cmd.ValidArgsFunction = completeRepoName
	return cmd
}
