package buildscript

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"slices"

	"github.com/spock2300/vmake/internal/gosrc"
)

type scriptDigestEntry struct {
	pkgPath  string
	relFile  string
	fullPath string
}

func computeScriptDigest(src Source, allowedPkgs map[string]allowedScriptPkg) (string, error) {
	if src.Dir == "" {
		return "", nil
	}
	rootFiles, err := gosrc.ListGoFiles(src.Dir)
	if err != nil {
		return "", fmt.Errorf("list go files in %s: %w", src.Dir, err)
	}

	rootPkgPath := src.Name
	if rootPkgPath == "" {
		rootPkgPath = "."
	}

	entries := make([]scriptDigestEntry, 0, len(rootFiles))
	for _, f := range rootFiles {
		rel, err := filepath.Rel(src.Dir, f)
		if err != nil {
			rel = filepath.Base(f)
		}
		entries = append(entries, scriptDigestEntry{
			pkgPath:  rootPkgPath,
			relFile:  filepath.ToSlash(rel),
			fullPath: f,
		})
	}

	for importPath, pkg := range allowedPkgs {
		for _, base := range pkg.Files {
			entries = append(entries, scriptDigestEntry{
				pkgPath:  importPath,
				relFile:  filepath.ToSlash(base),
				fullPath: filepath.Join(pkg.Dir, base),
			})
		}
	}

	slices.SortFunc(entries, func(a, b scriptDigestEntry) int {
		if a.pkgPath < b.pkgPath {
			return -1
		}
		if a.pkgPath > b.pkgPath {
			return 1
		}
		if a.relFile < b.relFile {
			return -1
		}
		if a.relFile > b.relFile {
			return 1
		}
		return 0
	})

	h := sha256.New()
	var buf bytes.Buffer
	cfg := printer.Config{
		Mode:     printer.UseSpaces | printer.TabIndent,
		Tabwidth: 8,
	}
	for _, e := range entries {
		srcBytes, err := os.ReadFile(e.fullPath)
		if err != nil {
			return "", fmt.Errorf("read %s for script digest: %w", e.fullPath, err)
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, e.relFile, srcBytes, 0)
		if err != nil {
			return "", fmt.Errorf("parse %s for script digest: %w", e.fullPath, err)
		}
		parsed.Comments = nil
		buf.Reset()
		if err := cfg.Fprint(&buf, token.NewFileSet(), parsed); err != nil {
			return "", fmt.Errorf("print %s for script digest: %w", e.fullPath, err)
		}
		fmt.Fprintf(h, "pkg:%s\x00file:%s\x00len:%d\x00", e.pkgPath, e.relFile, buf.Len())
		h.Write(buf.Bytes())
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
