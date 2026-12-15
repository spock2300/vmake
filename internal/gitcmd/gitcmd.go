// Package gitcmd builds git argument lists carrying the configuration vmake
// requires so that cached checkouts are byte-identical to their repositories
// on every platform.
package gitcmd

import (
	"github.com/spock2300/vmake/internal/fs"
)

// Args prepends vmake's git configuration to args.
//
//   - core.autocrlf=false and core.eol=lf keep checkouts byte-identical to the
//     repository. The Git for Windows installer defaults autocrlf to true,
//     which rewrites line endings on checkout and would break content hashes
//     (pkg/build/signature.go) and multi-patch series applied with 'git apply'.
//   - core.longpaths=true allows deep working-tree paths such as
//     <project>/.vmake_deps/<repo>/<pkg>/... on Windows.
//   - core.symlinks=true is passed only when this process can create symbolic
//     links; otherwise git falls back to checking symlinks out as plain files.
func Args(args ...string) []string {
	out := make([]string, 0, len(args)+8)
	out = append(out,
		"-c", "core.autocrlf=false",
		"-c", "core.eol=lf",
		"-c", "core.longpaths=true",
	)
	// Metadata queries never check out files. On Windows probing symlink
	// support itself creates a temporary directory and link.
	if len(args) != 0 {
		switch args[0] {
		case "--exec-path", "config", "rev-parse", "describe":
			return append(out, args...)
		}
	}
	if fs.SymlinksSupported() {
		out = append(out, "-c", "core.symlinks=true")
	}
	return append(out, args...)
}
