package resolver

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestResolveSharesScriptHelpersWhileIsolatingPackageMainAndEncapsulation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		readOnly bool
	}{
		{name: "normal", readOnly: false},
		{name: "read-only", readOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := canonicalTempDir(t)
			files := map[string]string{
				"vmake.json": `{
					"roots": ["//"],
					"script": {
						"module": "demo",
						"root": "."
					}
				}`,
				"sharedlib/shared.go": `package sharedlib

import (
	"fmt"
	"os"
	"sync"
)

var (
	mu          sync.Mutex
	initRuns    int
	cacheMisses int
	cacheHits   int
	memo        = make(map[string]string)
)

func init() {
	initRuns++
}

func CachedCompute(key string) string {
	mu.Lock()
	defer mu.Unlock()
	v, ok := memo[key]
	if !ok {
		cacheMisses++
		v = "computed:" + key
		memo[key] = v
	} else {
		cacheHits++
	}
	return v
}

func Stats() (int, int, int) {
	mu.Lock()
	defer mu.Unlock()
	return initRuns, cacheMisses, cacheHits
}

func ReadCallerMarker() string {
	b, err := os.ReadFile("marker.txt")
	if err != nil {
		panic(fmt.Sprintf("read marker.txt: %v", err))
	}
	wd, err := os.Getwd()
	if err != nil {
		panic(fmt.Sprintf("getwd: %v", err))
	}
	return strings.TrimSpace(string(b)) + "@" + wd
}
`,
				"sub/internal/secret/secret.go": `package secret
func Token() string { return "SUB_SECRET" }
`,
			}
			// Fix missing strings import in shared.go
			files["sharedlib/shared.go"] = strings.Replace(
				files["sharedlib/shared.go"],
				"\"os\"\n",
				"\"os\"\n\t\"strings\"\n",
				1,
			)

			pkgSpecs := []struct {
				rel       string
				marker    string
				requires  string
				extraImp  string
				extraExpr string
			}{
				{
					rel:      "",
					marker:   "ROOT",
					requires: `p.AddRequires("//sub/a", "//sub/b", "//leaf")`,
				},
				{
					rel:       "sub/a",
					marker:    "SUB_A",
					requires:  `p.AddRequires("//leaf")`,
					extraImp:  `"demo/sub/internal/secret"`,
					extraExpr: `secret.Token()`,
				},
				{
					rel:      "sub/b",
					marker:   "SUB_B",
					requires: `p.AddRequires("//leaf")`,
				},
				{
					rel:    "leaf",
					marker: "LEAF",
				},
			}

			for _, sp := range pkgSpecs {
				prefix := ""
				if sp.rel != "" {
					prefix = sp.rel + "/"
				}
				files[prefix+"marker.txt"] = sp.marker + "\n"
				extraImp := ""
				if sp.extraImp != "" {
					extraImp = "\n\t" + sp.extraImp
				}
				extraVal := `""`
				if sp.extraExpr != "" {
					extraVal = sp.extraExpr
				}
				files[prefix+"build.go"] = fmt.Sprintf(`package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"demo/sharedlib"%s
)

type localSpec struct {
	tag string
}

var initMarker string

func init() {
	raw, err := os.ReadFile("marker.txt")
	if err != nil {
		panic(err)
	}
	initMarker = strings.TrimSpace(string(raw))
}

func localHelper() localSpec {
	return localSpec{tag: %q + ":" + initMarker}
}

func Main(p *api.Package) {
	%s
	val := sharedlib.CachedCompute("board-catalog")
	mainRead := sharedlib.ReadCallerMarker()
	spec := localHelper()
	extra := %s
	p.SetDescription(fmt.Sprintf("val=%%s|local=%%s|main=%%s|extra=%%s", val, spec.tag, mainRead, extra))
	p.OnBuild(func(ctx *api.BuildContext) {
		buildRead := sharedlib.ReadCallerMarker()
		inits, misses, hits := sharedlib.Stats()
		ctx.Target("t").SetKind(api.TargetBinary).AddDefines(
			fmt.Sprintf("BUILD=%%s|LOCAL=%%s|STATS=%%d/%%d/%%d", buildRead, localHelper().tag, inits, misses, hits),
		)
	})
}
`, extraImp, sp.marker, sp.requires, extraVal)
			}

			writeProjectFiles(t, project, files)

			r := NewResolver(nil, filepath.Join(project, ".vmake_deps"))
			if tc.readOnly {
				r.SetLockPolicy(LockPolicy{ReadOnlyScripts: true, QuietScripts: true})
			}
			t.Cleanup(r.Close)

			if err := r.ResolveProject(project, nil); err != nil {
				t.Fatalf("ResolveProject: %v", err)
			}

			wantMarkers := map[string]struct {
				dir    string
				marker string
				extra  string
			}{
				"//":      {dir: project, marker: "ROOT"},
				"//sub/a": {dir: filepath.Join(project, "sub", "a"), marker: "SUB_A", extra: "SUB_SECRET"},
				"//sub/b": {dir: filepath.Join(project, "sub", "b"), marker: "SUB_B"},
				"//leaf":  {dir: filepath.Join(project, "leaf"), marker: "LEAF"},
			}

			for pkgID, want := range wantMarkers {
				node := r.Graph().Packages[pkgID]
				if node == nil || node.Pkg == nil {
					t.Fatalf("missing resolved package %s", pkgID)
				}
				desc := api.BindPackageDescription(node.Pkg)
				wantDesc := fmt.Sprintf(
					"val=computed:board-catalog|local=%s:%s|main=%s@%s|extra=%s",
					want.marker, want.marker, want.marker, want.dir, want.extra,
				)
				if desc != wantDesc {
					t.Fatalf("%s description = %q, want %q", pkgID, desc, wantDesc)
				}

				buildDir := filepath.Join(project, "build", strings.TrimPrefix(pkgID, "//"))
				res, err := api.BindEvalBuild(api.BindBuildInput{
					WorkDir: want.dir,
					Facts: api.BindPhaseFacts{
						Phase:     api.BindPhaseBuild,
						Name:      pkgID,
						Package:   node.Pkg,
						Dirs:      api.PkgDirs{RecipeDir: want.dir, BuildDir: buildDir, StagingDir: filepath.Join(buildDir, "install")},
						Platform:  api.Platform{OS: "none"},
						Toolchain: &toolchain.Toolchain{Name: "test"},
					},
				})
				if err != nil {
					t.Fatalf("BindEvalBuild(%s): %v", pkgID, err)
				}
				target := res.Targets["t"]
				if target == nil {
					t.Fatalf("%s missing target t", pkgID)
				}
				defs := target.Defines()
				wantDef := fmt.Sprintf("BUILD=%s@%s|LOCAL=%s:%s|STATS=1/1/3", want.marker, want.dir, want.marker, want.marker)
				if len(defs) != 1 || defs[0] != wantDef {
					t.Fatalf("%s defines = %v, want [%s]", pkgID, defs, wantDef)
				}
			}
		})
	}

	t.Run("shared interpreter still enforces internal package boundary for later packages", func(t *testing.T) {
		project := canonicalTempDir(t)
		writeProjectFiles(t, project, map[string]string{
			"vmake.json": `{
				"roots": ["//"],
				"script": {
					"module": "demo",
					"root": "."
				}
			}`,
			"sub/internal/secret/secret.go": `package secret
func Token() string { return "SUB_SECRET" }
`,
			"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("//sub/ok", "//outside")
}
`,
			"sub/ok/build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"demo/sub/internal/secret"
)
func Main(p *api.Package) { p.SetDescription(secret.Token()) }
`,
			"outside/build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"demo/sub/internal/secret"
)
func Main(p *api.Package) { p.SetDescription(secret.Token()) }
`,
		})

		r := NewResolver(nil, filepath.Join(project, ".vmake_deps"))
		t.Cleanup(r.Close)
		err := r.ResolveProject(project, nil)
		if err == nil || !strings.Contains(err.Error(), "internal") {
			t.Fatalf("ResolveProject err = %v, want internal package visibility rejection", err)
		}
	})
}

func TestResolveSharedScriptHelperScaling(t *testing.T) {
	var helper strings.Builder
	helper.WriteString("package biglib\n\nimport (\n\t\"crypto/sha256\"\n\t\"encoding/hex\"\n\t\"fmt\"\n\t\"sort\"\n\t\"strings\"\n)\n\n")
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&helper, `func Block%d(in string) string {
	sum := sha256.Sum256([]byte(in))
	parts := []string{hex.EncodeToString(sum[:8]), strings.TrimSpace(in), fmt.Sprintf("k-%%d", %d)}
	sort.Strings(parts)
	return strings.Join(parts, ":")
}
`, i, i)
	}
	helperSrc := helper.String()

	measureMallocs := func(pkgCount int) uint64 {
		project := canonicalTempDir(t)
		files := map[string]string{
			"vmake.json": `{
				"roots": ["//p0"],
				"script": {
					"module": "scale",
					"root": "."
				}
			}`,
			"biglib/big.go": helperSrc,
		}
		for i := 0; i < pkgCount; i++ {
			req := ""
			if i+1 < pkgCount {
				req = fmt.Sprintf("\tp.AddRequires(\"//p%d\")\n", i+1)
			}
			files[fmt.Sprintf("p%d/build.go", i)] = fmt.Sprintf(`package main

import (
	"github.com/spock2300/vmake/pkg/api"
	"scale/biglib"
)

func Main(p *api.Package) {
	p.SetDescription(biglib.Block0("pkg-%d"))
%s}
`, i, req)
		}
		writeProjectFiles(t, project, files)

		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)

		r := NewResolver(nil, filepath.Join(project, ".vmake_deps"))
		defer r.Close()
		if err := r.ResolveProject(project, nil); err != nil {
			t.Fatalf("ResolveProject(%d): %v", pkgCount, err)
		}

		runtime.ReadMemStats(&after)
		return after.Mallocs - before.Mallocs
	}

	singleMallocs := measureMallocs(1)
	twentyMallocs := measureMallocs(20)
	t.Logf("mallocs(1 pkg)=%d, mallocs(20 pkgs)=%d (ratio=%.2fx)", singleMallocs, twentyMallocs, float64(twentyMallocs)/float64(singleMallocs))
	if twentyMallocs > singleMallocs*5 {
		t.Fatalf("resolving 20 packages allocated %d objects vs %d for 1 package (%.2fx > 5x); shared script helpers were recompiled per package",
			twentyMallocs, singleMallocs, float64(twentyMallocs)/float64(singleMallocs))
	}
}

func TestResolveConstraintRestartResetsScriptSession(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	base := canonicalTempDir(t)

	// Helper SDK v1.0.0 vs v2.0.0
	sdkWork := filepath.Join(base, "work-sdk")
	sdkBare := filepath.Join(base, "sdk.git")
	writeProjectFiles(t, sdkWork, map[string]string{
		"vmake.json": `{
			"script": {
				"module": "versdk",
				"root": ".",
				"exports": ["ver"]
			}
		}`,
		"ver/ver.go": `package ver
func Version() string { return "v1" }
`,
		"pkg/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {}
`,
	})
	gitCmd(t, sdkWork, "init", "-q", "-b", "master")
	gitCmd(t, sdkWork, "config", "user.email", "test@example.com")
	gitCmd(t, sdkWork, "config", "user.name", "test")
	gitCmd(t, sdkWork, "add", "-A")
	gitCmd(t, sdkWork, "commit", "-q", "-m", "v1.0.0")
	gitCmd(t, sdkWork, "tag", "v1.0.0")

	writeProjectFiles(t, sdkWork, map[string]string{
		"ver/ver.go": `package ver
func Version() string { return "version_v2" }
`,
	})
	gitCmd(t, sdkWork, "add", "-A")
	gitCmd(t, sdkWork, "commit", "-q", "-m", "v2.0.0")
	gitCmd(t, sdkWork, "tag", "v2.0.0")
	gitCmd(t, sdkWork, "clone", "-q", "--mirror", ".", sdkBare)

	// modA allows sdk >=1.0.0 (selecting v2.0.0 on pass 1 and importing versdk/ver into session)
	modAWork := filepath.Join(base, "work-moda")
	modABare := filepath.Join(base, "moda.git")
	writeProjectFiles(t, modAWork, map[string]string{
		"vmake.json": `{
			"modules": {"testnative/sdk": ">=1.0.0"},
			"script": {"imports": ["testnative/sdk"]}
		}`,
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"versdk/ver"
)
func Main(p *api.Package) {
	p.SetDescription("sdk=" + ver.Version())
	p.AddRequires("testnative/sdk/pkg")
}
`,
	})
	initBareTaggedRepo(t, modAWork, modABare, "v1.0.0")

	// modB tightens testnative/sdk to =1.0.0, forcing constraintRestart + resetGraph()
	modBWork := filepath.Join(base, "work-modb")
	modBBare := filepath.Join(base, "modb.git")
	writeProjectFiles(t, modBWork, map[string]string{
		"vmake.json": `{
			"modules": {"testnative/sdk": "=1.0.0"}
		}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("testnative/sdk/pkg")
}
`,
	})
	initBareTaggedRepo(t, modBWork, modBBare, "v1.0.0")

	project := canonicalTempDir(t)
	writeProjectFiles(t, project, map[string]string{
		"vmake.json": `{
			"roots": ["//"],
			"modules": {
				"testnative/moda": ">=1.0.0",
				"testnative/modb": ">=1.0.0"
			}
		}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.AddRequires("testnative/moda", "testnative/modb")
}
`,
	})

	r := newScriptHelperTestResolver(t, base)
	if err := r.ResolveProject(project, nil); err != nil {
		t.Fatalf("ResolveProject: %v", err)
	}
	modANode := r.Graph().Packages["testnative/moda"]
	if modANode == nil || modANode.Pkg == nil {
		t.Fatal("missing testnative/moda")
	}
	if got := api.BindPackageDescription(modANode.Pkg); got != "sdk=v1" {
		t.Fatalf("testnative/moda description = %q, want %q after constraint restart", got, "sdk=v1")
	}
	r.Close()

	// Also verify transitive own-container helper -> external container helper pre-resolution
	projectTrans := canonicalTempDir(t)
	writeProjectFiles(t, projectTrans, map[string]string{
		"vmake.json": `{
			"roots": ["//"],
			"modules": {"testnative/sdk": "=1.0.0"},
			"script": {
				"module": "localapp",
				"root": ".",
				"imports": ["testnative/sdk"]
			}
		}`,
		"internal/glue/glue.go": `package glue
import "versdk/ver"
func Label() string { return "via-local:" + ver.Version() }
`,
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"localapp/internal/glue"
)
func Main(p *api.Package) {
	p.SetDescription(glue.Label())
}
`,
	})
	rTrans := newScriptHelperTestResolver(t, base)
	if err := rTrans.ResolveProject(projectTrans, nil); err != nil {
		t.Fatalf("ResolveProject(transitive local->external helper): %v", err)
	}
	rootNode := rTrans.Graph().Packages["//"]
	if rootNode == nil || rootNode.Pkg == nil || api.BindPackageDescription(rootNode.Pkg) != "via-local:v1" {
		t.Fatalf("transitive local->external helper description = %q, want %q", api.BindPackageDescription(rootNode.Pkg), "via-local:v1")
	}
}
