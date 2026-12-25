package toolchain

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func (m *Manager) RegisterRepo(repoDir, toolchainsDir string) {
	BindRegisterRepoNamed(m, filepath.Base(filepath.Clean(repoDir)), repoDir, toolchainsDir)
}

func BindRegisterRepoNamed(m *Manager, repoName, repoDir, toolchainsDir string) {
	if m == nil {
		m = GetManager()
	}
	absoluteDir, err := filepath.Abs(repoDir)
	if err != nil {
		BindRegisterToolchainError(m, "", repoDir, err)
		return
	}
	repoDir = absoluteDir
	entries, err := os.ReadDir(repoDir)
	if err != nil {
		BindRegisterToolchainError(m, "", repoDir, err)
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		relPath := filepath.ToSlash(filepath.Join(entry.Name(), "toolchain.json"))
		path := filepath.Join(repoDir, entry.Name(), "toolchain.json")
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			BindRegisterToolchainError(m, "", path, err)
			continue
		}
		def, err := LoadToolchainDef(path)
		if err != nil {
			var defErr *DefinitionError
			name := ""
			if errors.As(err, &defErr) {
				name = defErr.Name()
			}
			BindRegisterToolchainError(m, name, path, err)
			continue
		}
		m.mu.RLock()
		previous := m.sources[def.Name]
		m.mu.RUnlock()
		if previous != "" {
			if previous != path {
				BindRegisterToolchainError(m, def.Name, path, fmt.Errorf("duplicate name also defined in %s", previous))
			}
			continue
		}
		tc, err := def.ToToolchain(toolchainsDir)
		if err == nil {
			err = m.RegisterToolchain(def.Name, tc)
		}
		if err != nil {
			BindRegisterToolchainError(m, def.Name, path, err)
			continue
		}
		m.mu.Lock()
		if m.sources == nil {
			m.sources = make(map[string]string)
		}
		if m.sourceInfo == nil {
			m.sourceInfo = make(map[string]ToolchainSource)
		}
		m.sources[def.Name] = path
		m.sourceInfo[def.Name] = ToolchainSource{Kind: "extension", Repo: repoName, Path: relPath}
		m.mu.Unlock()
		if len(def.Installations) > 0 {
			if install, err := def.Installation(); err == nil && install != nil {
				m.setInstallMethod(def.Name, install.Method)
				m.setInstallDir(def.Name, def.InstallDir(toolchainsDir))
			}
			m.SetOnMissing(def.Name, func(string) (*Toolchain, error) {
				return Install(*def, repoDir, toolchainsDir)
			})
		}
	}
}
