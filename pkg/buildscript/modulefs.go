package buildscript

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	internalfs "github.com/spock2300/vmake/internal/fs"
)

type allowedScriptPkg struct {
	Dir        string
	ModuleRoot string
	Files      []string
}

type whitelistModuleFS struct {
	srcPrefix string
	pkgs      map[string]whitelistPkgEntry
}

type whitelistPkgEntry struct {
	dir        string
	moduleRoot string
	files      []string
	fileSet    map[string]bool
}

func newWhitelistModuleFS(goPath string, pkgs map[string]allowedScriptPkg) *whitelistModuleFS {
	m := &whitelistModuleFS{
		srcPrefix: filepath.Clean(filepath.Join(goPath, "src")),
		pkgs:      make(map[string]whitelistPkgEntry, len(pkgs)),
	}
	for importPath, pkg := range pkgs {
		files := slices.Clone(pkg.Files)
		slices.Sort(files)
		fileSet := make(map[string]bool, len(files))
		for _, f := range files {
			fileSet[f] = true
		}
		m.pkgs[filepath.ToSlash(strings.Trim(importPath, "/"))] = whitelistPkgEntry{
			dir:        filepath.Clean(pkg.Dir),
			moduleRoot: filepath.Clean(pkg.ModuleRoot),
			files:      files,
			fileSet:    fileSet,
		}
	}
	return m
}

func (m *whitelistModuleFS) resolve(name string) (entry whitelistPkgEntry, fileName string, isDir bool, ok bool) {
	cleaned := filepath.Clean(name)
	sep := string(os.PathSeparator)
	if !strings.HasPrefix(cleaned, m.srcPrefix+sep) {
		return whitelistPkgEntry{}, "", false, false
	}
	rel := strings.TrimPrefix(cleaned, m.srcPrefix+sep)
	if rel == "" || !filepath.IsLocal(rel) {
		return whitelistPkgEntry{}, "", false, false
	}
	slashRel := filepath.ToSlash(rel)
	for _, seg := range strings.Split(slashRel, "/") {
		if seg == "vendor" {
			return whitelistPkgEntry{}, "", false, false
		}
	}
	if pkg, exists := m.pkgs[slashRel]; exists {
		return pkg, "", true, true
	}
	idx := strings.LastIndex(slashRel, "/")
	if idx <= 0 {
		return whitelistPkgEntry{}, "", false, false
	}
	pkgPath := slashRel[:idx]
	base := slashRel[idx+1:]
	if pkg, exists := m.pkgs[pkgPath]; exists && pkg.fileSet[base] {
		return pkg, base, false, true
	}
	return whitelistPkgEntry{}, "", false, false
}

func (m *whitelistModuleFS) containedPath(entry whitelistPkgEntry, target string) (string, error) {
	realTarget, escaped, err := internalfs.ResolveContained(entry.moduleRoot, target)
	if err != nil {
		return "", err
	}
	if escaped {
		return "", fs.ErrPermission
	}
	return realTarget, nil
}

type fsEntryKind uint8

const (
	fsEntryAny fsEntryKind = iota
	fsEntryDir
	fsEntryFile
)

func (m *whitelistModuleFS) resolveRealPath(name string, want fsEntryKind) (whitelistPkgEntry, string, error) {
	entry, fileName, isDir, ok := m.resolve(name)
	if !ok || (want == fsEntryDir && !isDir) || (want == fsEntryFile && isDir) {
		return whitelistPkgEntry{}, "", fs.ErrNotExist
	}
	target := entry.dir
	if !isDir {
		target = filepath.Join(entry.dir, fileName)
	}
	realTarget, err := m.containedPath(entry, target)
	if err != nil {
		return whitelistPkgEntry{}, "", err
	}
	return entry, realTarget, nil
}

func (m *whitelistModuleFS) Stat(name string) (fs.FileInfo, error) {
	_, realTarget, err := m.resolveRealPath(name, fsEntryAny)
	if err != nil {
		return nil, err
	}
	return os.Stat(realTarget)
}

func (m *whitelistModuleFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entry, _, err := m.resolveRealPath(name, fsEntryDir)
	if err != nil {
		return nil, err
	}
	out := make([]fs.DirEntry, 0, len(entry.files))
	for _, f := range entry.files {
		realFile, err := m.containedPath(entry, filepath.Join(entry.dir, f))
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(realFile)
		if err != nil {
			return nil, err
		}
		out = append(out, fs.FileInfoToDirEntry(info))
	}
	return out, nil
}

func (m *whitelistModuleFS) ReadFile(name string) ([]byte, error) {
	_, realFile, err := m.resolveRealPath(name, fsEntryFile)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(realFile)
}

func (m *whitelistModuleFS) Open(name string) (fs.File, error) {
	_, realTarget, err := m.resolveRealPath(name, fsEntryAny)
	if err != nil {
		return nil, err
	}
	return os.Open(realTarget)
}
