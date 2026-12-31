package buildscript

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/traefik/yaegi/interp"

	"github.com/spock2300/vmake/internal/gosrc"
	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/internal/scriptfs"
	"github.com/spock2300/vmake/internal/yaegibase"
	"github.com/spock2300/vmake/pkg/api"
)

var ErrNoEntryPoint = errors.New("build script has no Main function")

func yaegiExports(readOnly bool) interp.Exports {
	var apiSyms map[string]reflect.Value
	if readOnly {
		apiSyms = api.BindReadOnlyYaegiSymbols()
	} else {
		apiSyms = api.YaegiSymbols()
	}
	return interp.Exports{
		"github.com/spock2300/vmake/pkg/api/api": apiSyms,
	}
}

type ScriptTrustChecker func(src Source) error

// PackageLoadTiming records the host-side and Yaegi phase durations for loading
// and initializing a single build.go package.
type PackageLoadTiming struct {
	Package     string
	ImportCheck time.Duration
	Digest      time.Duration
	Compile     time.Duration
	Main        time.Duration
}

// Session shares compiled pure-Go script.module helper packages, AST canonical
// digests, and directory import scans across build.go loads within a single
// workspace resolution pass while isolating each build.go's entry package
// scope, moduleFS allowlist, and script-relative directory base.
type Session struct {
	mu          sync.Mutex
	shards      []*interpShard
	dirCache    map[string]*cachedDirScan
	digestCache map[string][]byte
	timings     []PackageLoadTiming
	nextEntryID uint64
}

type interpShard struct {
	readOnly bool
	stdout   io.Writer
	retired  bool
	goPath   string
	moduleFS *dynamicWhitelistModuleFS
	scriptFS *scriptfs.ScriptFS
	interp   *interp.Interpreter
	mounted  map[string]ScriptModuleInfo
}

func NewSession() *Session {
	return &Session{
		dirCache:    make(map[string]*cachedDirScan),
		digestCache: make(map[string][]byte),
	}
}

// ReleaseLoadCaches drops transient AST parse/digest buffers and shard handles
// once a dependency resolution pass finishes, so LoadedWorkspace does not pin
// intermediate source caches across later build or interactive config phases.
func (s *Session) ReleaseLoadCaches() {
	if s == nil {
		return
	}
	s.mu.Lock()
	clear(s.dirCache)
	clear(s.digestCache)
	s.shards = nil
	s.mu.Unlock()
}

func (s *Session) LoadTimings() []PackageLoadTiming {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.timings)
}

func (s *Session) HasUnresolvedExternalImports(dir, ownModulePath, ownModuleRoot string) (bool, error) {
	if s == nil {
		return hasUnresolvedExternalImportsCached(dir, ownModulePath, ownModuleRoot, nil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return hasUnresolvedExternalImportsCached(dir, ownModulePath, ownModuleRoot, s.dirCache)
}

func (s *Session) Load(src *Source, trustChecker ScriptTrustChecker) (*api.Package, error) {
	return s.loadWithTrust(src, trustChecker, false, nil)
}

func (s *Session) Inspect(src *Source, trustChecker ScriptTrustChecker) (*api.Package, error) {
	return s.loadWithTrust(src, trustChecker, true, io.Discard)
}

func (s *Session) InspectWithOutput(src *Source, trustChecker ScriptTrustChecker, stdout io.Writer) (*api.Package, error) {
	if stdout == nil {
		stdout = io.Discard
	}
	return s.loadWithTrust(src, trustChecker, true, stdout)
}

func LoadBuildScript(src *Source, trustChecker ScriptTrustChecker) (*api.Package, error) {
	return NewSession().Load(src, trustChecker)
}

func InspectBuildScript(src *Source, trustChecker ScriptTrustChecker) (*api.Package, error) {
	return NewSession().Inspect(src, trustChecker)
}

func InspectBuildScriptWithOutput(src *Source, trustChecker ScriptTrustChecker, stdout io.Writer) (*api.Package, error) {
	return NewSession().InspectWithOutput(src, trustChecker, stdout)
}

func (s *Session) loadWithTrust(src *Source, trustChecker ScriptTrustChecker, readOnly bool, stdout io.Writer) (*api.Package, error) {
	if src == nil {
		return nil, fmt.Errorf("buildscript source is nil")
	}
	if src.IsRemote() && !(src.Link != nil && src.Link.Native) {
		if src.Repo == "" {
			return nil, fmt.Errorf("remote buildscript %q has no repository identity", src.Name)
		}
		if trustChecker == nil {
			return nil, fmt.Errorf("remote buildscript %q has no trust checker", src.Name)
		}
		if err := trustChecker(*src); err != nil {
			return nil, fmt.Errorf("untrusted repository %q: %w", src.Repo, err)
		}
	}
	if s == nil {
		s = NewSession()
	}
	return s.loadBuildScript(src, trustChecker, readOnly, stdout)
}

func shardCompatible(shard *interpShard, readOnly bool, stdout io.Writer, mounted map[string]ScriptModuleInfo) bool {
	if shard == nil || shard.retired || shard.readOnly != readOnly || shard.stdout != stdout {
		return false
	}
	for cid, mod := range mounted {
		if mod.ModulePath == "" {
			continue
		}
		for prevCID, prevMod := range shard.mounted {
			if prevMod.ModulePath == "" {
				continue
			}
			if prevCID == cid {
				if prevMod.ModulePath != mod.ModulePath || filepath.Clean(prevMod.ModuleRoot) != filepath.Clean(mod.ModuleRoot) {
					return false
				}
				continue
			}
			if modulePathsOverlap(prevMod.ModulePath, mod.ModulePath) {
				return false
			}
		}
	}
	return true
}

func virtualScriptGoPath() string {
	vol := filepath.VolumeName(os.TempDir())
	if vol == "" {
		if wd, err := os.Getwd(); err == nil {
			vol = filepath.VolumeName(wd)
		}
	}
	return vol + string(os.PathSeparator) + ".vmake-script-gopath"
}

func hostYaegiBuildTags() []string {
	switch runtime.GOOS {
	case "aix", "android", "darwin", "dragonfly", "freebsd", "illumos", "ios", "linux", "netbsd", "openbsd", "solaris":
		return []string{"unix"}
	default:
		return nil
	}
}

func (s *Session) acquireShard(readOnly bool, stdout io.Writer, mounted map[string]ScriptModuleInfo) (*interpShard, error) {
	for _, shard := range s.shards {
		if shardCompatible(shard, readOnly, stdout, mounted) {
			return shard, nil
		}
	}
	goPath := virtualScriptGoPath()
	moduleFS := &dynamicWhitelistModuleFS{}
	sfs := scriptfs.New("")
	sfs.SetBaseFunc(func() string {
		if dir, err := os.Getwd(); err == nil {
			return dir
		}
		return ""
	})
	interpOpts := interp.Options{
		Stderr:               io.Discard,
		GoPath:               goPath,
		BuildTags:            hostYaegiBuildTags(),
		SourcecodeFilesystem: moduleFS,
	}
	if readOnly {
		interpOpts.Stdout = stdout
	}
	newInterpreter := yaegibase.NewWithOptions
	if readOnly {
		newInterpreter = yaegibase.NewReadOnly
	}
	i, err := newInterpreter(interpOpts, yaegiExports(readOnly), sfs.Exports())
	if err != nil {
		return nil, err
	}
	shard := &interpShard{
		readOnly: readOnly,
		stdout:   stdout,
		goPath:   goPath,
		moduleFS: moduleFS,
		scriptFS: sfs,
		interp:   i,
		mounted:  make(map[string]ScriptModuleInfo),
	}
	s.shards = append(s.shards, shard)
	return shard, nil
}

func (s *Session) retireShardLocked(target *interpShard) {
	if target == nil {
		return
	}
	target.retired = true
	s.shards = slices.DeleteFunc(s.shards, func(sh *interpShard) bool {
		return sh == nil || sh.retired
	})
}

func (s *Session) loadBuildScript(src *Source, trustChecker ScriptTrustChecker, readOnly bool, stdout io.Writer) (_ *api.Package, err error) {
	defer scriptcall.Recover(&err)

	var timing PackageLoadTiming
	if src != nil {
		timing.Package = src.Name
	}

	s.mu.Lock()
	t0 := time.Now()
	checkRes, err := checkScriptImports(*src, trustChecker, s.dirCache)
	timing.ImportCheck = time.Since(t0)
	if err != nil {
		s.timings = append(s.timings, timing)
		s.mu.Unlock()
		return nil, err
	}
	src.Script.ImportedScriptContainers = checkRes.importedContainers
	t1 := time.Now()
	scriptDigest, err := computeScriptDigest(*src, checkRes.rootFiles, checkRes.allowedPkgs, s.digestCache)
	timing.Digest = time.Since(t1)
	if err != nil {
		s.timings = append(s.timings, timing)
		s.mu.Unlock()
		return nil, err
	}

	t2 := time.Now()
	merged, origPkg, err := gosrc.MergeGoFiles(src.Dir, checkRes.rootFiles)
	if err != nil {
		timing.Compile = time.Since(t2)
		s.timings = append(s.timings, timing)
		s.mu.Unlock()
		return nil, fmt.Errorf("merge go files in %s: %w", src.Dir, err)
	}
	if origPkg != "main" {
		timing.Compile = time.Since(t2)
		s.timings = append(s.timings, timing)
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: build script in %s declares package %q, want package main", ErrNoEntryPoint, src.Name, origPkg)
	}

	shard, err := s.acquireShard(readOnly, stdout, checkRes.mountedModules)
	if err != nil {
		timing.Compile = time.Since(t2)
		s.timings = append(s.timings, timing)
		s.mu.Unlock()
		return nil, err
	}

	s.nextEntryID++
	entryPkg := fmt.Sprintf("__vmake_script_%d", s.nextEntryID)
	shard.moduleFS.setScope(shard.goPath, checkRes.allowedPkgs, entryPkg, []byte(merged))
	var evalErr error
	runErr := scriptcall.Run(func() {
		shard.scriptFS.WithDir(src.Dir, func() {
			evalErr = yaegibase.EvalPath(shard.interp, entryPkg)
		})
	})
	shard.moduleFS.setScope("", nil, "", nil)
	if runErr != nil && evalErr == nil {
		evalErr = runErr
	}
	if evalErr != nil {
		timing.Compile = time.Since(t2)
		s.retireShardLocked(shard)
		s.timings = append(s.timings, timing)
		s.mu.Unlock()
		return nil, fmt.Errorf("yaegi eval %s: %w", src.Name, evalErr)
	}

	for cid, mod := range checkRes.mountedModules {
		if mod.ModulePath != "" {
			shard.mounted[cid] = mod
		}
	}

	v, hasMain := shard.interp.Symbols(entryPkg)[entryPkg]["Main"]
	timing.Compile = time.Since(t2)
	if !hasMain || !v.IsValid() {
		s.timings = append(s.timings, timing)
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: yaegi lookup Main in %s", ErrNoEntryPoint, src.Name)
	}
	s.mu.Unlock()

	mainFunc, ok := v.Interface().(func(*api.Package))
	if !ok {
		s.mu.Lock()
		s.timings = append(s.timings, timing)
		s.mu.Unlock()
		return nil, fmt.Errorf("yaegi: Main in %s has wrong signature: %T", src.Name, v.Interface())
	}

	pkg := api.NewPackage()
	if readOnly {
		api.BindScriptDirScope(pkg, shard.scriptFS.WithDir)
		api.BindScriptReadOnly(pkg, true)
	}
	tMain := time.Now()
	initErr := api.BindInitScriptPackage(pkg, src.Name, src.Dir, scriptDigest, checkRes.boundModules, mainFunc)
	timing.Main = time.Since(tMain)
	s.mu.Lock()
	s.timings = append(s.timings, timing)
	s.mu.Unlock()
	if initErr != nil {
		return nil, initErr
	}

	return pkg, nil
}
