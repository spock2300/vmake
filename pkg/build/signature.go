package build

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/spock2300/vmake/internal/envsig"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/internal/jsonio"
)

// actionRecordVersion versions the on-disk action record and the signatures
// embedded in it. It is independent of layoutFormatVersion.
const actionRecordVersion = 5

// fileState records a file's content hash or stat identity.
type fileState struct {
	Path    string `json:"path"`
	Hash    string `json:"hash,omitempty"`
	Link    string `json:"link,omitempty"`
	Size    int64  `json:"size,omitempty"`
	ModTime int64  `json:"mtime,omitempty"`
	Mode    uint32 `json:"mode"`
}

type actionRecord struct {
	Version            int         `json:"version"`
	Signature          string      `json:"signature"`
	ScriptDigest       string      `json:"script_digest,omitempty"`
	ActionInputsDigest string      `json:"action_inputs_digest,omitempty"`
	Inputs             []fileState `json:"inputs"`
	Outputs            []fileState `json:"outputs"`
}

// actionFiles are the paths one incremental action checks. StatInputs is the
// build-product subset of Inputs and is compared by stat identity.
type actionFiles struct {
	Inputs     []string
	StatInputs []string
	Outputs    []string
}

type commandSpec struct {
	Program  string
	Args     []string
	response *responseFile
}

func digestValue(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

type canonicalActionInputEntry struct {
	Key   string `json:"k"`
	Type  string `json:"t"`
	Value any    `json:"v"`
}

func canonicalActionInputsDigest(inputs map[string]any) (string, error) {
	if len(inputs) == 0 {
		return "", nil
	}
	keys := slices.Sorted(maps.Keys(inputs))
	entries := make([]canonicalActionInputEntry, 0, len(keys))
	for _, k := range keys {
		v := inputs[k]
		entries = append(entries, canonicalActionInputEntry{
			Key:   k,
			Type:  fmt.Sprintf("%T", v),
			Value: v,
		})
	}
	return digestValue(entries)
}

func pathKey(path string) string {
	hash := sha256.Sum256([]byte(filepath.ToSlash(filepath.Clean(path))))
	return shortDigestDir(hex.EncodeToString(hash[:]))
}

func environmentSignature(overrides map[string]string) (string, error) {
	return digestValue(actionEnvironment(overrides))
}

func actionEnvironment(overrides map[string]string) map[string]string {
	return filteredActionEnvironment(overrides, envsig.Allowed)
}

func envKey(key string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(key)
	}
	return key
}

func filteredActionEnvironment(overrides map[string]string, allowed func(string) bool) map[string]string {
	env := make(map[string]string)
	// Only variables that can affect compiler, linker or CMake output are
	// fingerprinted. Hashing the whole process environment made unrelated
	// changes (MAKEFLAGS, TERM, PWD, VMAKE_*) discard every action record.
	// VMAKE_ENV_EXTRA is an additive escape hatch for unusual toolchains.
	for _, item := range os.Environ() {
		key, value, ok := strings.Cut(item, "=")
		if ok && allowed(envKey(key)) {
			env[envKey(key)] = value
		}
	}
	// Toolchain-provided overrides are explicit inputs even when they use a key
	// outside the allowlist.
	for key, value := range overrides {
		env[envKey(key)] = value
	}
	return env
}

type fileHashCache struct {
	mu     sync.Mutex
	hashes map[string]fileHashEntry
}

type fileHashEntry struct {
	info    os.FileInfo
	changed time.Time
	hasTime bool
	hash    string
}

func newFileHashCache() *fileHashCache {
	return &fileHashCache{hashes: make(map[string]fileHashEntry)}
}

func (c *fileHashCache) hash(path string, info os.FileInfo) (string, error) {
	if c == nil {
		return FileHash(path)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.hashes[path]; ok && sameFileIdentity(entry, path, info) {
		return entry.hash, nil
	}
	hash, err := FileHash(path)
	if err != nil {
		return "", err
	}
	changed, hasTime := fileChangeTime(path, info)
	c.hashes[path] = fileHashEntry{info: info, changed: changed, hasTime: hasTime, hash: hash}
	return hash, nil
}

func sameFileIdentity(entry fileHashEntry, path string, info os.FileInfo) bool {
	if entry.info.Mode() != info.Mode() || !fs.SameStat(entry.info, info) {
		return false
	}
	if !entry.hasTime {
		return true
	}
	changed, hasTime := fileChangeTime(path, info)
	return hasTime && entry.changed.Equal(changed)
}

func absWorkPath(workDir, path string) (string, error) {
	absolute, err := filepath.Abs(resolveWorkPath(workDir, path))
	if err != nil {
		return "", err
	}
	return filepath.Clean(absolute), nil
}

func fingerprintFiles(cache *fileHashCache, workDir string, paths []string, statAll bool, statSet map[string]bool) ([]fileState, error) {
	resolved, err := resolveFingerprintPaths(workDir, paths)
	if err != nil {
		return nil, err
	}
	states := make([]fileState, 0, len(resolved))
	appendRegular := func(filePath string, info os.FileInfo, useStat bool) error {
		state := fileState{Path: filePath, Mode: uint32(info.Mode())}
		if useStat {
			state.Size = info.Size()
			state.ModTime = info.ModTime().UnixNano()
		} else {
			hash, hashErr := cache.hash(filePath, info)
			if hashErr != nil {
				return hashErr
			}
			state.Hash = hash
		}
		states = append(states, state)
		return nil
	}
	for _, rootPath := range resolved {
		info, err := os.Stat(rootPath)
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			if err := appendRegular(rootPath, info, statAll || statSet[rootPath]); err != nil {
				return nil, err
			}
			continue
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("action input or output is not a regular file: %s", rootPath)
		}
		rootStat := statAll || statSet[rootPath]
		walkErr := filepath.WalkDir(rootPath, func(p string, d os.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			dInfo, err := d.Info()
			if err != nil {
				return err
			}
			switch {
			case d.IsDir():
				states = append(states, fileState{Path: p, Mode: uint32(dInfo.Mode())})
				return nil
			case d.Type()&os.ModeSymlink != 0:
				target, err := os.Readlink(p)
				if err != nil {
					return err
				}
				states = append(states, fileState{
					Path: p,
					Link: filepath.ToSlash(target),
					Mode: uint32(dInfo.Mode()),
				})
				return nil
			case dInfo.Mode().IsRegular():
				return appendRegular(p, dInfo, rootStat || statSet[p])
			default:
				return fmt.Errorf("action input or output is not a regular file or directory: %s", p)
			}
		})
		if walkErr != nil {
			return nil, walkErr
		}
	}
	return states, nil
}

func fingerprintInputs(cache *fileHashCache, workDir string, files actionFiles) ([]fileState, error) {
	statSet := make(map[string]bool, len(files.StatInputs))
	for _, path := range files.StatInputs {
		if path == "" {
			continue
		}
		if cleaned, err := absWorkPath(workDir, path); err == nil {
			statSet[cleaned] = true
		}
	}
	return fingerprintFiles(cache, workDir, files.Inputs, false, statSet)
}

func fingerprintOutputs(workDir string, outputs []string) ([]fileState, error) {
	return fingerprintFiles(nil, workDir, outputs, true, nil)
}

func resolveFingerprintPaths(workDir string, paths []string) ([]string, error) {
	resolved := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		cleaned, err := absWorkPath(workDir, path)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, cleaned)
	}
	slices.Sort(resolved)
	return slices.Compact(resolved), nil
}

func statRegularFile(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("action input or output is not a regular file: %s", path)
	}
	return info, nil
}

type actionDecision struct {
	UpToDate bool
	Reason   string
}

func checkAction(cache *fileHashCache, recordPath, signature, scriptDigest, actionInputsDigest, workDir string, files actionFiles) actionDecision {
	var record actionRecord
	if err := jsonio.Load(recordPath, &record); err != nil {
		if os.IsNotExist(err) {
			return actionDecision{Reason: "no action record"}
		}
		return actionDecision{Reason: "unreadable action record"}
	}
	if record.Version != actionRecordVersion {
		return actionDecision{Reason: "action record version changed"}
	}
	if record.ScriptDigest != scriptDigest {
		return actionDecision{Reason: "build script or imported helper changed"}
	}
	if record.ActionInputsDigest != actionInputsDigest {
		return actionDecision{Reason: "action inputs changed"}
	}
	if record.Signature != signature {
		return actionDecision{Reason: "command, tool or environment changed"}
	}
	currentInputs, err := fingerprintInputs(cache, workDir, files)
	if err != nil {
		return actionDecision{Reason: "input missing or unreadable"}
	}
	if !slices.Equal(record.Inputs, currentInputs) {
		return actionDecision{Reason: "inputs changed"}
	}
	currentOutputs, err := fingerprintOutputs(workDir, files.Outputs)
	if err != nil {
		return actionDecision{Reason: "output missing or unreadable"}
	}
	if !slices.Equal(record.Outputs, currentOutputs) {
		return actionDecision{Reason: "outputs changed"}
	}
	return actionDecision{UpToDate: true}
}

func (c *fileHashCache) evict(workDir string, paths []string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, path := range paths {
		if path == "" {
			continue
		}
		if cleaned, err := absWorkPath(workDir, path); err == nil {
			delete(c.hashes, cleaned)
		}
	}
}

func saveActionRecord(cache *fileHashCache, recordPath, signature, scriptDigest, actionInputsDigest, workDir string, files actionFiles) error {
	inputStates, err := fingerprintInputs(cache, workDir, files)
	if err != nil {
		return fmt.Errorf("record action inputs: %w", err)
	}
	cache.evict(workDir, files.Outputs)
	outputStates, err := fingerprintOutputs(workDir, files.Outputs)
	if err != nil {
		return fmt.Errorf("record action outputs: %w", err)
	}
	return jsonio.Save(recordPath, actionRecord{Version: actionRecordVersion, Signature: signature, ScriptDigest: scriptDigest, ActionInputsDigest: actionInputsDigest, Inputs: inputStates, Outputs: outputStates})
}

func invalidateActionRecord(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
