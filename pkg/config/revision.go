package config

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spock2300/vmake/internal/fs"
)

type configBasis struct {
	root, override string
	selection      resolvedSelection
	leaf           configRead
	parents        map[string]configRead
}

type configRead struct {
	selector, path, real, digest string
	exists                       bool
	cfg                          *ConfigFile
	raw                          []byte
}

func (b *configBasis) selectFile() (resolvedSelection, error) {
	if strings.TrimSpace(b.override) == "" {
		return resolveActiveSelection(b.root)
	}
	sel, path, err := ResolveConfigReference(b.root, b.override)
	return resolvedSelection{selector: sel, path: path, explicit: true}, err
}

func loadConfigBasis(root, override string) (*ConfigFile, *configBasis, error) {
	b := &configBasis{root: root, override: override}
	sel, err := b.selectFile()
	if err != nil {
		return nil, b, err
	}
	b.selection = sel
	b.leaf, err = b.read(sel.selector, sel.path, !sel.explicit)
	if err != nil && sel.sourceFile != "" {
		err = fmt.Errorf("config selection %s: %w", sel.sourceFile, err)
	}
	return b.leaf.cfg, b, err
}

func (b *configBasis) read(sel, path string, allowMissing bool) (configRead, error) {
	cfg, data, err := readProjectConfig(b.root, path, allowMissing)
	if err != nil {
		return configRead{}, err
	}
	f := configRead{selector: sel, path: path, exists: data != nil, cfg: cfg, raw: data, digest: fmt.Sprintf("%x", sha256.Sum256(data))}
	if f.exists {
		f.real, err = filepath.EvalSymlinks(path)
	}
	return f, err
}

func (b *configBasis) parent(ref string, depth int, visited map[string]bool) (string, *ConfigFile, error) {
	if depth > MaxExtendsDepth {
		return "", nil, fmt.Errorf("config extends chain exceeds maximum depth of %d", MaxExtendsDepth)
	}
	f, ok := b.parents[ref]
	if !ok {
		sel, path, err := ResolveConfigReference(b.root, ref)
		if err != nil {
			return "", nil, fmt.Errorf("extends %q: %w", ref, err)
		}
		if visited[sel] {
			return "", nil, fmt.Errorf("circular config extends detected involving %s", sel)
		}
		f, err = b.read(sel, path, false)
		if err != nil {
			return "", nil, fmt.Errorf("extends %q: %w", ref, err)
		}
		if b.parents == nil {
			b.parents = make(map[string]configRead)
		}
		b.parents[ref] = f
	}
	if visited[f.selector] {
		return "", nil, fmt.Errorf("circular config extends detected involving %s", f.selector)
	}
	return f.selector, f.cfg, nil
}

func (r *ResolvedProjectConfig) Digest() string {
	if r == nil || r.basis == nil {
		return ""
	}
	return r.basis.leaf.digest
}

type ConfigConflict struct {
	Path  string
	Cause error
}

func (e *ConfigConflict) Error() string {
	msg := "configuration changed since opening: " + e.Path
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}
func (e *ConfigConflict) Unwrap() error { return e.Cause }

func (b *configBasis) verify() error {
	sel, err := b.selectFile()
	if err != nil || sel != b.selection {
		path := sel.sourceFile
		if path == "" {
			path = b.selection.sourceFile
		}
		if path == "" {
			path = b.selection.path
		}
		return &ConfigConflict{path, err}
	}
	check := func(old configRead) error {
		now, err := b.read(old.selector, old.path, !old.exists)
		if err != nil || now.real != old.real || now.exists != old.exists || now.digest != old.digest {
			return &ConfigConflict{old.path, err}
		}
		return nil
	}
	if err := check(b.leaf); err != nil {
		return err
	}
	for _, ref := range slices.Sorted(maps.Keys(b.parents)) {
		if err := check(b.parents[ref]); err != nil {
			return err
		}
	}
	return nil
}

func PublishFile(next *ResolvedProjectConfig) error {
	if next == nil || next.basis == nil || next.basis.selection.path == "" || next.basis.selection.path != next.Path {
		return fmt.Errorf("cannot save configuration without its read basis")
	}
	b := next.basis
	if err := b.verify(); err != nil {
		return err
	}
	var data []byte
	var err error
	if b.leaf.exists && len(b.leaf.raw) > 0 {
		data, err = preserveConfigFormat(b.leaf.raw, next.Leaf)
	} else {
		data, err = json.MarshalIndent(next.Leaf, "", "  ")
	}
	if err != nil {
		return err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if b.leaf.exists && b.leaf.digest == digest {
		return nil
	}
	path := b.leaf.real
	mode := os.FileMode(0644)
	if b.leaf.exists {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
	} else {
		if err := fs.EnsureParentDir(next.Path); err != nil {
			return err
		}
		dir, err := filepath.EvalSymlinks(filepath.Dir(next.Path))
		if err != nil {
			return err
		}
		path = filepath.Join(dir, filepath.Base(next.Path))
	}
	if err := replaceConfig(path, data, mode, b.verify); err != nil {
		return err
	}
	b.leaf.real, b.leaf.exists, b.leaf.digest, b.leaf.cfg, b.leaf.raw = path, true, digest, next.Leaf, data
	b.selection.explicit = true
	return nil
}

func replaceConfig(path string, data []byte, mode os.FileMode, verify func() error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".vmake-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := verify(); err != nil {
		return err
	}
	return fs.RenameRetry(f.Name(), path)
}
