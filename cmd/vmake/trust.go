package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/spock2300/vmake/internal/gitstore"
	"github.com/spock2300/vmake/internal/truststore"
	"github.com/spock2300/vmake/pkg/buildscript"
	vlog "github.com/spock2300/vmake/pkg/log"
	"github.com/spock2300/vmake/pkg/plugin"
	"github.com/spock2300/vmake/pkg/repo"
)

const (
	trustKindRepo      = "repo"
	trustKindExtension = "extension"
	trustKeptNotice    = "Repository trust is kept across updates; updated code runs without another review."
)

var errRepoOriginUnavailable = errors.New("repository origin URL unavailable")

var (
	trustAllWarnMu sync.Mutex
	trustAllWarned bool
)

func trustStorePath() string {
	return filepath.Join(vmakeDir, "trust.json")
}

func openTrustStore() (*truststore.Store, error) {
	return truststore.Open(trustStorePath())
}

func resetTrustAllWarning() {
	trustAllWarnMu.Lock()
	trustAllWarned = false
	trustAllWarnMu.Unlock()
}

func trustAllBypass() (bool, error) {
	if os.Getenv("VMAKE_TRUST_ALL") != "1" {
		return false, nil
	}
	if err := validateIsolatedVmakeHome(); err != nil {
		return false, fmt.Errorf("VMAKE_TRUST_ALL=1 refused: %w; repository trust is only bypassed with an isolated VMAKE_HOME (test/CI only)", err)
	}
	warnTrustAllOnce()
	return true, nil
}

func validateIsolatedVmakeHome() error {
	raw := os.Getenv("VMAKE_HOME")
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("VMAKE_HOME is not set")
	}
	if !filepath.IsAbs(raw) {
		return fmt.Errorf("VMAKE_HOME %q must be an absolute path", raw)
	}
	candidate := filepath.Clean(raw)
	defaultDir := filepath.Clean(defaultVmakeHomeDir())
	if samePath(candidate, defaultDir) {
		return fmt.Errorf("VMAKE_HOME must not be the default storage root %s", defaultDir)
	}
	info, err := os.Stat(candidate)
	if err != nil {
		return fmt.Errorf("VMAKE_HOME %q does not exist: %w", candidate, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("VMAKE_HOME %q is not a directory", candidate)
	}
	if resolved, err := filepath.EvalSymlinks(candidate); err == nil && samePath(resolved, defaultDir) {
		return fmt.Errorf("VMAKE_HOME must not resolve to the default storage root %s", defaultDir)
	}
	if defaultInfo, err := os.Stat(defaultDir); err == nil && os.SameFile(info, defaultInfo) {
		return fmt.Errorf("VMAKE_HOME must not be the default storage root %s", defaultDir)
	}
	return nil
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func warnTrustAllOnce() {
	trustAllWarnMu.Lock()
	if trustAllWarned {
		trustAllWarnMu.Unlock()
		return
	}
	trustAllWarned = true
	trustAllWarnMu.Unlock()
	vlog.Error("WARNING: VMAKE_TRUST_ALL=1 bypasses repository trust; test/CI only (isolated VMAKE_HOME=%s)", os.Getenv("VMAKE_HOME"))
}

func repoTrustURL(name string) (string, error) {
	mgr := repo.NewRepoManager(getReposDir())
	if !mgr.Exists(name) {
		return "", fmt.Errorf("%w: repository %q not found; pass --url <origin-url> or add the repository first", errRepoOriginUnavailable, name)
	}
	if mgr.IsNative(name) {
		url, err := mgr.GetNativeURL(name)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(url) == "" {
			return "", fmt.Errorf("%w: native repository %q has no URL template; pass --url <template>", errRepoOriginUnavailable, name)
		}
		return url, nil
	}
	url, err := mgr.URL(name)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(url) == "" {
		return "", fmt.Errorf("%w: repository %q has no origin URL; pass --url <origin-url> or fix its origin remote", errRepoOriginUnavailable, name)
	}
	return url, nil
}

func (app *cliApp) remoteScriptTrustChecker(src buildscript.Source) error {
	return app.checkScriptTrust(src, false)
}

func verifyTrust(kind, name, url string, readOnly bool) (bool, *truststore.Store, error) {
	if strings.TrimSpace(url) == "" {
		return false, nil, fmt.Errorf("trust URL is required for %s %q", kind, name)
	}
	if readOnly {
		trusted, err := truststore.VerifyExisting(trustStorePath(), kind, name, url)
		return trusted, nil, err
	}
	store, err := openTrustStore()
	if err != nil {
		return false, nil, err
	}
	trusted, err := store.Verify(kind, name, url)
	return trusted, store, err
}

func revokeTrust(kind, name string) error {
	if err := gitstore.ValidateName(name); err != nil {
		return err
	}
	store, err := openTrustStore()
	if err != nil {
		return err
	}
	return store.Revoke(kind, name)
}

func (app *cliApp) checkScriptTrust(src buildscript.Source, readOnly bool) error {
	bypass, err := trustAllBypass()
	if err != nil {
		return err
	}
	if bypass {
		return nil
	}
	repoURL, err := repoTrustURL(src.Repo)
	if err != nil {
		if src.RepoURL != "" && errors.Is(err, errRepoOriginUnavailable) {
			repoURL = src.RepoURL
		} else {
			return err
		}
	}
	if strings.TrimSpace(repoURL) == "" {
		return fmt.Errorf("cannot determine origin URL for repository %q; run 'vmake repo trust %s --url <origin-url>' after reviewing the repository", src.Repo, src.Repo)
	}
	trusted, store, err := verifyTrust(trustKindRepo, src.Repo, repoURL, readOnly)
	if err != nil {
		return err
	}
	if trusted {
		return nil
	}
	displayURL := repo.RedactURL(repoURL)
	subject := fmt.Sprintf("The repository %q (%s) provides build.go scripts that vmake will execute (full system access). Trusting it also trusts all future updates.", src.Repo, displayURL)
	if readOnly || !app.confirmTrust(subject) {
		hintURL := displayURL
		if hintURL != repoURL {
			hintURL = "<origin-url>"
		}
		return fmt.Errorf("its build.go scripts are not trusted; run 'vmake repo trust %s --url %q' after reviewing the repository", src.Repo, hintURL)
	}
	return store.Trust(trustKindRepo, src.Repo, repoURL)
}

func (app *cliApp) confirmTrust(subject string) bool {
	if bypass, err := trustAllBypass(); err == nil && bypass {
		return true
	}
	if app.yesFlag {
		return true
	}
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	app.println()
	app.println(subject)
	app.print("Trust? [y/N]: ")
	var answer string
	fmt.Fscanln(bufio.NewReader(os.Stdin), &answer)
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

func repoScriptTrusted(name string) (bool, error) {
	bypass, err := trustAllBypass()
	if err != nil {
		return false, err
	}
	if bypass {
		return true, nil
	}
	repoURL, err := repoTrustURL(name)
	if err != nil {
		return false, err
	}
	trusted, _, err := verifyTrust(trustKindRepo, name, repoURL, false)
	return trusted, err
}

func (app *cliApp) addTrustedRepo(name string) error {
	if err := gitstore.ValidateName(name); err != nil {
		return err
	}
	mgr := repo.NewRepoManager(getReposDir())
	lock, err := mgr.Lock(name, true)
	if err != nil {
		return err
	}
	defer lock.Release()
	if !mgr.Exists(name) {
		return fmt.Errorf("repository %q not found (pass --url <url-template> to trust a repository declared in vmake.json)", name)
	}
	repoURL, err := repoTrustURL(name)
	if err != nil {
		return err
	}
	return app.trustRepoURL(name, repoURL)
}

func (app *cliApp) addTrustedRepoWithURL(name, explicitURL string) error {
	if err := gitstore.ValidateName(name); err != nil {
		return err
	}
	explicitURL = strings.TrimSpace(explicitURL)
	if explicitURL == "" {
		return fmt.Errorf("explicit repository trust URL is empty; pass --url <origin-url>")
	}
	return app.trustRepoURL(name, explicitURL)
}

func (app *cliApp) trustRepoURL(name, repoURL string) error {
	if strings.TrimSpace(repoURL) == "" {
		return fmt.Errorf("repository %q has no origin URL; pass --url <origin-url>", name)
	}
	store, err := openTrustStore()
	if err != nil {
		return err
	}
	if err := store.Trust(trustKindRepo, name, repoURL); err != nil {
		return err
	}
	if !vlog.IsQuiet() {
		app.printf("Trusted repository '%s' (recorded in %s)\n", name, trustStorePath())
	}
	return nil
}

func removeTrustedRepo(name string) error {
	return revokeTrust(trustKindRepo, name)
}

func revokeRepoTrustBestEffort(name string) {
	if err := removeTrustedRepo(name); err != nil {
		vlog.Error("reset trust for repository %s: %v", name, err)
	}
}

func extensionTrusted(name string) (bool, error) {
	return verifyExtension(name, false)
}

func verifyExtension(name string, readOnly bool) (bool, error) {
	bypass, err := trustAllBypass()
	if err != nil {
		return false, err
	}
	if bypass {
		return true, nil
	}
	mgr := plugin.NewManager(vmakeDir)
	if !mgr.Exists(name) {
		return false, nil
	}
	origin, err := mgr.OriginURL(name)
	if err != nil {
		return false, err
	}
	trusted, _, err := verifyTrust(trustKindExtension, name, origin, readOnly)
	return trusted, err
}

func (app *cliApp) trustExtension(name string) error {
	mgr := plugin.NewManager(vmakeDir)
	return withLockedExtRepo(mgr, name, func() error {
		if !mgr.Exists(name) {
			return fmt.Errorf("extension repository %q not found", name)
		}
		origin, err := mgr.OriginURL(name)
		if err != nil {
			return err
		}
		store, err := openTrustStore()
		if err != nil {
			return err
		}
		if err := store.Trust(trustKindExtension, name, origin); err != nil {
			return err
		}
		if !vlog.IsQuiet() {
			app.printf("Trusted extension '%s' (recorded in %s)\n", name, trustStorePath())
		}
		return nil
	})
}

func revokeExtension(name string) error {
	return revokeTrust(trustKindExtension, name)
}
