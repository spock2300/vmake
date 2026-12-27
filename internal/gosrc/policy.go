package gosrc

import (
	"fmt"
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

func CheckScriptImport(pos token.Position, path string) error {
	switch {
	case path == "syscall" || strings.HasPrefix(path, "syscall/"):
		return fmt.Errorf(`%s: import "syscall" is not supported in vmake scripts (including read-only inspection); use ActionContext.Run/ActionContext.Cmd or os/exec instead`, pos)
	case path == "flag" || strings.HasPrefix(path, "flag/"):
		return fmt.Errorf(`%s: import %q is not supported in vmake scripts because its flag sets can exit the process; use ctx options or return an error instead`, pos, path)
	case path == "testing" || strings.HasPrefix(path, "testing/"):
		return fmt.Errorf(`%s: import %q is not supported in vmake scripts because testing entry points can exit the process; use ActionContext.Run/ActionContext.Cmd for test commands instead`, pos, path)
	}
	return nil
}

func CheckScriptFile(fset *token.FileSet, file *ast.File) error {
	a := &scriptAnalyzer{
		fset:          fset,
		file:          file,
		imports:       make(map[string]string),
		typeSpecs:     make(map[string]*scriptTypeSpec),
		resolvedTypes: make(map[string]*policyType),
		methods:       make(map[string]map[string]*ast.FuncDecl),
		funcs:         make(map[string]*policyType),
		pkgVars:       make(map[string]*policyType),
	}
	a.check()
	return a.err
}

type policyKind uint8

const (
	policyUnknown policyKind = iota
	policyOther
	policyOSFile
	policyPointer
	policySlice
	policyMap
	policyStruct
	policyInterface
	policyFunc
	policyPackage
)

type policyType struct {
	kind     policyKind
	pkgPath  string
	elem     *policyType
	fields   map[string]*policyType
	embedded []*policyType
	methods  map[string]*policyType
	results  []*policyType
}

var (
	unknownPolicyType   = &policyType{kind: policyUnknown}
	otherPolicyType     = &policyType{kind: policyOther}
	osFilePolicyType    = &policyType{kind: policyOSFile}
	interfacePolicyType = &policyType{kind: policyInterface}
)

func pointerTo(elem *policyType) *policyType {
	if elem == nil {
		elem = unknownPolicyType
	}
	return &policyType{kind: policyPointer, elem: elem}
}

func funcType(results ...*policyType) *policyType {
	return &policyType{kind: policyFunc, results: results}
}

func newStructPolicy() *policyType {
	return &policyType{
		kind:    policyStruct,
		fields:  make(map[string]*policyType),
		methods: make(map[string]*policyType),
	}
}

type scriptTypeSpec struct {
	expr  ast.Expr
	alias bool
}

type scriptScope struct {
	parent *scriptScope
	vars   map[string]*policyType
	types  map[string]*policyType
}

func newScriptScope(parent *scriptScope) *scriptScope {
	return &scriptScope{
		parent: parent,
		vars:   make(map[string]*policyType),
		types:  make(map[string]*policyType),
	}
}

func (s *scriptScope) lookupVar(name string) (*policyType, bool) {
	for current := s; current != nil; current = current.parent {
		if t, ok := current.vars[name]; ok {
			return t, true
		}
	}
	return nil, false
}

func (s *scriptScope) lookupType(name string) (*policyType, bool) {
	for current := s; current != nil; current = current.parent {
		if t, ok := current.types[name]; ok {
			return t, true
		}
	}
	return nil, false
}

func (s *scriptScope) setVar(name string, t *policyType) {
	if s == nil {
		return
	}
	s.vars[name] = t
}

func (s *scriptScope) assignVar(name string, t *policyType) {
	for current := s; current != nil; current = current.parent {
		if existing, ok := current.vars[name]; ok {
			if existing == unknownPolicyType || t != unknownPolicyType {
				current.vars[name] = t
			}
			return
		}
	}
}

func (s *scriptScope) setType(name string, t *policyType) {
	if s == nil {
		return
	}
	s.types[name] = t
}

type scriptAnalyzer struct {
	fset          *token.FileSet
	file          *ast.File
	imports       map[string]string
	dotOS         bool
	typeSpecs     map[string]*scriptTypeSpec
	typeOrder     []string
	resolvedTypes map[string]*policyType
	methods       map[string]map[string]*ast.FuncDecl
	funcs         map[string]*policyType
	pkgVars       map[string]*policyType
	pkgVarDecls   []*ast.GenDecl
	pkgConstDecls []*ast.GenDecl
	allFuncDecls  []*ast.FuncDecl
	err           error
}

func (a *scriptAnalyzer) fail(pos token.Pos) {
	if a.err != nil {
		return
	}
	a.err = fmt.Errorf("%s: os.File.Chdir is not allowed in vmake scripts (including read-only inspection); use ActionContext.Cmd(...).Dir(dir) or absolute paths", a.fset.Position(pos))
}

func (a *scriptAnalyzer) check() {
	a.collect()
	if a.err != nil {
		return
	}
	for _, name := range a.typeOrder {
		a.resolveNamed(name)
	}
	for _, fd := range a.allFuncDecls {
		if fd.Recv == nil && fd.Name != nil && fd.Name.Name != "_" {
			a.funcs[fd.Name.Name] = a.funcSignature(fd.Type, nil)
		}
	}
	for recv, methods := range a.methods {
		desc := a.resolveNamed(recv)
		if desc == nil {
			continue
		}
		if desc.methods == nil {
			desc.methods = make(map[string]*policyType)
		}
		for name, fd := range methods {
			desc.methods[name] = a.funcSignature(fd.Type, nil)
		}
	}
	a.initPackageDecls()
	if a.err != nil {
		return
	}
	for _, fd := range a.allFuncDecls {
		a.checkFunc(fd)
	}
}

func (a *scriptAnalyzer) collect() {
	for _, imp := range a.file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if err := CheckScriptImport(a.fset.Position(imp.Pos()), path); err != nil {
			a.err = err
			return
		}
		alias := importDefaultName(path)
		if imp.Name != nil {
			alias = imp.Name.Name
		}
		switch alias {
		case "_":
		case ".":
			if path == "os" {
				a.dotOS = true
			}
		default:
			a.imports[alias] = path
		}
	}
	for _, decl := range a.file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok || ts.Name == nil {
						continue
					}
					name := ts.Name.Name
					if _, exists := a.typeSpecs[name]; !exists {
						a.typeOrder = append(a.typeOrder, name)
					}
					a.typeSpecs[name] = &scriptTypeSpec{expr: ts.Type, alias: ts.Assign.IsValid()}
				}
			case token.VAR:
				a.pkgVarDecls = append(a.pkgVarDecls, d)
			case token.CONST:
				a.pkgConstDecls = append(a.pkgConstDecls, d)
			}
		case *ast.FuncDecl:
			if d.Name == nil {
				continue
			}
			a.allFuncDecls = append(a.allFuncDecls, d)
			if d.Recv != nil && len(d.Recv.List) > 0 {
				recv := receiverTypeName(d.Recv.List[0].Type)
				if recv != "" {
					if a.methods[recv] == nil {
						a.methods[recv] = make(map[string]*ast.FuncDecl)
					}
					a.methods[recv][d.Name.Name] = d
				}
			}
		}
	}
}

func importDefaultName(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}

func receiverTypeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return receiverTypeName(e.X)
	case *ast.ParenExpr:
		return receiverTypeName(e.X)
	case *ast.IndexExpr:
		return receiverTypeName(e.X)
	case *ast.IndexListExpr:
		return receiverTypeName(e.X)
	}
	return ""
}

func internalTypeName(name string) bool {
	switch name {
	case "bool", "byte", "complex64", "complex128", "error", "float32", "float64",
		"int", "int8", "int16", "int32", "int64", "rune", "string",
		"uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "any":
		return true
	}
	return false
}

func (a *scriptAnalyzer) resolveNamed(name string) *policyType {
	if t, ok := a.resolvedTypes[name]; ok {
		return t
	}
	spec, ok := a.typeSpecs[name]
	if !ok {
		return nil
	}
	if spec.alias {
		a.resolvedTypes[name] = nil
		t := a.resolveTypeExpr(spec.expr, nil)
		if t == nil {
			t = unknownPolicyType
		}
		a.resolvedTypes[name] = t
		return t
	}
	desc := &policyType{kind: policyOther, methods: make(map[string]*policyType)}
	a.resolvedTypes[name] = desc
	under := a.resolveTypeExpr(spec.expr, nil)
	if under == nil {
		under = unknownPolicyType
	}
	switch under.kind {
	case policyStruct:
		desc.kind = policyStruct
		desc.fields = under.fields
		desc.embedded = under.embedded
	case policyInterface:
		desc.kind = policyInterface
	case policyPointer, policySlice, policyMap:
		desc.kind = under.kind
		desc.elem = under.elem
	}
	return desc
}

func (a *scriptAnalyzer) resolveTypeExpr(expr ast.Expr, sc *scriptScope) *policyType {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *ast.Ident:
		if sc != nil {
			if _, shadowed := sc.lookupVar(e.Name); shadowed {
				return nil
			}
			if t, ok := sc.lookupType(e.Name); ok {
				return t
			}
		}
		if internalTypeName(e.Name) {
			return otherPolicyType
		}
		if t := a.resolveNamed(e.Name); t != nil {
			return t
		}
		if a.dotOS && e.Name == "File" {
			return osFilePolicyType
		}
		return nil
	case *ast.SelectorExpr:
		id, ok := e.X.(*ast.Ident)
		if !ok {
			return nil
		}
		if sc != nil {
			if _, shadowed := sc.lookupVar(id.Name); shadowed {
				return nil
			}
			if _, shadowed := sc.lookupType(id.Name); shadowed {
				return nil
			}
		}
		path, ok := a.imports[id.Name]
		if !ok || path != "os" {
			return nil
		}
		switch e.Sel.Name {
		case "File":
			return osFilePolicyType
		case "FileInfo", "FileMode":
			return otherPolicyType
		}
		return nil
	case *ast.StarExpr:
		base := a.resolveTypeExpr(e.X, sc)
		if base == nil {
			return nil
		}
		return pointerTo(base)
	case *ast.ParenExpr:
		return a.resolveTypeExpr(e.X, sc)
	case *ast.ArrayType:
		elem := a.resolveTypeExpr(e.Elt, sc)
		if elem == nil {
			elem = unknownPolicyType
		}
		return &policyType{kind: policySlice, elem: elem}
	case *ast.MapType:
		val := a.resolveTypeExpr(e.Value, sc)
		if val == nil {
			val = unknownPolicyType
		}
		return &policyType{kind: policyMap, elem: val}
	case *ast.ChanType:
		return otherPolicyType
	case *ast.FuncType:
		return a.funcSignature(e, sc)
	case *ast.InterfaceType:
		return interfacePolicyType
	case *ast.StructType:
		return a.structType(e, sc)
	case *ast.Ellipsis:
		base := a.resolveTypeExpr(e.Elt, sc)
		if base == nil {
			return nil
		}
		return &policyType{kind: policySlice, elem: base}
	case *ast.IndexExpr:
		return a.resolveTypeExpr(e.X, sc)
	case *ast.IndexListExpr:
		return a.resolveTypeExpr(e.X, sc)
	}
	return nil
}

func (a *scriptAnalyzer) structType(st *ast.StructType, sc *scriptScope) *policyType {
	out := newStructPolicy()
	if st.Fields == nil {
		return out
	}
	for _, field := range st.Fields.List {
		ft := a.resolveTypeExpr(field.Type, sc)
		if ft == nil {
			ft = unknownPolicyType
		}
		if len(field.Names) == 0 {
			out.embedded = append(out.embedded, ft)
			if name := embeddedFieldName(field.Type); name != "" {
				out.fields[name] = ft
			}
			continue
		}
		for _, name := range field.Names {
			out.fields[name.Name] = ft
		}
	}
	return out
}

func embeddedFieldName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	case *ast.StarExpr:
		return embeddedFieldName(e.X)
	case *ast.IndexExpr:
		return embeddedFieldName(e.X)
	case *ast.IndexListExpr:
		return embeddedFieldName(e.X)
	case *ast.ParenExpr:
		return embeddedFieldName(e.X)
	}
	return ""
}

func (a *scriptAnalyzer) funcSignature(ft *ast.FuncType, sc *scriptScope) *policyType {
	out := &policyType{kind: policyFunc}
	if ft == nil || ft.Results == nil {
		return out
	}
	for _, field := range ft.Results.List {
		t := a.resolveTypeExpr(field.Type, sc)
		if t == nil {
			t = unknownPolicyType
		}
		count := len(field.Names)
		if count == 0 {
			count = 1
		}
		for range count {
			out.results = append(out.results, t)
		}
	}
	return out
}

func (a *scriptAnalyzer) initPackageDecls() {
	for _, decl := range a.pkgVarDecls {
		for _, spec := range decl.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			if vs.Type != nil {
				t := a.resolveTypeExpr(vs.Type, nil)
				if t == nil {
					t = unknownPolicyType
				}
				for _, name := range vs.Names {
					if name.Name != "_" {
						a.pkgVars[name.Name] = t
					}
				}
			}
		}
	}
	for _, decl := range a.pkgVarDecls {
		for _, spec := range decl.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			results := a.evalValueList(vs.Values, nil)
			if a.err != nil {
				return
			}
			for i, name := range vs.Names {
				if name.Name == "_" {
					continue
				}
				if vs.Type == nil {
					a.pkgVars[name.Name] = valueAt(results, i)
				} else if _, exists := a.pkgVars[name.Name]; !exists {
					a.pkgVars[name.Name] = valueAt(results, i)
				}
			}
		}
	}
	for _, decl := range a.pkgConstDecls {
		for _, spec := range decl.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, value := range vs.Values {
				a.checkExpr(value, nil)
				if a.err != nil {
					return
				}
			}
			for _, name := range vs.Names {
				if name.Name != "_" {
					a.pkgVars[name.Name] = otherPolicyType
				}
			}
		}
	}
}

func (a *scriptAnalyzer) checkFunc(fd *ast.FuncDecl) {
	if a.err != nil || fd == nil || fd.Body == nil {
		return
	}
	sc := newScriptScope(nil)
	if fd.Recv != nil {
		a.bindFields(fd.Recv, sc, nil)
	}
	a.bindFields(fd.Type.Params, sc, nil)
	a.bindFields(fd.Type.Results, sc, nil)
	if fd.Type.TypeParams != nil {
		for _, field := range fd.Type.TypeParams.List {
			for _, name := range field.Names {
				sc.setType(name.Name, unknownPolicyType)
			}
		}
	}
	a.checkBlock(fd.Body.List, sc)
}

func (a *scriptAnalyzer) bindFields(fields *ast.FieldList, sc *scriptScope, typeScope *scriptScope) {
	if fields == nil {
		return
	}
	for _, field := range fields.List {
		t := a.resolveTypeExpr(field.Type, typeScope)
		if t == nil {
			t = unknownPolicyType
		}
		for _, name := range field.Names {
			if name.Name != "_" {
				sc.setVar(name.Name, t)
			}
		}
	}
}

func (a *scriptAnalyzer) bindFuncLitFields(ft *ast.FuncType, sc *scriptScope, typeScope *scriptScope) {
	a.bindFields(ft.Params, sc, typeScope)
	a.bindFields(ft.Results, sc, typeScope)
	if ft.TypeParams != nil {
		for _, field := range ft.TypeParams.List {
			for _, name := range field.Names {
				sc.setType(name.Name, unknownPolicyType)
			}
		}
	}
}

func (a *scriptAnalyzer) checkBlock(stmts []ast.Stmt, sc *scriptScope) {
	for _, stmt := range stmts {
		a.checkStmt(stmt, sc)
		if a.err != nil {
			return
		}
	}
}

func (a *scriptAnalyzer) checkStmt(stmt ast.Stmt, sc *scriptScope) {
	if a.err != nil || stmt == nil {
		return
	}
	switch s := stmt.(type) {
	case *ast.BlockStmt:
		a.checkBlock(s.List, newScriptScope(sc))
	case *ast.DeclStmt:
		a.checkDecl(s.Decl, sc)
	case *ast.AssignStmt:
		a.checkAssign(s, sc)
	case *ast.ExprStmt:
		a.checkExpr(s.X, sc)
	case *ast.ReturnStmt:
		for _, result := range s.Results {
			a.checkExpr(result, sc)
		}
	case *ast.DeferStmt:
		a.checkExpr(s.Call, sc)
	case *ast.GoStmt:
		a.checkExpr(s.Call, sc)
	case *ast.IfStmt:
		child := newScriptScope(sc)
		a.checkStmt(s.Init, child)
		a.checkExpr(s.Cond, child)
		a.checkStmt(s.Body, child)
		a.checkStmt(s.Else, child)
	case *ast.ForStmt:
		child := newScriptScope(sc)
		a.checkStmt(s.Init, child)
		a.checkExpr(s.Cond, child)
		a.checkStmt(s.Post, child)
		a.checkStmt(s.Body, child)
	case *ast.RangeStmt:
		a.checkRange(s, sc)
	case *ast.SwitchStmt:
		child := newScriptScope(sc)
		a.checkStmt(s.Init, child)
		a.checkExpr(s.Tag, child)
		if s.Body != nil {
			for _, item := range s.Body.List {
				cc, ok := item.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, expr := range cc.List {
					a.checkExpr(expr, child)
				}
				a.checkBlock(cc.Body, newScriptScope(child))
			}
		}
	case *ast.TypeSwitchStmt:
		a.checkTypeSwitch(s, sc)
	case *ast.SelectStmt:
		child := newScriptScope(sc)
		if s.Body != nil {
			for _, item := range s.Body.List {
				cc, ok := item.(*ast.CommClause)
				if !ok {
					continue
				}
				clause := newScriptScope(child)
				a.checkStmt(cc.Comm, clause)
				a.checkBlock(cc.Body, newScriptScope(clause))
			}
		}
	case *ast.SendStmt:
		a.checkExpr(s.Chan, sc)
		a.checkExpr(s.Value, sc)
	case *ast.IncDecStmt:
		a.checkExpr(s.X, sc)
	case *ast.LabeledStmt:
		a.checkStmt(s.Stmt, sc)
	}
}

func (a *scriptAnalyzer) checkDecl(decl ast.Decl, sc *scriptScope) {
	if a.err != nil || decl == nil {
		return
	}
	gd, ok := decl.(*ast.GenDecl)
	if !ok {
		return
	}
	switch gd.Tok {
	case token.TYPE:
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if ok && ts.Name != nil {
				a.declareLocalType(ts, sc)
			}
		}
	case token.VAR:
		for _, spec := range gd.Specs {
			if vs, ok := spec.(*ast.ValueSpec); ok {
				a.checkValueSpec(vs, sc)
				if a.err != nil {
					return
				}
			}
		}
	case token.CONST:
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, value := range vs.Values {
				a.checkExpr(value, sc)
				if a.err != nil {
					return
				}
			}
			for _, name := range vs.Names {
				if name.Name != "_" {
					sc.setVar(name.Name, otherPolicyType)
				}
			}
		}
	}
}

func (a *scriptAnalyzer) declareLocalType(ts *ast.TypeSpec, sc *scriptScope) {
	name := ts.Name.Name
	if ts.Assign.IsValid() {
		t := a.resolveTypeExpr(ts.Type, sc)
		if t == nil {
			t = unknownPolicyType
		}
		sc.setType(name, t)
		return
	}
	desc := &policyType{kind: policyOther, methods: make(map[string]*policyType)}
	sc.setType(name, desc)
	under := a.resolveTypeExpr(ts.Type, sc)
	if under == nil {
		under = unknownPolicyType
	}
	switch under.kind {
	case policyStruct:
		desc.kind = policyStruct
		desc.fields = under.fields
		desc.embedded = under.embedded
	case policyInterface:
		desc.kind = policyInterface
	}
}

func (a *scriptAnalyzer) checkValueSpec(vs *ast.ValueSpec, sc *scriptScope) {
	var results []*policyType
	if len(vs.Values) > 0 {
		results = a.evalValueList(vs.Values, sc)
		if a.err != nil {
			return
		}
	}
	if vs.Type != nil {
		t := a.resolveTypeExpr(vs.Type, sc)
		if t == nil {
			t = unknownPolicyType
		}
		for _, name := range vs.Names {
			if name.Name != "_" {
				sc.setVar(name.Name, t)
			}
		}
		return
	}
	for i, name := range vs.Names {
		if name.Name != "_" {
			sc.setVar(name.Name, valueAt(results, i))
		}
	}
}

func (a *scriptAnalyzer) checkAssign(s *ast.AssignStmt, sc *scriptScope) {
	var results []*policyType
	if len(s.Rhs) == 1 {
		results = a.checkExpr(s.Rhs[0], sc)
	} else {
		for _, rhs := range s.Rhs {
			results = append(results, firstPolicyType(a.checkExpr(rhs, sc)))
		}
	}
	if a.err != nil {
		return
	}
	for i, lhs := range s.Lhs {
		t := valueAt(results, i)
		id, isIdent := lhs.(*ast.Ident)
		switch {
		case isIdent && id.Name == "_":
		case isIdent && s.Tok == token.DEFINE:
			sc.setVar(id.Name, t)
		case isIdent && s.Tok == token.ASSIGN:
			if _, local := sc.lookupVar(id.Name); local {
				sc.assignVar(id.Name, t)
			} else if old, ok := a.pkgVars[id.Name]; ok && (old == unknownPolicyType || t != unknownPolicyType) {
				a.pkgVars[id.Name] = t
			}
		default:
			a.checkExpr(lhs, sc)
		}
	}
}

func (a *scriptAnalyzer) checkRange(s *ast.RangeStmt, sc *scriptScope) {
	child := newScriptScope(sc)
	xt := firstPolicyType(a.checkExpr(s.X, child))
	key, value := otherPolicyType, otherPolicyType
	switch {
	case xt.kind == policySlice || xt.kind == policyMap:
		value = xt.elem
	case xt.kind == policyPointer && xt.elem != nil && xt.elem.kind == policySlice:
		value = xt.elem.elem
	}
	if s.Key != nil {
		a.bindRangeVar(s.Key, key, s.Tok, child)
	}
	if s.Value != nil {
		a.bindRangeVar(s.Value, value, s.Tok, child)
	}
	a.checkStmt(s.Body, child)
}

func (a *scriptAnalyzer) bindRangeVar(expr ast.Expr, t *policyType, tok token.Token, sc *scriptScope) {
	id, ok := expr.(*ast.Ident)
	if !ok {
		a.checkExpr(expr, sc)
		return
	}
	if id.Name == "_" {
		return
	}
	if tok == token.DEFINE {
		sc.setVar(id.Name, t)
		return
	}
	sc.assignVar(id.Name, t)
}

func (a *scriptAnalyzer) checkTypeSwitch(s *ast.TypeSwitchStmt, sc *scriptScope) {
	child := newScriptScope(sc)
	a.checkStmt(s.Init, child)
	var switchName string
	switch assign := s.Assign.(type) {
	case *ast.AssignStmt:
		if len(assign.Lhs) > 0 {
			if id, ok := assign.Lhs[0].(*ast.Ident); ok {
				switchName = id.Name
				if id.Name != "_" {
					child.setVar(id.Name, unknownPolicyType)
				}
			}
		}
		for _, rhs := range assign.Rhs {
			if ta, ok := rhs.(*ast.TypeAssertExpr); ok {
				a.checkExpr(ta.X, child)
				continue
			}
			a.checkExpr(rhs, child)
		}
	case *ast.ExprStmt:
		if ta, ok := assign.X.(*ast.TypeAssertExpr); ok {
			a.checkExpr(ta.X, child)
		} else {
			a.checkExpr(assign.X, child)
		}
	}
	if s.Body == nil {
		return
	}
	for _, item := range s.Body.List {
		cc, ok := item.(*ast.CaseClause)
		if !ok {
			continue
		}
		clause := newScriptScope(child)
		if switchName != "" {
			t := unknownPolicyType
			if len(cc.List) == 1 {
				if resolved := a.resolveTypeExpr(cc.List[0], child); resolved != nil {
					t = resolved
				}
			}
			clause.setVar(switchName, t)
		}
		a.checkBlock(cc.Body, newScriptScope(clause))
	}
}

func (a *scriptAnalyzer) evalValueList(values []ast.Expr, sc *scriptScope) []*policyType {
	if len(values) == 0 {
		return nil
	}
	if len(values) == 1 {
		return a.checkExpr(values[0], sc)
	}
	out := make([]*policyType, 0, len(values))
	for _, value := range values {
		out = append(out, firstPolicyType(a.checkExpr(value, sc)))
	}
	return out
}

func firstPolicyType(types []*policyType) *policyType {
	if len(types) > 0 && types[0] != nil {
		return types[0]
	}
	return unknownPolicyType
}

func valueAt(types []*policyType, i int) *policyType {
	if i < len(types) && types[i] != nil {
		return types[i]
	}
	return unknownPolicyType
}

func (a *scriptAnalyzer) checkExpr(expr ast.Expr, sc *scriptScope) []*policyType {
	if a.err != nil || expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *ast.BasicLit:
		return []*policyType{otherPolicyType}
	case *ast.Ident:
		if sc != nil {
			if t, ok := sc.lookupVar(e.Name); ok {
				return []*policyType{t}
			}
			if t, ok := sc.lookupType(e.Name); ok {
				return []*policyType{t}
			}
		}
		if t, ok := a.pkgVars[e.Name]; ok {
			return []*policyType{t}
		}
		if ft, ok := a.funcs[e.Name]; ok {
			return []*policyType{ft}
		}
		if t := a.resolveNamed(e.Name); t != nil {
			return []*policyType{t}
		}
		if path, ok := a.imports[e.Name]; ok {
			return []*policyType{{kind: policyPackage, pkgPath: path}}
		}
		if a.dotOS {
			switch e.Name {
			case "File":
				return []*policyType{osFilePolicyType}
			case "Stdin", "Stdout", "Stderr":
				return []*policyType{pointerTo(osFilePolicyType)}
			case "Open", "OpenFile", "Create", "CreateTemp":
				return []*policyType{funcType(pointerTo(osFilePolicyType), otherPolicyType)}
			case "NewFile":
				return []*policyType{funcType(pointerTo(osFilePolicyType))}
			case "Chdir":
				return []*policyType{funcType(otherPolicyType)}
			}
		}
		switch e.Name {
		case "true", "false", "nil", "iota":
			return []*policyType{otherPolicyType}
		case "len", "cap", "append", "copy", "delete", "make", "new", "panic", "recover", "print", "println", "min", "max", "clear":
			return []*policyType{funcType(unknownPolicyType)}
		}
		return []*policyType{unknownPolicyType}
	case *ast.ParenExpr:
		return a.checkExpr(e.X, sc)
	case *ast.SelectorExpr:
		return a.checkSelector(e, sc)
	case *ast.CallExpr:
		if conv := a.resolveTypeExpr(e.Fun, sc); conv != nil {
			for _, arg := range e.Args {
				a.checkExpr(arg, sc)
			}
			return []*policyType{conv}
		}
		funs := a.checkExpr(e.Fun, sc)
		for _, arg := range e.Args {
			a.checkExpr(arg, sc)
		}
		if a.err != nil {
			return nil
		}
		ft := firstPolicyType(funs)
		if ft.kind == policyFunc {
			if len(ft.results) == 0 {
				return []*policyType{otherPolicyType}
			}
			return ft.results
		}
		return []*policyType{unknownPolicyType}
	case *ast.StarExpr:
		t := firstPolicyType(a.checkExpr(e.X, sc))
		if t.kind == policyPointer {
			return []*policyType{t.elem}
		}
		return []*policyType{unknownPolicyType}
	case *ast.UnaryExpr:
		t := firstPolicyType(a.checkExpr(e.X, sc))
		if e.Op == token.AND {
			return []*policyType{pointerTo(t)}
		}
		return []*policyType{otherPolicyType}
	case *ast.BinaryExpr:
		a.checkExpr(e.X, sc)
		a.checkExpr(e.Y, sc)
		return []*policyType{otherPolicyType}
	case *ast.IndexExpr:
		t := firstPolicyType(a.checkExpr(e.X, sc))
		a.checkExpr(e.Index, sc)
		switch {
		case t.kind == policySlice || t.kind == policyMap:
			return []*policyType{t.elem}
		case t.kind == policyPointer && t.elem != nil && (t.elem.kind == policySlice || t.elem.kind == policyMap):
			return []*policyType{t.elem.elem}
		default:
			return []*policyType{unknownPolicyType}
		}
	case *ast.IndexListExpr:
		for _, index := range e.Indices {
			a.checkExpr(index, sc)
		}
		return a.checkExpr(e.X, sc)
	case *ast.SliceExpr:
		t := firstPolicyType(a.checkExpr(e.X, sc))
		a.checkExpr(e.Low, sc)
		a.checkExpr(e.High, sc)
		a.checkExpr(e.Max, sc)
		return []*policyType{t}
	case *ast.TypeAssertExpr:
		a.checkExpr(e.X, sc)
		if e.Type != nil {
			if t := a.resolveTypeExpr(e.Type, sc); t != nil {
				return []*policyType{t}
			}
		}
		return []*policyType{unknownPolicyType}
	case *ast.CompositeLit:
		var t *policyType
		if e.Type != nil {
			t = a.resolveTypeExpr(e.Type, sc)
		}
		for _, elt := range e.Elts {
			a.checkExpr(elt, sc)
		}
		if t == nil {
			t = unknownPolicyType
		}
		return []*policyType{t}
	case *ast.KeyValueExpr:
		a.checkExpr(e.Key, sc)
		a.checkExpr(e.Value, sc)
		return []*policyType{otherPolicyType}
	case *ast.FuncLit:
		ft := a.funcSignature(e.Type, sc)
		child := newScriptScope(sc)
		a.bindFuncLitFields(e.Type, child, sc)
		a.checkBlock(e.Body.List, child)
		return []*policyType{ft}
	case *ast.Ellipsis:
		a.checkExpr(e.Elt, sc)
		return []*policyType{unknownPolicyType}
	}
	return []*policyType{unknownPolicyType}
}

func (a *scriptAnalyzer) checkSelector(sel *ast.SelectorExpr, sc *scriptScope) []*policyType {
	recv := a.resolveTypeExpr(sel.X, sc)
	if recv == nil {
		recv = firstPolicyType(a.checkExpr(sel.X, sc))
	}
	if a.err != nil {
		return nil
	}
	if sel.Sel.Name == "Chdir" {
		if recv.kind == policyPackage && recv.pkgPath == "os" {
			return []*policyType{funcType(otherPolicyType)}
		}
		if a.chdirSelection(recv, make(map[*policyType]bool)) != chdirSafe {
			a.fail(sel.Pos())
			return nil
		}
		return []*policyType{a.memberType(recv, "Chdir", make(map[*policyType]bool))}
	}
	return []*policyType{a.memberType(recv, sel.Sel.Name, make(map[*policyType]bool))}
}

const (
	chdirUnsafe = iota
	chdirSafe
)

func (a *scriptAnalyzer) chdirSelection(t *policyType, seen map[*policyType]bool) int {
	if t == nil || seen[t] {
		return chdirUnsafe
	}
	switch t.kind {
	case policyPointer:
		if t.elem == nil {
			return chdirUnsafe
		}
		return a.chdirSelection(t.elem, seen)
	case policyStruct, policyOther:
		if _, ok := t.fields["Chdir"]; ok {
			return chdirSafe
		}
		if _, ok := t.methods["Chdir"]; ok {
			return chdirSafe
		}
		if t.kind == policyStruct && len(t.embedded) > 0 {
			seen[t] = true
			defer delete(seen, t)
			for _, embedded := range t.embedded {
				if a.chdirSelection(embedded, seen) != chdirSafe {
					return chdirUnsafe
				}
			}
			return chdirSafe
		}
	}
	return chdirUnsafe
}

func (a *scriptAnalyzer) memberType(t *policyType, name string, seen map[*policyType]bool) *policyType {
	if t == nil || seen[t] {
		return unknownPolicyType
	}
	switch t.kind {
	case policyPackage:
		return osPackageMember(t.pkgPath, name)
	case policyPointer:
		if t.elem == nil {
			return unknownPolicyType
		}
		return a.memberType(t.elem, name, seen)
	case policyStruct, policyOther:
		if field, ok := t.fields[name]; ok {
			return field
		}
		if method, ok := t.methods[name]; ok {
			return method
		}
		if t.kind == policyStruct {
			seen[t] = true
			defer delete(seen, t)
			for _, embedded := range t.embedded {
				if member := a.memberType(embedded, name, seen); member != unknownPolicyType {
					return member
				}
			}
		}
	}
	return unknownPolicyType
}

func osPackageMember(path, name string) *policyType {
	if path != "os" {
		return unknownPolicyType
	}
	switch name {
	case "File":
		return osFilePolicyType
	case "Stdin", "Stdout", "Stderr":
		return pointerTo(osFilePolicyType)
	case "Open", "OpenFile", "Create", "CreateTemp":
		return funcType(pointerTo(osFilePolicyType), otherPolicyType)
	case "NewFile":
		return funcType(pointerTo(osFilePolicyType))
	case "Chdir":
		return funcType(otherPolicyType)
	}
	return unknownPolicyType
}
