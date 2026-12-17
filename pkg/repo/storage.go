package repo

import (
	"path/filepath"

	internalfs "github.com/spock2300/vmake/internal/fs"
)

func (m *SourceManager) removeManaged(path string) error {
	if err := m.validateManagedPath(path); err != nil {
		return err
	}
	return internalfs.RemoveAll(path)
}

// CleanTree removes a package's working tree, state and per-build outputs.
func (m *SourceManager) CleanTree(key string) error {
	root, err := m.treePath(key)
	if err != nil {
		return err
	}
	return m.removeManaged(root)
}

func (m *SourceManager) CleanMaterializedSourceAt(root string) error {
	if err := m.validateManagedPath(root); err != nil {
		return err
	}
	if err := m.removeManaged(filepath.Join(root, "src")); err != nil {
		return err
	}
	return internalfs.RemoveAll(m.statePath(root))
}
