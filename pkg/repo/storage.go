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

func (m *SourceManager) CleanMaterializedSourceAt(root string) error {
	if err := m.validateManagedPath(root); err != nil {
		return err
	}
	if err := m.removeManaged(filepath.Join(root, "src")); err != nil {
		return err
	}
	return internalfs.RemoveAll(m.statePath(root))
}
