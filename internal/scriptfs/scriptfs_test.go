package scriptfs

import (
	"context"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spock2300/vmake/internal/scriptwatch"
)

func TestResolve(t *testing.T) {
	// "/abs/data.txt" is only absolute on Unix; Windows needs a volume.
	absPath := "/abs/data.txt"
	if runtime.GOOS == "windows" {
		absPath = `C:\abs\data.txt`
	}
	s := New("/p/pkg")
	cases := []struct{ in, want string }{
		{"data.txt", "/p/pkg/data.txt"},
		{"sub/data.txt", "/p/pkg/sub/data.txt"},
		{absPath, absPath},
		{"", ""},
		{"../x", "/p/x"},
	}
	for _, c := range cases {
		if got := s.resolve(c.in); got != filepath.FromSlash(c.want) {
			t.Errorf("resolve(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestWrappedFileOpsAreScriptRelative(t *testing.T) {
	base := t.TempDir()
	os.WriteFile(filepath.Join(base, "in.txt"), []byte("hello"), 0644)
	s := New(base)

	data, err := s.readFile("in.txt")
	if err != nil || string(data) != "hello" {
		t.Fatalf("readFile = %q, %v", data, err)
	}
	if err := s.writeFile("out.txt", []byte("world"), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(base, "out.txt"))
	if err != nil || string(got) != "world" {
		t.Fatalf("writeFile landed at %q: %s, %v", filepath.Join(base, "out.txt"), got, err)
	}
	if _, err := s.stat("in.txt"); err != nil {
		t.Errorf("stat relative: %v", err)
	}
	entries, err := s.readDir(".")
	if err != nil || len(entries) != 2 {
		t.Errorf("readDir(.) = %d entries, %v", len(entries), err)
	}
	if err := s.mkdirAll("nested/deep", 0755); err != nil {
		t.Errorf("mkdirAll: %v", err)
	}
	if info, err := s.stat("nested/deep"); err != nil || !info.IsDir() {
		t.Errorf("mkdirAll nested stat: %v", err)
	}
}

func TestGetwdAndChdir(t *testing.T) {
	s := New("/p/pkg")
	wd, err := s.getwd()
	if err != nil || wd != "/p/pkg" {
		t.Errorf("getwd = %q, %v", wd, err)
	}
	if err := s.chdir("/tmp"); err == nil {
		t.Error("chdir should be rejected in interpreted scripts")
	}
}

func TestCommandDirDefaultsToBase(t *testing.T) {
	s := New("/p/pkg")
	cmd := s.command("echo", "hi")
	if cmd.Dir != "/p/pkg" {
		t.Errorf("cmd.Dir = %q, want %q", cmd.Dir, "/p/pkg")
	}
}

func TestWalkRootIsScriptRelative(t *testing.T) {
	base := t.TempDir()
	os.WriteFile(filepath.Join(base, "a.txt"), []byte("x"), 0644)
	os.MkdirAll(filepath.Join(base, "sub"), 0755)
	os.WriteFile(filepath.Join(base, "sub", "b.txt"), []byte("y"), 0644)
	s := New(base)

	var files []string
	err := s.walk(".", func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			files = append(files, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Errorf("walk found %v, want 2 files", files)
	}
}

func TestScriptLoggerFatalPanicsWithoutExit(t *testing.T) {
	logger := scriptLogNew(io.Discard, "", 0)
	for name, call := range map[string]func(){
		"Fatal":   func() { logger.Fatal("boom") },
		"Fatalf":  func() { logger.Fatalf("boom %d", 1) },
		"Fatalln": func() { logger.Fatalln("boom") },
	} {
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			call()
		}()
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "not allowed") || !strings.Contains(err.Error(), "boom") {
			t.Errorf("%s recovered %v", name, recovered)
		}
	}
}

func TestExportsShape(t *testing.T) {
	s := New("/p")
	exports := s.Exports()
	for _, path := range []string{"os/os", "os/exec/exec", "path/filepath/filepath", "log/log"} {
		if _, ok := exports[path]; !ok {
			t.Errorf("exports missing %s", path)
		}
	}
	if _, found := exports["syscall/syscall"]; found {
		t.Error("unexpected syscall exports")
	}
	cmd := s.commandContext(t.Context(), "tool")
	if cmd.Dir != s.Base() {
		t.Errorf("CommandContext.Dir=%q", cmd.Dir)
	}
	osSyms := exports["os/os"]
	for _, name := range []string{"Open", "OpenFile", "Create", "ReadFile", "WriteFile",
		"Stat", "Lstat", "Mkdir", "MkdirAll", "MkdirTemp", "Remove", "RemoveAll", "Rename",
		"Symlink", "ReadDir", "Getwd", "Chdir", "TempDir", "CreateTemp", "Exit"} {
		if _, ok := osSyms[name]; !ok {
			t.Errorf("os exports missing %s", name)
		}
	}
}

func TestWithDirScopesBaseWithoutChangingProcessDirectory(t *testing.T) {
	before, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	s := New("/base")
	outer := filepath.Join(t.TempDir(), "outer")
	inner := filepath.Join(t.TempDir(), "inner")
	s.WithDir(outer, func() {
		if got := s.Base(); got != outer {
			t.Errorf("Base() = %q, want %q", got, outer)
		}
		s.WithDir(inner, func() {
			if got := s.Base(); got != inner {
				t.Errorf("nested Base() = %q, want %q", got, inner)
			}
		})
		if got := s.Base(); got != outer {
			t.Errorf("restored Base() = %q, want %q", got, outer)
		}
	})
	if got := s.Base(); got != "/base" {
		t.Errorf("final Base() = %q, want /base", got)
	}
	if after, err := os.Getwd(); err != nil || after != before {
		t.Fatalf("WithDir changed process cwd from %q to %q: %v", before, after, err)
	}
}

func TestWrappedFileOperationsCoverAllBindings(t *testing.T) {
	base := t.TempDir()
	s := New("")
	called := false
	s.SetBaseFunc(func() string {
		called = true
		return base
	})
	if got := s.Base(); got != base || !called {
		t.Fatalf("SetBaseFunc Base() = %q, called=%v, want %q", got, called, base)
	}

	f, err := s.create("created.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("one"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	f, err = s.open("created.txt")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	f, err = s.openFile("created.txt", os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("-two"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if got, err := s.readFile("created.txt"); err != nil || string(got) != "one-two" {
		t.Fatalf("readFile after create/openFile = %q, %v", got, err)
	}
	if err := s.mkdir("dir", 0755); err != nil {
		t.Fatal(err)
	}
	if info, err := s.lstat("dir"); err != nil || !info.IsDir() {
		t.Fatalf("lstat dir = %v, %v", info, err)
	}
	if _, err := s.lstat("dir/missing"); err == nil {
		t.Fatal("lstat missing path succeeded")
	}
	if err := s.mkdirAll("dir/sub/deep", 0755); err != nil {
		t.Fatal(err)
	}
	if err := s.rename("created.txt", "dir/moved.txt"); err != nil {
		t.Fatal(err)
	}
	linkCreated := false
	if err := s.symlink("moved.txt", "dir/link"); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatalf("symlink: %v", err)
		}
	} else {
		linkCreated = true
		if info, err := s.lstat("dir/link"); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("lstat symlink = %v, %v", info, err)
		}
	}
	if err := s.writeFile("extra.txt", []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := s.remove("extra.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.stat("extra.txt"); !os.IsNotExist(err) {
		t.Fatalf("remove left extra.txt: %v", err)
	}
	if linkCreated {
		if err := s.remove("dir/link"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.removeAll("dir"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.stat("dir"); !os.IsNotExist(err) {
		t.Fatalf("removeAll left dir: %v", err)
	}

	if got := s.tempDir(); got != os.TempDir() {
		t.Fatalf("tempDir = %q, want %q", got, os.TempDir())
	}
	if err := s.mkdir("scratch", 0755); err != nil {
		t.Fatal(err)
	}
	tf, err := s.createTemp("scratch", "file-*")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(tf.Name()) != filepath.Join(base, "scratch") {
		t.Fatalf("createTemp placed file at %s", tf.Name())
	}
	tf.Close()
	td, err := s.mkdirTemp("scratch", "dir-*")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(td) != filepath.Join(base, "scratch") {
		t.Fatalf("mkdirTemp placed dir at %s", td)
	}
	if err := s.writeFile("scratch/walk.txt", []byte("w"), 0644); err != nil {
		t.Fatal(err)
	}
	visited := 0
	if err := s.walkDir("scratch", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		visited++
		return nil
	}); err != nil || visited == 0 {
		t.Fatalf("walkDir visited=%d err=%v", visited, err)
	}
	s.WithDir("", func() {
		if s.Base() != base && s.baseFunc == nil {
			t.Fatal("empty WithDir changed base")
		}
	})
}

func TestScriptLoggerMethodsCoverAllBindings(t *testing.T) {
	previous := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(previous)

	for name, call := range map[string]func(){
		"Fatal":   func() { scriptLogFatal("top", 1) },
		"Fatalf":  func() { scriptLogFatalf("top %d", 1) },
		"Fatalln": func() { scriptLogFatalln("top", 2) },
	} {
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			call()
		}()
		err, ok := recovered.(error)
		if !ok || !strings.Contains(err.Error(), "not allowed") || !strings.Contains(err.Error(), "top") {
			t.Errorf("top-level %s recovered %v", name, recovered)
		}
	}

	logger := scriptLogNew(io.Discard, "prefix ", log.LstdFlags)
	logger.SetPrefix("p ")
	if logger.Prefix() != "p " {
		t.Fatalf("Prefix = %q", logger.Prefix())
	}
	logger.SetFlags(0)
	if logger.Flags() != 0 {
		t.Fatalf("Flags = %d", logger.Flags())
	}
	logger.SetOutput(io.Discard)
	if logger.Writer() == nil {
		t.Fatal("Writer is nil")
	}
	logger.Print("print")
	logger.Printf("printf %d", 1)
	logger.Println("println")
	if err := logger.Output(1, "output"); err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func(){
		"Panic":   func() { logger.Panic("panic") },
		"Panicf":  func() { logger.Panicf("panic %d", 1) },
		"Panicln": func() { logger.Panicln("panic") },
	} {
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			call()
		}()
		if recovered == nil {
			t.Errorf("%s did not panic", name)
		}
	}
}

func TestCommandContextCombinesWatchdogAndContext(t *testing.T) {
	stop := scriptwatch.Start(func() time.Duration { return 0 }, func(*scriptwatch.Failure) {})
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := New(t.TempDir())
	cmd := s.command("tool", "arg")
	if cmd.Dir != s.Base() {
		t.Fatalf("command Dir = %q", cmd.Dir)
	}
	cmd = s.commandContext(ctx, "tool")
	if cmd.Dir != s.Base() {
		t.Fatalf("commandContext Dir=%q", cmd.Dir)
	}
}
