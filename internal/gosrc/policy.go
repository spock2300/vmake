package gosrc

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
)

func CheckScriptImport(pos token.Position, path string) error {
	if path == "syscall" {
		return fmt.Errorf(`%s: import "syscall" is not supported in vmake scripts; use ctx.Run/ctx.RunIn or os/exec instead`, pos)
	}
	return nil
}

func CheckScriptFile(fset *token.FileSet, file *ast.File) error {
	osName := ""
	for _, imp := range file.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if err := CheckScriptImport(fset.Position(imp.Pos()), path); err != nil {
			return err
		}
		if path == "os" {
			osName = "os"
			if imp.Name != nil {
				osName = imp.Name.Name
			}
		}
	}
	var local types.Info
	for n := range ast.Preorder(file) {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Chdir" {
			continue
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == osName && id.Obj == nil {
			continue
		}
		if local.Selections == nil {
			local.Selections = make(map[*ast.SelectorExpr]*types.Selection)
			cfg := types.Config{Error: func(error) {}}
			_, _ = cfg.Check(file.Name.Name, fset, []*ast.File{file}, &local)
		}
		if s := local.Selections[sel]; s != nil && !types.IsInterface(s.Recv()) {
			continue
		}
		return fmt.Errorf("%s: os.File.Chdir is not allowed in vmake scripts; use ctx.RunIn(dir, ...) or absolute paths", fset.Position(sel.Pos()))
	}
	return nil
}
