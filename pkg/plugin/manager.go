package plugin

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/flock"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/gitboundary"
	"github.com/spock2300/vmake/internal/gitstore"
	"github.com/spock2300/vmake/internal/urlredact"
)

type Manager struct {
	*gitstore.Store
}

func NewManager(vmakeDir string) *Manager {
	return &Manager{
		Store: gitstore.New(filepath.Join(vmakeDir, "extensions")),
	}
}

type ExtensionRepo struct {
	Name string
	Path string
	URL  string
}

func (m *Manager) AddRepo(name, gitURL string) error {
	lock, err := m.LockRepo(name, true)
	if err != nil {
		return err
	}
	defer lock.Release()
	return m.Store.Add(name, gitURL, cloneExtensionRepo)
}

func cloneExtensionRepo(gitURL, dir string) error {
	_, err := gitboundary.Run([]string{"clone", gitURL, dir}, iexec.RunOptions{
		Env: map[string]string{"GIT_LFS_SKIP_SMUDGE": "1"}, Timeout: 5 * time.Minute, Quiet: true,
	})
	if err != nil {
		fs.RemoveIfExists(dir)
		return fmt.Errorf("git clone %s -> %s: %w", urlredact.RedactURL(gitURL), dir, urlredact.RedactError(err, gitURL))
	}
	return nil
}

// LockRepo acquires a repository-scoped lock. Extension loading holds a shared
// lock from the trust check through plugin loading; update/trust acquire the
// exclusive lock so the trusted worktree cannot change underneath the loader.
func (m *Manager) LockRepo(name string, exclusive bool) (*flock.FileLock, error) {
	if exclusive {
		return m.Store.Lock("ext", name, flock.Acquire)
	}
	return m.Store.Lock("ext", name, flock.AcquireShared)
}

func (m *Manager) LockExisting(name string) (*flock.FileLock, error) {
	return m.Store.Lock("ext", name, flock.AcquireSharedExisting)
}

func (m *Manager) UpdateRepo(name string) error {
	lock, err := m.LockRepo(name, true)
	if err != nil {
		return err
	}
	defer lock.Release()
	return m.UpdateRepoLocked(name)
}

// UpdateRepoLocked updates an extension repository while the caller holds its
// exclusive LockRepo lock.
func (m *Manager) UpdateRepoLocked(name string) error {
	repoPath := m.Path(name)
	if !m.Exists(name) {
		return fmt.Errorf("extension repo '%s' not found", name)
	}
	root, err := gitboundary.RequireRoot(context.Background(), repoPath)
	if err != nil {
		return err
	}
	_, err = gitboundary.Run([]string{"pull", "--ff-only"}, iexec.RunOptions{
		Dir: root, Env: map[string]string{"GIT_LFS_SKIP_SMUDGE": "1"}, Timeout: 2 * time.Minute, Quiet: true,
	})
	if err != nil {
		return fmt.Errorf("git pull in %s: %w", repoPath, err)
	}
	return nil
}

func (m *Manager) RemoveRepo(name string) error {
	return m.Store.Remove(name)
}

func (m *Manager) ListRepos() []ExtensionRepo {
	var repos []ExtensionRepo

	names, err := fs.ListDirs(m.BaseDir())
	if err != nil {
		return repos
	}

	for _, name := range names {
		if err := gitstore.ValidateName(name); err != nil {
			continue
		}
		repoPath := filepath.Join(m.BaseDir(), name)
		url := m.getRepoURL(repoPath)
		repos = append(repos, ExtensionRepo{
			Name: name,
			Path: repoPath,
			URL:  url,
		})
	}

	return repos
}

func (m *Manager) getRepoURL(repoPath string) string {
	url, _ := gitboundary.Origin(repoPath)
	return url
}

// OriginURL returns the configured origin URL for an extension repository.
// A missing origin and an unreadable repository are distinct errors; callers
// must not fall back to name-only trust when no URL can be read.
func (m *Manager) OriginURL(name string) (string, error) {
	if !m.Exists(name) {
		return "", fmt.Errorf("extension repository %q not found", name)
	}
	url, err := gitboundary.Origin(m.Path(name))
	if err != nil {
		return "", fmt.Errorf("read origin URL for extension repository %q: %w; the extension is not trusted; fix its origin remote or re-add it with 'vmake ext add %s <git-url>' and run 'vmake ext trust %s'", name, err, name, name)
	}
	if strings.TrimSpace(url) == "" {
		return "", fmt.Errorf("extension repository %q has no origin URL and is not trusted; fix its origin remote or re-add it with 'vmake ext add %s <git-url>' and run 'vmake ext trust %s'", name, name, name)
	}
	return url, nil
}

// URL returns the configured origin URL for an extension repository, or an
// empty string when it is unavailable.
func (m *Manager) URL(name string) string {
	url, _ := m.OriginURL(name)
	return url
}

// Commit returns the current HEAD of an extension repository.
func (m *Manager) Commit(name string) (string, error) {
	if !m.Exists(name) {
		return "", fmt.Errorf("extension repo '%s' not found", name)
	}
	root, err := gitboundary.RequireRoot(context.Background(), m.Path(name))
	if err != nil {
		return "", err
	}
	output, err := gitboundary.Run([]string{"rev-parse", "HEAD"}, iexec.RunOptions{Dir: root, Quiet: true})
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD in %s: %w", m.Path(name), err)
	}
	commit := iexec.TrimOutput(output)
	if commit == "" {
		return "", fmt.Errorf("extension repo '%s' has no HEAD", name)
	}
	return commit, nil
}

type DiscoveredPlugin struct {
	RepoName   string
	PluginName string
	PluginDir  string
	Info       *Info
}

func (m *Manager) DiscoverPlugins() ([]DiscoveredPlugin, error) {
	var plugins []DiscoveredPlugin
	var failures []error

	for _, r := range m.ListRepos() {
		found, err := r.DiscoverPlugins()
		plugins = append(plugins, found...)
		if err != nil {
			failures = append(failures, err)
		}
	}
	return plugins, errors.Join(failures...)
}

func (r ExtensionRepo) DiscoverPlugins() ([]DiscoveredPlugin, error) {
	names, err := fs.ListDirs(r.Path)
	if err != nil {
		return nil, err
	}
	var plugins []DiscoveredPlugin
	var failures []error
	for _, name := range names {
		pluginDir := filepath.Join(r.Path, name)
		if !PluginInfoExists(pluginDir) {
			continue
		}
		info, err := LoadPluginInfo(pluginDir)
		if err != nil {
			failures = append(failures, fmt.Errorf("plugin %s: %w", pluginDir, err))
			continue
		}
		if info.Enabled {
			plugins = append(plugins, DiscoveredPlugin{
				RepoName:   r.Name,
				PluginName: info.Name,
				PluginDir:  pluginDir,
				Info:       info,
			})
		}
	}

	return plugins, errors.Join(failures...)
}
