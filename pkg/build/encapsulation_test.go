package build

import (
	"errors"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func regTarget(name string, kind api.TargetKind) *api.Target {
	return api.NewTargetRegistry().Target(name).SetKind(kind)
}

func TestADR0011PureCoreGraphClosureAndSurfaces(t *testing.T) {
	secret := regTarget("secret", api.TargetStatic).
		AddPublicIncludes("secret/inc").AddPublicDefines("SECRET_DEF=1").AddPublicCFlags("-Wsecret").AddPublicLinks("sec").AddPublicLdFlags("-Wl,--sec")
	shared := regTarget("shared", api.TargetStatic).
		AddPublicIncludes("shared/inc").AddPublicDefines("SHARED_DEF=1")
	optObj := regTarget("opt_obj", api.TargetObject).
		SetDefault(false).SetLinkable(false).
		AddPublicIncludes("opt/inc").AddPublicDefines("OPT_DEF=1").AddPublicLinks("m")
	unusedOnDemand := regTarget("unused", api.TargetStatic).SetDefault(false)
	pkgTest := regTarget("leaf_test", api.TargetBinary).SetTest(true)
	disabledTest := regTarget("disabled_test", api.TargetBinary).SetTest(true).SetDefault(false)

	testHelper := regTarget("test_helper", api.TargetStatic).SetDefault(false)
	unitTest := regTarget("ut", api.TargetBinary).SetTest(true).AddDeps("//core:test_helper")

	onlyOpt := regTarget("admin", api.TargetVoid).SetDefault(false).AddPublicIncludes("admin/inc")

	midPriv := regTarget("mid_priv", api.TargetStatic).
		AddPrivateDeps("//leaf:secret", "//leaf:shared")
	midPub := regTarget("mid_pub", api.TargetStatic).
		AddDeps("//leaf:shared")
	composedObj := regTarget("composed", api.TargetObject).
		AddObjectInputs("//leaf:opt_obj")
	facade := regTarget("facade", api.TargetVoid).
		AddPrivateDeps("//leaf:secret")
	wildcardConsumer := regTarget("wc", api.TargetBinary).UseRequires()

	app := regTarget("app", api.TargetBinary).
		AddDeps("//mid:mid_priv", "//mid:mid_pub", "//mid:composed", "//mid:facade")

	targets := map[string]map[string]*api.Target{
		"//leaf":    {"secret": secret, "shared": shared, "opt_obj": optObj, "unused": unusedOnDemand, "leaf_test": pkgTest, "disabled_test": disabledTest},
		"//onlyopt": {"admin": onlyOpt},
		"//core":    {"test_helper": testHelper, "ut": unitTest},
		"//mid":     {"mid_priv": midPriv, "mid_pub": midPub, "composed": composedObj, "facade": facade},
		"//wc":      {"wc": wildcardConsumer},
		"//app":     {"app": app},
	}
	meta := map[string]PkgBuildMeta{
		"//leaf":    {Container: "//"},
		"//onlyopt": {Container: "//", Deps: []string{"//leaf"}},
		"//core":    {Container: "//"},
		"//mid":     {Container: "//", Deps: []string{"//leaf"}},
		"//wc":      {Container: "//", Deps: []string{"//onlyopt"}},
		"//app":     {Container: "//", Deps: []string{"//mid"}},
	}

	strict, err := NewBuildGraph(targets, meta)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}
	audit := AuditBuildGraph(targets, meta)
	if len(audit.Issues) != 0 {
		t.Fatalf("AuditBuildGraph issues = %+v, want none", audit.Issues)
	}

	wcNode := strict.Nodes["//wc:wc"]
	for _, forbidden := range []string{"//onlyopt:admin", "//leaf:opt_obj", "//leaf:unused", "//leaf:leaf_test", "//leaf:disabled_test"} {
		if slices.Contains(wcNode.Deps, forbidden) {
			t.Fatalf("UseRequires pulled excluded target %s into %v", forbidden, wcNode.Deps)
		}
	}
	if !slices.Contains(wcNode.Deps, "//leaf:secret") || !slices.Contains(wcNode.Deps, "//leaf:shared") {
		t.Fatalf("UseRequires did not pass through all-on-demand //onlyopt to //leaf defaults: %v", wcNode.Deps)
	}

	defClosure := strict.ActiveClosure(ClosureOptions{})
	if !defClosure.Has("//leaf:opt_obj") {
		t.Fatalf("default closure did not activate referenced on-demand //leaf:opt_obj: %v", defClosure.Order)
	}
	if defClosure.Activation["//leaf:opt_obj"] != ActivationOnDemand {
		t.Fatalf("opt_obj activation = %v, want ActivationOnDemand", defClosure.Activation["//leaf:opt_obj"])
	}
	for _, inactive := range []string{"//leaf:unused", "//onlyopt:admin", "//core:test_helper", "//core:ut", "//leaf:leaf_test", "//leaf:disabled_test"} {
		if defClosure.Has(inactive) {
			t.Fatalf("default closure unexpectedly activated %s", inactive)
		}
	}

	testClosure := strict.ActiveClosure(ClosureOptions{IncludeTests: true})
	if !testClosure.Has("//core:ut") || !testClosure.Has("//core:test_helper") {
		t.Fatalf("test closure missing test target or its on-demand helper: %v", testClosure.Order)
	}
	if testClosure.Has("//leaf:disabled_test") || testClosure.Has("//leaf:unused") {
		t.Fatalf("test closure unexpectedly activated disabled test or unused on-demand target")
	}

	crossClosure := strict.ActiveClosure(ClosureOptions{ExtraRoots: []string{"//onlyopt:admin"}})
	if !crossClosure.Has("//onlyopt:admin") || crossClosure.Activation["//onlyopt:admin"] != ActivationCrossUnit {
		t.Fatalf("ExtraRoots did not activate //onlyopt:admin as ActivationCrossUnit")
	}

	edgeKinds := make(map[[2]string][]string)
	for _, te := range audit.TargetEdges {
		edgeKinds[[2]string{te.From, te.To}] = te.Kinds
	}
	if !slices.Equal(edgeKinds[[2]string{"//mid:mid_priv", "//leaf:secret"}], []string{EdgeKindPrivate}) {
		t.Fatalf("mid_priv -> secret kinds = %v, want [private]", edgeKinds[[2]string{"//mid:mid_priv", "//leaf:secret"}])
	}
	if !slices.Equal(edgeKinds[[2]string{"//mid:composed", "//leaf:opt_obj"}], []string{EdgeKindObjectInput}) {
		t.Fatalf("composed -> opt_obj kinds = %v, want [object-input]", edgeKinds[[2]string{"//mid:composed", "//leaf:opt_obj"}])
	}

	midPrivSurf, err := strict.compileSurface("//mid:mid_priv")
	if err != nil {
		t.Fatal(err)
	}
	if !hasBuildNode(midPrivSurf.Transitive, "//leaf:secret") || !hasBuildNode(midPrivSurf.Direct, "//leaf:secret") {
		t.Fatalf("mid_priv should see its own AddPrivateDeps(//leaf:secret)")
	}
	composedSurf, err := strict.compileSurface("//mid:composed")
	if err != nil {
		t.Fatal(err)
	}
	if hasBuildNode(composedSurf.Transitive, "//leaf:opt_obj") || slices.Contains(composedSurf.DeclaredPkgs, "//leaf") {
		t.Fatalf("AddObjectInputs must not leak into compileSurface: %+v", composedSurf)
	}

	appCompile, err := strict.compileSurface("//app:app")
	if err != nil {
		t.Fatal(err)
	}
	if !hasBuildNode(appCompile.Transitive, "//leaf:shared") {
		t.Fatalf("diamond public path to //leaf:shared lost in app compileSurface")
	}
	if hasBuildNode(appCompile.Transitive, "//leaf:secret") || hasBuildNode(appCompile.Direct, "//leaf:secret") {
		t.Fatalf("//leaf:secret leaked past mid_priv/facade private edges into app compileSurface")
	}
	if hasBuildNode(appCompile.Transitive, "//leaf:opt_obj") {
		t.Fatalf("//leaf:opt_obj leaked past object-input into app compileSurface")
	}

	appLink, err := strict.linkSurface("//app:app")
	if err != nil {
		t.Fatal(err)
	}
	if !hasLinkDep(appLink.DirectLinkDeps, "//leaf:secret") {
		t.Fatalf("grouping target private facade did not forward //leaf:secret link artifact")
	}
	if !hasBuildNode(appLink.LinkFlagDeps, "//leaf:secret") || !hasBuildNode(appLink.LinkFlagDeps, "//leaf:opt_obj") {
		t.Fatalf("LinkFlagDeps missing private or object-input target")
	}
	if !hasBuildNode(appLink.CXXContributors, "//leaf:opt_obj") || !hasBuildNode(appLink.CXXContributors, "//leaf:secret") {
		t.Fatalf("CXXContributors missing absorbed opt_obj or facade secret: %v", nodeNames(appLink.CXXContributors))
	}
}

func TestADR0011ValidationParityStrictAndAudit(t *testing.T) {
	cases := []struct {
		name     string
		targets  map[string]map[string]*api.Target
		meta     map[string]PkgBuildMeta
		wantKind string
	}{
		{
			name: "non-test depends on test target",
			targets: map[string]map[string]*api.Target{
				"//p": {
					"t":   regTarget("t", api.TargetBinary).SetTest(true),
					"app": regTarget("app", api.TargetBinary).AddDeps("t"),
				},
			},
			wantKind: IssueKindTestDependency,
		},
		{
			name: "non-test private depends on test target",
			targets: map[string]map[string]*api.Target{
				"//p": {
					"t":   regTarget("t", api.TargetBinary).SetTest(true),
					"app": regTarget("app", api.TargetBinary).AddPrivateDeps("t"),
				},
			},
			wantKind: IssueKindTestDependency,
		},
		{
			name: "AddObjectInputs on TargetBinary rejected",
			targets: map[string]map[string]*api.Target{
				"//p": {
					"o":   regTarget("o", api.TargetObject),
					"app": regTarget("app", api.TargetBinary).AddObjectInputs("o"),
				},
			},
			wantKind: IssueKindInvalidObjectInput,
		},
		{
			name: "AddObjectInputs wildcard rejected",
			targets: map[string]map[string]*api.Target{
				"//p": {"lib": regTarget("lib", api.TargetObject).AddObjectInputs("//q:*")},
				"//q": {"o": regTarget("o", api.TargetObject)},
			},
			meta: map[string]PkgBuildMeta{
				"//p": {Container: "//", Deps: []string{"//q"}},
				"//q": {Container: "//"},
			},
			wantKind: IssueKindInvalidObjectInput,
		},
		{
			name: "AddObjectInputs bare package rejected",
			targets: map[string]map[string]*api.Target{
				"//p": {"lib": regTarget("lib", api.TargetObject).AddObjectInputs("//q")},
				"//q": {"o": regTarget("o", api.TargetObject)},
			},
			meta: map[string]PkgBuildMeta{
				"//p": {Container: "//", Deps: []string{"//q"}},
				"//q": {Container: "//"},
			},
			wantKind: IssueKindInvalidObjectInput,
		},
		{
			name: "AddObjectInputs targeting TargetStatic rejected",
			targets: map[string]map[string]*api.Target{
				"//p": {
					"s":   regTarget("s", api.TargetStatic),
					"lib": regTarget("lib", api.TargetObject).AddObjectInputs("s"),
				},
			},
			wantKind: IssueKindInvalidObjectInput,
		},
		{
			name: "AddObjectInputs cross-pkg without direct AddRequires rejected",
			targets: map[string]map[string]*api.Target{
				"//p": {"lib": regTarget("lib", api.TargetObject).AddObjectInputs("//q:o")},
				"//q": {"o": regTarget("o", api.TargetObject)},
			},
			meta: map[string]PkgBuildMeta{
				"//p": {Container: "//"},
				"//q": {Container: "//"},
			},
			wantKind: IssueKindMissingDependency,
		},
		{
			name: "AddObjectInputs target absorbing host object rejected",
			targets: map[string]map[string]*api.Target{
				"//p":    {"lib": regTarget("lib", api.TargetObject).AddObjectInputs("//host:o")},
				"//host": {"o": regTarget("o", api.TargetObject)},
			},
			meta: map[string]PkgBuildMeta{
				"//p":    {Container: "//", Deps: []string{"//host"}},
				"//host": {Container: "//", Host: true},
			},
			wantKind: IssueKindHostDependency,
		},
		{
			name: "AddObjectInputs host absorbing target object rejected",
			targets: map[string]map[string]*api.Target{
				"//host": {"lib": regTarget("lib", api.TargetObject).AddObjectInputs("//p:o")},
				"//p":    {"o": regTarget("o", api.TargetObject)},
			},
			meta: map[string]PkgBuildMeta{
				"//host": {Container: "//", Deps: []string{"//p"}, Host: true},
				"//p":    {Container: "//"},
			},
			wantKind: IssueKindHostDependency,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewBuildGraph(tc.targets, tc.meta)
			if err == nil {
				t.Fatalf("NewBuildGraph succeeded, want error kind %q", tc.wantKind)
			}
			var re *ResolveError
			if !errors.As(err, &re) || re.Kind != tc.wantKind {
				t.Fatalf("strict err = %v (kind=%v), want %q", err, re, tc.wantKind)
			}
			audit := AuditBuildGraph(tc.targets, tc.meta)
			found := false
			for _, iss := range audit.Issues {
				if iss.Kind == tc.wantKind {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("audit issues = %+v, want kind %q", audit.Issues, tc.wantKind)
			}
		})
	}
}

func TestRelocatableLinkFlagsAndObjectCommand(t *testing.T) {
	cflags := []string{
		"--target=arm-none-eabi",
		"-mcpu=cortex-m4",
		"-mthumb",
		"-B", "/opt/arm/bin",
		"-O2", "-g", "-Wall", "-DDEBUG=1",
		"-I", "include",
	}
	ldflags := []string{
		"-target", "arm-none-eabi",
		"-fuse-ld=lld",
		"--sysroot=/opt/sysroot",
		"-isysroot", "/sdk",
		"--gcc-toolchain=/opt/gcc",
		"-mabi=aapcs",
		"-EL",
		"-pie", "-no-pie", "-shared", "-static",
		"-T", "linker.ld",
		"-Wl,--gc-sections",
		"-Wl,-z,relro",
		"-specs=nano.specs",
		"-L", "/usr/lib",
		"-l", "m",
		"-mcpu=cortex-m4",
	}

	got := relocatableLinkFlags(cflags, ldflags)
	want := []string{
		"--target=arm-none-eabi",
		"-mcpu=cortex-m4",
		"-mthumb",
		"-B", "/opt/arm/bin",
		"-target", "arm-none-eabi",
		"-fuse-ld=lld",
		"--sysroot=/opt/sysroot",
		"-isysroot", "/sdk",
		"--gcc-toolchain=/opt/gcc",
		"-mabi=aapcs",
		"-EL",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("relocatableLinkFlags =\n  %v\nwant:\n  %v", got, want)
	}

	linker := &Linker{ccPath: "/usr/bin/clang"}
	cmd := linker.objectCommand([]string{"a.o", "b.o"}, cflags, ldflags, "out.o", "/work")
	if cmd.Program != "/usr/bin/clang" {
		t.Fatalf("Program = %q, want /usr/bin/clang", cmd.Program)
	}
	if len(cmd.Args) < 2 || cmd.Args[0] != "-r" || cmd.Args[1] != "-nostdlib" {
		t.Fatalf("objectCommand prefix = %v, want [-r -nostdlib ...]", cmd.Args)
	}
	for _, forbidden := range []string{"-pie", "-T", "linker.ld", "-Wl,--gc-sections", "-specs=nano.specs", "-O2", "-Wall", "-l", "m"} {
		if slices.Contains(cmd.Args, forbidden) {
			t.Fatalf("objectCommand leaked forbidden flag %q: %v", forbidden, cmd.Args)
		}
	}
}

func TestPureHelpersObjectInputsAndTargetOutputOwner(t *testing.T) {
	if _, err := selectObjectLinkInputs(nil, nil); err == nil {
		t.Fatal("expected error for empty object inputs")
	}
	objs, err := selectObjectLinkInputs(nil, []string{"/b/a.o", "/b/b.o", "/b/a.o"})
	if err != nil || !slices.Equal(objs, []string{"/b/a.o", "/b/b.o"}) {
		t.Fatalf("selectObjectLinkInputs = %v, %v", objs, err)
	}
	arch := selectStaticArchiveInputs([]string{"c.o"}, []string{"a.o", "b.o"}, []string{"a.o", "libx.a"})
	if !slices.Equal(arch, []string{"c.o", "a.o", "b.o"}) {
		t.Fatalf("selectStaticArchiveInputs = %v, want [c.o a.o b.o]", arch)
	}

	pkg, cu, ok := parseTargetOutputOwner(api.BindTargetOutputTokenPrefix() + "//app:gen#bindings_c)")
	if !ok || cu || pkg != "//app" {
		t.Fatalf("same-unit token = (%q, %v, %v)", pkg, cu, ok)
	}
	pkg, cu, ok = parseTargetOutputOwner(api.BindTargetOutputTokenPrefix() + "@boot://boot:fw#bin)")
	if !ok || !cu || pkg != "//boot" {
		t.Fatalf("cross-unit token = (%q, %v, %v)", pkg, cu, ok)
	}
	if _, _, ok := parseTargetOutputOwner("src/main.c"); ok {
		t.Fatal("plain source should not parse as target output token")
	}
}

func TestColdTreeAddFilesTargetOutputSameVsCrossPackage(t *testing.T) {
	root := t.TempDir()
	writeTestFiles(t, root, map[string]string{
		"app/main.c":  "int main(void) { return 0; }\n",
		"other/a.c":   "int a(void) { return 1; }\n",
	})
	gen := regTarget("gen", api.TargetVoid).AddNamedOutput("out_c", "$builddir/out.c")
	okObj := regTarget("ok_obj", api.TargetObject).
		AddFiles(api.BindTargetOutputTokenPrefix() + "//app:gen#out_c)").
		AddPrivateDeps("gen")
	badObj := regTarget("bad_obj", api.TargetObject).
		AddFiles(api.BindTargetOutputTokenPrefix() + "//other:gen#out_c)").
		AddPrivateDeps("//other:gen")
	otherGen := regTarget("gen", api.TargetVoid).AddNamedOutput("out_c", "$builddir/out.c")

	targets := map[string]map[string]*api.Target{
		"//app":   {"gen": gen, "ok_obj": okObj},
		"//other": {"gen": otherGen},
	}
	meta := map[string]PkgBuildMeta{
		"//app":   {Container: "//", Deps: []string{"//other"}, VisPath: "@local/app"},
		"//other": {Container: "//", VisPath: "@local/other"},
	}
	specs := map[string]PackageSpec{
		"//app":   {Info: &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: filepath.Join(root, "app")}}},
		"//other": {Info: &PkgInfo{PkgDirs: api.PkgDirs{SourceDir: filepath.Join(root, "other")}}},
	}

	gOk := AuditBuildGraph(targets, meta)
	if v := CheckExistingBuildBoundaries(gOk, specs, root); len(v) != 0 {
		t.Fatalf("same-pkg $target_output in AddFiles caused false boundary error: %+v", v)
	}

	targets["//app"]["bad_obj"] = badObj
	gBad := AuditBuildGraph(targets, meta)
	violations := CheckExistingBuildBoundaries(gBad, specs, root)
	if len(violations) == 0 || !strings.Contains(violations[0].Message, "cross-package source path") {
		t.Fatalf("cross-pkg $target_output in AddFiles violations = %+v, want cross-package source path", violations)
	}
}

func TestEndToEndObjectCompositionKeepSymbolsAndPrivateDeps(t *testing.T) {
	tools := toolchain.Tools{}
	for name, dst := range map[string]*string{"gcc": &tools.CC, "g++": &tools.CXX, "ar": &tools.AR, "objcopy": &tools.OBJCOPY} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s unavailable", name)
		}
		*dst = path
	}

	root := t.TempDir()
	writeTestFiles(t, root, map[string]string{
		"priv/include/priv.h":       "#define PRIV_VAL 30\n",
		"sub/upstream.cpp":          `#include "priv.h"` + "\nextern \"C\" int internal_helper(void) { return PRIV_VAL; }\n",
		"sub/port.c":                "int internal_helper(void);\nint shell_api(void) { return internal_helper() + 12; }\n",
		"sub/include/shell.h":       "int shell_api(void);\n",
		"sub/shell_public.sym":      "shell_api\n",
		"app/main.c":                `#include "shell.h"` + "\nint main(void) { return shell_api() == 42 ? 0 : 1; }\n",
		"bad_app/main.c":            `#include "priv.h"` + "\nint main(void) { return PRIV_VAL; }\n",
	})

	privIface := regTarget("iface", api.TargetVoid).SetDefault(false).AddPublicIncludes("include")
	upstreamObj := regTarget("upstream", api.TargetObject).
		SetDefault(false).SetLinkable(false).
		AddFiles("upstream.cpp").
		AddPrivateDeps("//priv:iface")
	portObj := regTarget("port", api.TargetObject).
		SetDefault(false).SetLinkable(false).
		AddFiles("port.c")
	mergedObj := regTarget("lib", api.TargetObject).
		AddPublicIncludes("include").
		AddObjectInputs("upstream", "port").
		SetKeepGlobalSymbols("shell_public.sym")
	staticWrapped := regTarget("static_lib", api.TargetStatic).
		AddPublicIncludes("include").
		AddObjectInputs("upstream", "port")
	app := regTarget("app", api.TargetBinary).
		AddFiles("main.c").
		AddDeps("//sub:lib")

	targets := map[string]map[string]*api.Target{
		"//priv": {"iface": privIface},
		"//sub":  {"upstream": upstreamObj, "port": portObj, "lib": mergedObj, "static_lib": staticWrapped},
		"//app":  {"app": app},
	}
	meta := map[string]PkgBuildMeta{
		"//priv": {Container: "//", VisPath: "@local/priv"},
		"//sub":  {Container: "//", Deps: []string{"//priv"}, VisPath: "@local/sub"},
		"//app":  {Container: "//", Deps: []string{"//sub"}, VisPath: "@local/app"},
	}
	pkgDirs := map[string]string{
		"//priv": filepath.Join(root, "priv"),
		"//sub":  filepath.Join(root, "sub"),
		"//app":  filepath.Join(root, "app"),
	}

	graph, err := NewBuildGraph(targets, meta)
	if err != nil {
		t.Fatalf("NewBuildGraph: %v", err)
	}
	tc := &toolchain.Toolchain{Name: "host", Tools: tools}
	platform := api.Platform{OS: runtime.GOOS}
	dirs := make(map[string]*api.PkgDirs, len(pkgDirs))
	pkgs := make(map[string]*api.Package, len(pkgDirs))
	tcs := make(map[string]*toolchain.Toolchain, len(pkgDirs))
	for name, dir := range pkgDirs {
		dirs[name] = &api.PkgDirs{SourceDir: dir, BuildDir: filepath.Join(dir, "build")}
		pkgs[name] = api.NewPackage().SetName(name)
		tcs[name] = tc
	}
	env := testBuildEnv(dirs, pkgs, tcs, NewSession(nil), root)
	job := testBuildJob(graph, tc, env, api.ResolveBuildAxes(nil), platform, false)
	sched, err := job.Run()
	if err != nil {
		t.Fatalf("BuildJob.Run (merged C++ .o + SetKeepGlobalSymbols + TargetStatic): %v", err)
	}

	appBin := filepath.Join(root, "app", "build", "app")
	if out, err := exec.Command(appBin).CombinedOutput(); err != nil {
		t.Fatalf("running built app failed: %v\n%s", err, out)
	}

	appNode := graph.Nodes["//app:app"]
	resolvedApp, err := sched.resolveTarget(appNode)
	if err != nil {
		t.Fatalf("resolveTarget(app): %v", err)
	}
	privInc := filepath.Join(root, "priv", "include")
	if slices.Contains(resolvedApp.AllIncludes, privInc) {
		t.Fatalf("app AllIncludes leaked private include %q: %v", privInc, resolvedApp.AllIncludes)
	}

	writeTestFiles(t, root, map[string]string{
		"sub/upstream.cpp": `#include "priv.h"` + "\nextern \"C\" int internal_helper(void) { return PRIV_VAL + 1; }\n",
	})
	env2 := testBuildEnv(dirs, pkgs, tcs, NewSession(nil), root)
	job2 := testBuildJob(graph, tc, env2, api.ResolveBuildAxes(nil), platform, false)
	if _, err := job2.Run(); err != nil {
		t.Fatalf("incremental BuildJob.Run: %v", err)
	}
	if err := exec.Command(appBin).Run(); err == nil {
		t.Fatal("expected updated app to exit non-zero (43 != 42), confirming absorbed .o relinked")
	}

	badApp := regTarget("bad", api.TargetBinary).
		AddFiles("main.c").
		AddIncludes(filepath.Join(root, "priv", "include")).
		AddDeps("//sub:upstream")
	targetsBad := map[string]map[string]*api.Target{
		"//priv":    {"iface": privIface},
		"//sub":     {"upstream": regTarget("upstream", api.TargetStatic).AddFiles("port.c").AddPrivateDeps("//priv:iface")},
		"//bad_app": {"bad": badApp},
	}
	metaBad := map[string]PkgBuildMeta{
		"//priv":    {Container: "//", VisPath: "@local/priv"},
		"//sub":     {Container: "//", Deps: []string{"//priv"}, VisPath: "@local/sub"},
		"//bad_app": {Container: "//", Deps: []string{"//sub"}, VisPath: "@local/bad_app"},
	}
	sBad := makeTestSchedulerForRoot(t, root, targetsBad, metaBad, map[string]string{
		"//priv":    filepath.Join(root, "priv"),
		"//sub":     filepath.Join(root, "sub"),
		"//bad_app": filepath.Join(root, "bad_app"),
	})
	if err := sBad.BuildAll(); err == nil || !strings.Contains(err.Error(), "undeclared header dependency") {
		t.Fatalf("expected undeclared header dependency across AddPrivateDeps, got: %v", err)
	}
}

func TestCollectDepArtifactsNonLinkableMissingOutputAllowed(t *testing.T) {
	dir := t.TempDir()
	nonLink := regTarget("probe", api.TargetObject).SetLinkable(false)
	consumer := regTarget("app", api.TargetBinary).AddPrivateDeps("probe")
	absorbed := regTarget("merged", api.TargetObject).AddObjectInputs("probe")

	targets := map[string]map[string]*api.Target{
		"//pkg": {"probe": nonLink, "app": consumer, "merged": absorbed},
	}
	meta := map[string]PkgBuildMeta{
		"//pkg": {Container: "//"},
	}
	s := makeTestSchedulerForRoot(t, dir, targets, meta, map[string]string{
		"//pkg": dir,
	})

	res, err := s.collectDepArtifacts(s.graph.Nodes["//pkg:app"])
	if err != nil {
		t.Fatalf("non-linkable dep via AddPrivateDeps should not fail when output is absent: %v", err)
	}
	if len(res.artifacts) != 0 {
		t.Fatalf("non-linkable dep artifacts = %v, want empty", res.artifacts)
	}

	if _, err := s.collectDepArtifacts(s.graph.Nodes["//pkg:merged"]); err == nil || !strings.Contains(err.Error(), "object input artifact missing") {
		t.Fatalf("missing AddObjectInputs artifact err = %v, want object input artifact missing", err)
	}
}

func hasBuildNode(nodes []*BuildNode, fullName string) bool {
	for _, n := range nodes {
		if n != nil && n.FullName == fullName {
			return true
		}
	}
	return false
}

func hasLinkDep(deps []linkDep, fullName string) bool {
	for _, d := range deps {
		if d.Node != nil && d.Node.FullName == fullName {
			return true
		}
	}
	return false
}

func nodeNames(nodes []*BuildNode) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		if n != nil {
			out = append(out, n.FullName)
		}
	}
	return out
}
