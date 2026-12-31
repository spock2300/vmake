package buildscript

import (
	"bytes"
	"cmp"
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

func computeScriptDigest(src Source, rootFiles []string, allowedPkgs map[string]allowedScriptPkg, cache map[string][]byte) (string, error) {
	if src.Dir == "" {
		return "", nil
	}
	if rootFiles == nil {
		var err error
		rootFiles, err = gosrc.ListGoFiles(src.Dir)
		if err != nil {
			return "", fmt.Errorf("list go files in %s: %w", src.Dir, err)
		}
	}

	rootPkgPath := cmp.Or(src.Name, ".")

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
		return cmp.Or(cmp.Compare(a.pkgPath, b.pkgPath), cmp.Compare(a.relFile, b.relFile))
	})

	h := sha256.New()
	var buf bytes.Buffer
	cfg := printer.Config{
		Mode:     printer.UseSpaces | printer.TabIndent,
		Tabwidth: 8,
	}
	for _, e := range entries {
		cacheKey := filepath.Clean(e.fullPath) + "\x00" + e.relFile
		var printed []byte
		var ok bool
		if cache != nil {
			printed, ok = cache[cacheKey]
		}
		if !ok {
			srcBytes, err := os.ReadFile(e.fullPath)
			if err != nil {
				return "", fmt.Errorf("read %s for script digest: %w", e.fullPath, err)
			}
			fset := token.NewFileSet()
			parsed, err := parser.ParseFile(fset, e.relFile, srcBytes, 0)
			if err != nil {
				return "", fmt.Errorf("parse %s for script digest: %w", e.fullPath, err)
			}
			if err := gosrc.CheckScriptFile(fset, parsed); err != nil {
				return "", err
			}
			parsed.Comments = nil
			buf.Reset()
			if err := cfg.Fprint(&buf, token.NewFileSet(), parsed); err != nil {
				return "", fmt.Errorf("print %s for script digest: %w", e.fullPath, err)
			}
			printed = bytes.Clone(buf.Bytes())
			if cache != nil {
				cache[cacheKey] = printed
			}
		}
		fmt.Fprintf(h, "pkg:%s\x00file:%s\x00len:%d\x00", e.pkgPath, e.relFile, len(printed))
		h.Write(printed)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
