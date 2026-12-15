package buildscript

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/spock2300/vmake/internal/gosrc"
)

func checkDirectoryChanges(fset *token.FileSet, file *ast.File) error {
	osName := ""
	for _, imp := range file.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); path == "os" {
			osName = "os"
			if imp.Name != nil {
				osName = imp.Name.Name
			}
		}
	}
	var err error
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Chdir" {
			return err == nil
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || id.Obj == nil {
			return true
		}
		assign, ok := id.Obj.Decl.(*ast.AssignStmt)
		if !ok || len(assign.Rhs) != 1 {
			return true
		}
		lhs, ok := assign.Lhs[0].(*ast.Ident)
		if !ok || lhs.Obj != id.Obj {
			return true
		}
		call, ok := assign.Rhs[0].(*ast.CallExpr)
		if !ok {
			return true
		}
		open, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := open.X.(*ast.Ident)
		if !ok || pkg.Name != osName || pkg.Obj != nil {
			return true
		}
		switch open.Sel.Name {
		case "Open", "OpenFile", "NewFile", "Create", "CreateTemp":
		default:
			return true
		}
		err = fmt.Errorf("%s: os.File.Chdir is not allowed in build scripts; use ctx.RunIn or absolute paths", fset.Position(sel.Pos()))
		return false
	})
	return err
}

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
		if err := checkDirectoryChanges(fset, parsed); err != nil {
			return "", err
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
