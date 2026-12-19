// Package scriptfs gives interpreted build.go/plugin code script-relative
// file IO semantics.
package scriptfs

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/traefik/yaegi/interp"

	iexec "github.com/spock2300/vmake/internal/exec"
	internalfs "github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/scriptwatch"
)

type ScriptFS struct {
	mu       sync.Mutex
	dirs     []string
	base     string
	baseFunc func() string
}

func New(base string) *ScriptFS {
	return &ScriptFS{base: base}
}

// Base returns the directory relative paths resolve against.
func (s *ScriptFS) Base() string {
	s.mu.Lock()
	if n := len(s.dirs); n > 0 {
		dir := s.dirs[n-1]
		s.mu.Unlock()
		return dir
	}
	baseFunc, base := s.baseFunc, s.base
	s.mu.Unlock()
	if baseFunc != nil {
		return baseFunc()
	}
	return base
}

func (s *ScriptFS) SetBaseFunc(fn func() string) {
	s.mu.Lock()
	s.baseFunc = fn
	s.mu.Unlock()
}

// WithDir scopes the script base to dir without changing the process cwd.
func (s *ScriptFS) WithDir(dir string, fn func()) {
	if dir == "" {
		fn()
		return
	}
	s.mu.Lock()
	s.dirs = append(s.dirs, dir)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.dirs = s.dirs[:len(s.dirs)-1]
		s.mu.Unlock()
	}()
	fn()
}

func (s *ScriptFS) resolve(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(s.Base(), p)
}

// Exports returns yaegi symbol overrides for "os", "os/exec" and
// "path/filepath". A later i.Use of these entries replaces the stdlib
// bindings (interp.Use merges by import path + symbol name).
func (s *ScriptFS) Exports() interp.Exports {
	return interp.Exports{
		"os/os": {
			"Open":       reflect.ValueOf(s.open),
			"OpenFile":   reflect.ValueOf(s.openFile),
			"Create":     reflect.ValueOf(s.create),
			"ReadFile":   reflect.ValueOf(s.readFile),
			"WriteFile":  reflect.ValueOf(s.writeFile),
			"Stat":       reflect.ValueOf(s.stat),
			"Lstat":      reflect.ValueOf(s.lstat),
			"Mkdir":      reflect.ValueOf(s.mkdir),
			"MkdirAll":   reflect.ValueOf(s.mkdirAll),
			"Remove":     reflect.ValueOf(s.remove),
			"RemoveAll":  reflect.ValueOf(s.removeAll),
			"Rename":     reflect.ValueOf(s.rename),
			"ReadDir":    reflect.ValueOf(s.readDir),
			"Getwd":      reflect.ValueOf(s.getwd),
			"Chdir":      reflect.ValueOf(s.chdir),
			"Exit":       reflect.ValueOf(denyExit),
			"TempDir":    reflect.ValueOf(s.tempDir),
			"CreateTemp": reflect.ValueOf(s.createTemp),
			"MkdirTemp":  reflect.ValueOf(s.mkdirTemp),
			"Symlink":    reflect.ValueOf(s.symlink),
		},
		"os/exec/exec": {
			"Cmd":            reflect.ValueOf((*exec.Cmd)(nil)),
			"Error":          reflect.ValueOf((*exec.Error)(nil)),
			"ExitError":      reflect.ValueOf((*exec.ExitError)(nil)),
			"ErrNotFound":    reflect.ValueOf(exec.ErrNotFound),
			"LookPath":       reflect.ValueOf(exec.LookPath),
			"Command":        reflect.ValueOf(s.command),
			"CommandContext": reflect.ValueOf(s.commandContext),
		},
		"path/filepath/filepath": {
			"Walk":    reflect.ValueOf(s.walk),
			"WalkDir": reflect.ValueOf(s.walkDir),
		},
		"log/log": {
			"Default":       reflect.ValueOf(scriptLogDefault),
			"New":           reflect.ValueOf(scriptLogNew),
			"Fatal":         reflect.ValueOf(scriptLogFatal),
			"Fatalf":        reflect.ValueOf(scriptLogFatalf),
			"Fatalln":       reflect.ValueOf(scriptLogFatalln),
			"Flags":         reflect.ValueOf(log.Flags),
			"LUTC":          reflect.ValueOf(log.LUTC),
			"Ldate":         reflect.ValueOf(log.Ldate),
			"Llongfile":     reflect.ValueOf(log.Llongfile),
			"Lmicroseconds": reflect.ValueOf(log.Lmicroseconds),
			"Lmsgprefix":    reflect.ValueOf(log.Lmsgprefix),
			"Lshortfile":    reflect.ValueOf(log.Lshortfile),
			"LstdFlags":     reflect.ValueOf(log.LstdFlags),
			"Ltime":         reflect.ValueOf(log.Ltime),
			"Output":        reflect.ValueOf(log.Output),
			"Panic":         reflect.ValueOf(log.Panic),
			"Panicf":        reflect.ValueOf(log.Panicf),
			"Panicln":       reflect.ValueOf(log.Panicln),
			"Prefix":        reflect.ValueOf(log.Prefix),
			"Print":         reflect.ValueOf(log.Print),
			"Printf":        reflect.ValueOf(log.Printf),
			"Println":       reflect.ValueOf(log.Println),
			"SetFlags":      reflect.ValueOf(log.SetFlags),
			"SetOutput":     reflect.ValueOf(log.SetOutput),
			"SetPrefix":     reflect.ValueOf(log.SetPrefix),
			"Writer":        reflect.ValueOf(log.Writer),
			"Logger":        reflect.ValueOf((*scriptLogger)(nil)),
		},
	}
}

type scriptLogger struct {
	logger *log.Logger
}

func scriptLogDefault() *scriptLogger {
	return &scriptLogger{logger: log.Default()}
}

func scriptLogNew(out io.Writer, prefix string, flag int) *scriptLogger {
	return &scriptLogger{logger: log.New(out, prefix, flag)}
}

func scriptLogFatal(v ...any)                 { scriptLogDefault().Fatal(v...) }
func scriptLogFatalf(format string, v ...any) { scriptLogDefault().Fatalf(format, v...) }
func scriptLogFatalln(v ...any)               { scriptLogDefault().Fatalln(v...) }

func (l *scriptLogger) deny(op, message string) {
	if l != nil && l.logger != nil {
		_ = l.logger.Output(2, message)
	}
	panic(fmt.Errorf("%s is not allowed in vmake scripts (including read-only inspection): %s; return an error from the callback instead", op, message))
}

func (l *scriptLogger) Fatal(v ...any) { l.deny("log.Logger.Fatal", fmt.Sprint(v...)) }
func (l *scriptLogger) Fatalf(format string, v ...any) {
	l.deny("log.Logger.Fatalf", fmt.Sprintf(format, v...))
}
func (l *scriptLogger) Fatalln(v ...any) {
	l.deny("log.Logger.Fatalln", strings.TrimSuffix(fmt.Sprintln(v...), "\n"))
}
func (l *scriptLogger) Flags() int                           { return l.logger.Flags() }
func (l *scriptLogger) Output(calldepth int, s string) error { return l.logger.Output(calldepth+1, s) }
func (l *scriptLogger) Panic(v ...any)                       { l.logger.Panic(v...) }
func (l *scriptLogger) Panicf(format string, v ...any)       { l.logger.Panicf(format, v...) }
func (l *scriptLogger) Panicln(v ...any)                     { l.logger.Panicln(v...) }
func (l *scriptLogger) Prefix() string                       { return l.logger.Prefix() }
func (l *scriptLogger) Print(v ...any)                       { l.logger.Print(v...) }
func (l *scriptLogger) Printf(format string, v ...any)       { l.logger.Printf(format, v...) }
func (l *scriptLogger) Println(v ...any)                     { l.logger.Println(v...) }
func (l *scriptLogger) SetFlags(flag int)                    { l.logger.SetFlags(flag) }
func (l *scriptLogger) SetOutput(w io.Writer)                { l.logger.SetOutput(w) }
func (l *scriptLogger) SetPrefix(prefix string)              { l.logger.SetPrefix(prefix) }
func (l *scriptLogger) Writer() io.Writer                    { return l.logger.Writer() }

func (s *ScriptFS) open(name string) (*os.File, error) { return os.Open(s.resolve(name)) }
func (s *ScriptFS) openFile(name string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(s.resolve(name), flag, perm)
}
func (s *ScriptFS) create(name string) (*os.File, error) {
	return os.Create(s.resolve(name))
}
func (s *ScriptFS) readFile(name string) ([]byte, error) { return os.ReadFile(s.resolve(name)) }
func (s *ScriptFS) writeFile(name string, data []byte, perm os.FileMode) error {
	return os.WriteFile(s.resolve(name), data, perm)
}
func (s *ScriptFS) stat(name string) (os.FileInfo, error)  { return os.Stat(s.resolve(name)) }
func (s *ScriptFS) lstat(name string) (os.FileInfo, error) { return os.Lstat(s.resolve(name)) }
func (s *ScriptFS) mkdir(name string, perm os.FileMode) error {
	return os.Mkdir(s.resolve(name), perm)
}
func (s *ScriptFS) mkdirAll(name string, perm os.FileMode) error {
	return os.MkdirAll(s.resolve(name), perm)
}
func (s *ScriptFS) remove(name string) error {
	return os.Remove(s.resolve(name))
}
func (s *ScriptFS) removeAll(path string) error {
	return os.RemoveAll(s.resolve(path))
}
func (s *ScriptFS) rename(oldpath, newpath string) error {
	return os.Rename(s.resolve(oldpath), s.resolve(newpath))
}
func (s *ScriptFS) symlink(oldname, newname string) error {
	return internalfs.Symlink(oldname, s.resolve(newname))
}
func (s *ScriptFS) readDir(name string) ([]os.DirEntry, error) { return os.ReadDir(s.resolve(name)) }

func (s *ScriptFS) getwd() (string, error) { return s.Base(), nil }

func denyExit(code int) {
	panic(fmt.Errorf("os.Exit(%d) is not allowed in vmake scripts; return an error from the callback or panic with the cause", code))
}

func (s *ScriptFS) chdir(string) error {
	return fmt.Errorf("os.Chdir is not allowed in interpreted scripts; use absolute paths or ctx.RunIn(dir, ...)")
}

func (s *ScriptFS) tempDir() string { return os.TempDir() }

func (s *ScriptFS) createTemp(dir, pattern string) (*os.File, error) {
	return os.CreateTemp(s.resolve(dir), pattern)
}

func (s *ScriptFS) mkdirTemp(dir, pattern string) (string, error) {
	return os.MkdirTemp(s.resolve(dir), pattern)
}

func (s *ScriptFS) command(name string, args ...string) *exec.Cmd {
	return s.commandContext(context.Background(), name, args...)
}

func (s *ScriptFS) commandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	watch := scriptwatch.Context()
	if ctx.Done() == nil {
		ctx = watch
	} else if watch.Done() != nil {
		combined, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(watch, cancel)
		context.AfterFunc(combined, func() { stop() })
		ctx = combined
	}
	cmd := iexec.CommandContext(ctx, name, args...)
	cmd.Dir = s.Base()
	return cmd
}

func (s *ScriptFS) walk(root string, fn filepath.WalkFunc) error {
	return filepath.Walk(s.resolve(root), fn)
}

func (s *ScriptFS) walkDir(root string, fn fs.WalkDirFunc) error {
	return filepath.WalkDir(s.resolve(root), fn)
}
