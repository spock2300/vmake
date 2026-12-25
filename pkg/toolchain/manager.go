package toolchain

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
)

type OnMissingToolchain func(name string) (*Toolchain, error)

type ToolchainSource struct {
	Kind string
	Repo string
	Path string
}

const (
	InstallationInstalled     = "installed"
	InstallationRequired      = "required"
	InstallationIndeterminate = "indeterminate"
)

type InstallationReadiness struct {
	State  string
	Method string
	Reason string
}

type Manager struct {
	builtin          *Toolchain
	extensions       map[string]*Toolchain
	onMissing        map[string]OnMissingToolchain
	sources          map[string]string
	sourceInfo       map[string]ToolchainSource
	installMethods   map[string]string
	installDirs      map[string]string
	definitionErrors map[string]*DefinitionError
	globalCFlags     []string
	globalCxxFlags   []string
	globalLdFlags    []string
	globalLinks      []string
	mu               sync.RWMutex
}

var defaultManager *Manager
var managerOnce sync.Once

func BindNewManager() *Manager {
	return &Manager{
		builtin:    GetBuiltinHost(),
		extensions: make(map[string]*Toolchain),
		onMissing:  make(map[string]OnMissingToolchain),
	}
}

func GetManager() *Manager {
	managerOnce.Do(func() {
		defaultManager = BindNewManager()
	})
	return defaultManager
}

func (m *Manager) SelectToolchain(name string) (*Toolchain, error) {
	if err := m.toolchainError(name); err != nil {
		return nil, err
	}
	if name == "" || name == "host" {
		return validatedToolchain(m.builtin)
	}

	m.mu.RLock()
	tc, ok := m.extensions[name]
	m.mu.RUnlock()

	if ok && tc.InstallPath != "" {
		return validatedToolchain(tc)
	}

	m.mu.RLock()
	onMissing, hasHandler := m.onMissing[name]
	m.mu.RUnlock()

	if hasHandler {
		tc, err := onMissing(name)
		if err != nil {
			return nil, err
		}
		if _, err := validatedToolchain(tc); err != nil {
			return nil, err
		}
		m.mu.Lock()
		m.extensions[name] = tc
		m.mu.Unlock()
		return tc, nil
	}

	if ok {
		return validatedToolchain(tc)
	}

	return nil, m.toolchainNotFound(name)
}

func (m *Manager) GetToolchain(name string) (*Toolchain, error) {
	if err := m.toolchainError(name); err != nil {
		return nil, err
	}
	if name == "" || name == "host" {
		return m.builtin, nil
	}

	m.mu.RLock()
	tc, ok := m.extensions[name]
	m.mu.RUnlock()

	if !ok {
		return nil, m.toolchainNotFound(name)
	}

	return tc, nil
}

func BindToolchainSource(m *Manager, name string) ToolchainSource {
	if m == nil {
		m = GetManager()
	}
	name = cmp.Or(name, "host")
	if name == "host" {
		return ToolchainSource{Kind: "builtin"}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if info, ok := m.sourceInfo[name]; ok && info.Kind != "" {
		return info
	}
	if _, ok := m.extensions[name]; ok {
		return ToolchainSource{Kind: "plugin"}
	}
	if _, ok := m.onMissing[name]; ok {
		return ToolchainSource{Kind: "plugin"}
	}
	return ToolchainSource{Kind: "unknown"}
}

func (m *Manager) setInstallMethod(name, method string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.installMethods == nil {
		m.installMethods = make(map[string]string)
	}
	m.installMethods[name] = method
}

func (m *Manager) setInstallDir(name, dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.installDirs == nil {
		m.installDirs = make(map[string]string)
	}
	m.installDirs[name] = dir
}

// ToolchainReadinessView returns a read-only snapshot for readiness checks.
// For static manifest toolchains the exact host version installation directory
// is re-statted on every call so a long-lived process (such as --batch) sees
// directories created or removed between requests. The registry itself is not
// mutated: the returned Toolchain is a copy with InstallPath refreshed. It
// never runs an installation handler, reads an archive, or contacts the
// network.
func BindToolchainReadinessView(m *Manager, name string) (*Toolchain, InstallationReadiness, bool) {
	if m == nil {
		m = GetManager()
	}
	name = cmp.Or(name, "host")
	if name == "host" {
		m.mu.RLock()
		tc := m.builtin
		m.mu.RUnlock()
		return tc, InstallationReadiness{}, false
	}
	m.mu.RLock()
	method, hasMetadata := m.installMethods[name]
	installDir := m.installDirs[name]
	tc := m.extensions[name]
	_, hasHandler := m.onMissing[name]
	m.mu.RUnlock()
	if !hasMetadata && !hasHandler {
		if tc == nil {
			return nil, InstallationReadiness{}, false
		}
		return tc, InstallationReadiness{}, false
	}
	staticDir := hasMetadata && installDir != ""
	installed := false
	if staticDir {
		if info, err := os.Stat(installDir); err == nil && info.IsDir() {
			installed = true
		}
	} else if tc != nil && tc.InstallPath != "" {
		installed = true
	}
	var readiness InstallationReadiness
	switch {
	case installed:
		readiness = InstallationReadiness{State: InstallationInstalled, Method: method}
	case !hasMetadata:
		readiness = InstallationReadiness{
			State:  InstallationIndeterminate,
			Reason: "installation handler is registered dynamically; static metadata is unavailable",
		}
	default:
		readiness = InstallationReadiness{
			State:  InstallationRequired,
			Method: method,
			Reason: "host installation directory is absent; build would install before resolving tools",
		}
	}
	var copyTC *Toolchain
	if tc != nil {
		copy := *tc
		if staticDir {
			if installed {
				copy.InstallPath = installDir
			} else {
				copy.InstallPath = ""
			}
		}
		copyTC = &copy
	}
	return copyTC, readiness, true
}

// ToolchainInstallation reports static installation state from registered
// manifest metadata and the exact installation directory only. The directory
// existence is re-statted per call (request-scoped freshness). It never runs
// an installation handler, reads an archive, or contacts the network.
func BindToolchainInstallation(m *Manager, name string) (InstallationReadiness, bool) {
	_, readiness, ok := BindToolchainReadinessView(m, name)
	return readiness, ok
}

func (m *Manager) ListToolchains() (map[string]*Toolchain, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	result := make(map[string]*Toolchain, len(m.extensions)+1)
	result["host"] = m.builtin
	maps.Copy(result, m.extensions)
	for _, err := range m.definitionErrors {
		delete(result, err.Name())
	}
	return result, nil
}

func BindRegisterToolchainError(m *Manager, name, sourcePath string, err error) *Manager {
	if m == nil {
		m = GetManager()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.definitionErrors == nil {
		m.definitionErrors = make(map[string]*DefinitionError)
	}
	if defErr, ok := errors.AsType[*DefinitionError](err); ok && defErr.Path() == sourcePath && defErr.Name() == name {
		m.definitionErrors[sourcePath] = defErr
	} else {
		m.definitionErrors[sourcePath] = &DefinitionError{name: name, path: sourcePath, err: err}
	}
	return m
}

func (m *Manager) ToolchainErrors() []*DefinitionError {
	m.mu.RLock()
	defer m.mu.RUnlock()
	errs := make([]*DefinitionError, 0, len(m.definitionErrors))
	for _, err := range m.definitionErrors {
		errs = append(errs, err)
	}
	slices.SortFunc(errs, func(a, b *DefinitionError) int { return strings.Compare(a.Path(), b.Path()) })
	return errs
}

func (m *Manager) toolchainError(name string) error {
	name = cmp.Or(name, "host")
	var errs []error
	for _, err := range m.ToolchainErrors() {
		if err.Name() == name {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) toolchainNotFound(name string) error {
	errs := []error{fmt.Errorf("toolchain '%s' not found", name)}
	for _, err := range m.ToolchainErrors() {
		if err.Name() == "" {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *Manager) GetDefaultToolchain() string {
	return "host"
}

func (m *Manager) appendFlags(dst *[]string, flags ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	*dst = append(*dst, flags...)
}

func (m *Manager) cloneFlags(src *[]string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]string{}, *src...)
}

func (m *Manager) AddGlobalCFlags(flags ...string) {
	m.appendFlags(&m.globalCFlags, flags...)
}

func (m *Manager) AddGlobalCxxFlags(flags ...string) {
	m.appendFlags(&m.globalCxxFlags, flags...)
}

func (m *Manager) AddGlobalLdFlags(flags ...string) {
	m.appendFlags(&m.globalLdFlags, flags...)
}

func (m *Manager) GetGlobalCFlags() []string {
	return m.cloneFlags(&m.globalCFlags)
}

func (m *Manager) GetGlobalCxxFlags() []string {
	return m.cloneFlags(&m.globalCxxFlags)
}

func (m *Manager) GetGlobalLdFlags() []string {
	return m.cloneFlags(&m.globalLdFlags)
}

func (m *Manager) AddGlobalLinks(links ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range links {
		if !slices.Contains(m.globalLinks, l) {
			m.globalLinks = append(m.globalLinks, l)
		}
	}
}

func (m *Manager) GetGlobalLinks() []string {
	return m.cloneFlags(&m.globalLinks)
}

// ToolchainGlobalFlags returns the flags and links contributed by registered
// toolchains/extensions, grouped as C, C++, linker flags and links. Project
// flags are not stored on the manager and must be combined by the caller.
func BindToolchainGlobalFlags(m *Manager) [4][]string {
	if m == nil {
		m = GetManager()
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return [4][]string{
		append([]string{}, m.globalCFlags...),
		append([]string{}, m.globalCxxFlags...),
		append([]string{}, m.globalLdFlags...),
		append([]string{}, m.globalLinks...),
	}
}

func (m *Manager) ResolveToolPath(tc *Toolchain, tool string) (string, error) {
	return ResolveToolPath(tool, tc.InstallPath)
}

func validateToolchainReg(name string, tc *Toolchain) error {
	if !validPathComponent(name) || name == "host" || tc == nil || tc.Name != name {
		return fmt.Errorf("invalid toolchain registration %q", name)
	}
	if err := validateInstallPath(tc.InstallPath); err != nil {
		return fmt.Errorf("invalid toolchain registration %q: %w", name, err)
	}
	return nil
}

func validToolchainReg(name string, tc *Toolchain) bool {
	return validateToolchainReg(name, tc) == nil
}

func (m *Manager) RegisterToolchain(name string, tc *Toolchain) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := validateToolchainReg(name, tc); err != nil {
		return err
	}
	if _, exists := m.extensions[name]; exists {
		return fmt.Errorf("toolchain %q is already registered", name)
	}
	if m.extensions == nil {
		m.extensions = make(map[string]*Toolchain)
	}
	m.extensions[name] = tc
	return nil
}

func (m *Manager) SetOnMissing(name string, fn OnMissingToolchain) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.onMissing == nil {
		m.onMissing = make(map[string]OnMissingToolchain)
	}
	m.onMissing[name] = fn
}

func validatedToolchain(tc *Toolchain) (*Toolchain, error) {
	if errs := ValidateToolchain(tc); len(errs) > 0 {
		return nil, fmt.Errorf("invalid toolchain: %w", errors.Join(errs...))
	}
	return tc, nil
}
