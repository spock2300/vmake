package build

import (
	"cmp"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// windowsMaxPathUnits is the Windows MAX_PATH budget including the terminating
// NUL, expressed in UTF-16 code units. Any path shorter than 260 units fits.
const windowsMaxPathUnits = 260

// compileSourceArgFor normalizes a translation-unit source argument across all
// host platforms: sources inside dir stay concise relative paths, while
// external sources leaving dir via ".." fold to clean absolute paths so
// -ffile-prefix-map matches deterministically on Unix and Windows alike (and
// Windows GCC never expands leading ".." past MAX_PATH).
func compileSourceArgFor(hostOS, dir, src string) (string, error) {
	if src == "" {
		return "", nil
	}
	if hostOS != "windows" {
		clean := filepath.Clean(src)
		if !filepath.IsAbs(clean) && clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return src, nil
		}
	}
	arg, _, err := resolveToolPathFor(hostOS == "windows", dir, src)
	return arg, err
}

// resolveCommandPathFor normalizes a filesystem path passed to an external
// compiler, assembler, archiver, linker or post-link tool running in dir.
//
// On Windows hosts, paths inside dir (filepath.IsLocal, zero ".." components)
// stay relative and slash-separated; any path leaving dir folds directly to a
// clean slash-separated absolute path so GNU/LLVM tools never concatenate
// CWD + "../../..." across MAX_PATH or vary shared @response contents by caller
// package depth.
func resolveCommandPathFor(hostOS, dir, path string) (arg, absoluteSlash string, err error) {
	if hostOS != "windows" || path == "" {
		return path, "", nil
	}
	return resolveToolPathFor(true, dir, path)
}

func resolveToolPathFor(slash bool, dir, path string) (arg, absoluteSlash string, err error) {
	workDir, err := filepath.Abs(dir)
	if err != nil {
		return "", "", fmt.Errorf("resolve tool working directory %s: %w", dir, err)
	}
	workDir = filepath.Clean(workDir)
	target := path
	if slash && !filepath.IsAbs(target) {
		target = filepath.FromSlash(target)
	}
	absolute := filepath.Clean(resolveWorkPath(workDir, target))
	absoluteSlash = filepath.ToSlash(absolute)
	if rel, relErr := filepath.Rel(workDir, absolute); relErr == nil && filepath.IsLocal(rel) {
		if slash {
			return filepath.ToSlash(rel), absoluteSlash, nil
		}
		return rel, absoluteSlash, nil
	}
	if slash {
		return absoluteSlash, absoluteSlash, nil
	}
	return absolute, absoluteSlash, nil
}

// checkedCommandPathFor resolves a Windows tool file argument and enforces the
// 260 UTF-16 code-unit MAX_PATH budget before spawning the external tool.
func checkedCommandPathFor(hostOS, dir, path, argName string) (string, error) {
	arg, absoluteSlash, err := resolveCommandPathFor(hostOS, dir, path)
	if err != nil || hostOS != "windows" || path == "" {
		return arg, err
	}
	if units := utf16Units(absoluteSlash); units >= windowsMaxPathUnits {
		return "", fmt.Errorf("Windows tool argument %s path %q is %d UTF-16 units (limit %d); shorten the source or build directory", argName, absoluteSlash, units, windowsMaxPathUnits)
	}
	return arg, nil
}

func checkedCommandPathsFor(hostOS, dir string, paths []string, argName string) ([]string, error) {
	result := make([]string, len(paths))
	for i, path := range paths {
		arg, err := checkedCommandPathFor(hostOS, dir, path, argName)
		if err != nil {
			return nil, err
		}
		result[i] = arg
	}
	return result, nil
}

func commandPathFor(hostOS, dir, path string) string {
	arg, _, err := resolveCommandPathFor(hostOS, dir, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return arg
}

func commandPath(dir, path string) string {
	return commandPathFor(runtime.GOOS, dir, path)
}

func commandPathsFor(hostOS, dir string, paths []string) []string {
	result := make([]string, len(paths))
	for i, path := range paths {
		result[i] = commandPathFor(hostOS, dir, path)
	}
	return result
}

func commandPaths(dir string, paths []string) []string {
	return commandPathsFor(runtime.GOOS, dir, paths)
}

var pathFlagPrefixes = []string{"-I", "-L", "-T", "-Wl,--version-script=", "-Wl,-Map="}

func checkedCommandFlagsFor(hostOS, dir string, flags []string) ([]string, error) {
	result := append([]string{}, flags...)
	if hostOS != "windows" {
		return result, nil
	}
	for i, flag := range result {
		if !strings.HasPrefix(flag, "-") && (filepath.IsAbs(flag) || flag == ".." || strings.HasPrefix(flag, "../") || strings.HasPrefix(flag, `..\`)) {
			arg, err := checkedCommandPathFor(hostOS, dir, flag, "flag")
			if err != nil {
				return nil, err
			}
			result[i] = arg
			continue
		}
		for _, prefix := range pathFlagPrefixes {
			if val, ok := strings.CutPrefix(flag, prefix); ok && val != "" {
				arg, err := checkedCommandPathFor(hostOS, dir, val, strings.TrimSuffix(prefix, "="))
				if err != nil {
					return nil, err
				}
				result[i] = prefix + arg
				break
			}
		}
	}
	return result, nil
}

func commandFlagsFor(hostOS, dir string, flags []string) []string {
	result := append([]string{}, flags...)
	if hostOS != "windows" {
		return result
	}
	for i, flag := range result {
		if !strings.HasPrefix(flag, "-") && (filepath.IsAbs(flag) || flag == ".." || strings.HasPrefix(flag, "../") || strings.HasPrefix(flag, `..\`)) {
			result[i] = commandPathFor(hostOS, dir, flag)
			continue
		}
		for _, prefix := range pathFlagPrefixes {
			if val, ok := strings.CutPrefix(flag, prefix); ok && val != "" {
				result[i] = prefix + commandPathFor(hostOS, dir, val)
				break
			}
		}
	}
	return result
}

func commandFlags(dir string, flags []string) []string {
	return commandFlagsFor(runtime.GOOS, dir, flags)
}

// compilePrefixMapsFor builds a minimal, prefix-free list of "OLD=." mappings
// for -ffile-prefix-map so embedded __FILE__ strings and DWARF compilation
// directories never leak machine-specific absolute paths and evaluate
// identically under GCC (right-to-left) and Clang (left-to-right).
func compilePrefixMapsFor(hostOS string, dirs ...string) []string {
	var candidates []string
	for _, raw := range dirs {
		if raw == "" || !filepath.IsAbs(raw) {
			continue
		}
		clean := filepath.Clean(raw)
		candidates = append(candidates, clean)
		if real, err := filepath.EvalSymlinks(clean); err == nil && filepath.IsAbs(real) {
			candidates = append(candidates, filepath.Clean(real))
		}
	}
	slices.SortFunc(candidates, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	})
	candidates = slices.Compact(candidates)

	var roots []string
	for _, dir := range candidates {
		if filepath.Dir(dir) == dir || strings.ContainsRune(dir, '=') {
			continue
		}
		covered := false
		for _, existing := range roots {
			if hasPathPrefix(dir, existing) {
				covered = true
				break
			}
		}
		if !covered {
			roots = append(roots, dir)
		}
	}

	mapsOut := make([]string, 0, len(roots))
	for _, root := range roots {
		if hostOS == "windows" {
			slashed := filepath.ToSlash(root)
			mapsOut = append(mapsOut, slashed+"=.")
			if slashed != root {
				mapsOut = append(mapsOut, root+"=.")
			}
		} else {
			mapsOut = append(mapsOut, root+"=.")
		}
	}
	return mapsOut
}
