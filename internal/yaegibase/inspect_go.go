package yaegibase

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"text/scanner"
)

type inspectionScanner struct {
	Error       func(*inspectionScanner, string)
	ErrorCount  int
	Mode        uint
	Whitespace  uint64
	IsIdentRune func(ch rune, i int) bool
	scanner.Position
	inner       scanner.Scanner
	initialized bool
}

func (s *inspectionScanner) Init(src io.Reader) *inspectionScanner {
	filename := s.Position.Filename
	s.inner = scanner.Scanner{}
	s.inner.Position.Filename = filename
	s.inner.Init(src)
	s.Error = nil
	s.ErrorCount = 0
	s.Mode = s.inner.Mode
	s.Whitespace = s.inner.Whitespace
	s.Position = s.inner.Position
	s.initialized = true
	return s
}

func (s *inspectionScanner) prepare() {
	s.inner.Error = func(_ *scanner.Scanner, msg string) {
		s.ErrorCount = s.inner.ErrorCount
		if s.Error != nil {
			s.Error(s, msg)
		}
	}
	s.inner.Mode = s.Mode
	s.inner.Whitespace = s.Whitespace
	s.inner.IsIdentRune = s.IsIdentRune
	s.inner.Position.Filename = s.Position.Filename
}

func (s *inspectionScanner) sync() {
	s.Position = s.inner.Position
	s.ErrorCount = s.inner.ErrorCount
}

func (s *inspectionScanner) Next() rune {
	s.prepare()
	ch := s.inner.Next()
	s.sync()
	return ch
}

func (s *inspectionScanner) Peek() rune {
	s.prepare()
	ch := s.inner.Peek()
	s.sync()
	return ch
}

func (s *inspectionScanner) Pos() scanner.Position {
	s.prepare()
	return s.inner.Pos()
}

func (s *inspectionScanner) Scan() rune {
	s.prepare()
	tok := s.inner.Scan()
	s.sync()
	return tok
}

func (s *inspectionScanner) TokenText() string {
	return s.inner.TokenText()
}

func inspectionParseFile(fset *token.FileSet, filename string, src any, mode parser.Mode) (*ast.File, error) {
	if mode&parser.Trace != 0 {
		panic(inspectionDenied("go/parser.Trace mode"))
	}
	return parser.ParseFile(fset, filename, src, mode)
}

func inspectionParseExprFrom(fset *token.FileSet, filename string, src any, mode parser.Mode) (ast.Expr, error) {
	if mode&parser.Trace != 0 {
		panic(inspectionDenied("go/parser.Trace mode"))
	}
	return parser.ParseExprFrom(fset, filename, src, mode)
}

func inspectionParseDir(fset *token.FileSet, path string, filter func(fs.FileInfo) bool, mode parser.Mode) (map[string]*ast.Package, error) {
	if mode&parser.Trace != 0 {
		panic(inspectionDenied("go/parser.Trace mode"))
	}
	return parser.ParseDir(fset, path, filter, mode)
}
