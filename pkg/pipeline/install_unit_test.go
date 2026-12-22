package pipeline

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
)

func TestInstallRunManifestAndRollback(t *testing.T) {
	skipWithoutHostTools(t)
	s := sessionFixture(t)
	s.ctx.Context = context.Background()
	app := s.ctx.DepGraph.Packages["//app"]
	dep := s.ctx.DepGraph.Packages["//dep"]
	writeFile := func(dir, name, content string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(dep.Source.Dir, "dep.h", "/* dep */\n")
	writeFile(dep.Source.Dir, "dep-data.txt", "dep-data\n")
	writeFile(app.Source.Dir, "payload.txt", "payload-v1\n")
	writeFile(app.Source.Dir, "hook.txt", "hook-v1\n")

	dep.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("dep").SetKind(api.TargetVoid).SetDefault(true)
		ctx.AddInstalls("dep.h", "include/dep.h")
	})
	dep.Pkg.OnInstall(func(ctx *api.InstallContext) {
		ctx.AddInstalls("dep-data.txt", "share/dep-data.txt")
	})
	app.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).SetDefault(true).AddDeps("//dep:dep")
		ctx.AddInstalls("payload.txt", "share/payload.txt")
	})
	installCalls := 0
	app.Pkg.OnInstall(func(ctx *api.InstallContext) {
		installCalls++
		ctx.AddInstalls("hook.txt", "share/hook.txt")
	})

	if err := s.prepareAllPackages(); err != nil {
		t.Fatal(err)
	}
	if err := s.executeOnBuild(); err != nil {
		t.Fatal(err)
	}
	result, err := s.buildAndRunPipeline()
	if err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(s.ctx.Paths.ProjectDir, "install")
	if err := RunInstall(s.ctx, result, InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	if installCalls != 1 {
		t.Fatalf("OnInstall calls = %d, want 1", installCalls)
	}
	for rel, want := range map[string]string{
		"include/dep.h":      "/* dep */\n",
		"share/dep-data.txt": "dep-data\n",
		"share/payload.txt":  "payload-v1\n",
		"share/hook.txt":     "hook-v1\n",
	} {
		data, err := os.ReadFile(filepath.Join(prefix, filepath.FromSlash(rel)))
		if err != nil || string(data) != want {
			t.Errorf("installed %s = %q, %v", rel, data, err)
		}
	}
	mf, err := LoadInstallManifest(filepath.Join(prefix, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]InstallManifestEntry{}
	for _, entry := range mf.Packages {
		entries[entry.Name] = entry
	}
	if entries["//app"].Source != "local" || entries["//app"].Path != "app" || entries["//dep"].Path != "dep" {
		t.Fatalf("manifest entries = %+v", mf.Packages)
	}
	if len(result.InstallFiles) == 0 {
		t.Fatal("RunInstall recorded no installed files")
	}
	for _, f := range result.InstallFiles {
		if f.Source == "" || f.Destination == "" || f.Package == "" {
			t.Errorf("installed file missing metadata: %+v", f)
		}
	}

	// A custom prefix outside the project gets an ownership marker.
	custom := filepath.Join(t.TempDir(), "custom-prefix")
	if err := RunInstall(s.ctx, result, InstallOptions{Prefix: custom}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(custom, InstallOwnershipMarker)); err != nil {
		t.Fatalf("custom prefix ownership marker missing: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(custom, "share", "payload.txt")); err != nil || string(data) != "payload-v1\n" {
		t.Fatalf("custom prefix payload = %q, %v", data, err)
	}

	// A failed install preserves the previous delivery and manifest.
	writeFile(app.Source.Dir, "payload.txt", "payload-v2\n")
	app.Pkg.OnInstall(func(ctx *api.InstallContext) { panic("install failed") })
	err = RunInstall(s.ctx, result, InstallOptions{})
	if err == nil || !strings.Contains(err.Error(), "install failed") {
		t.Fatalf("failing RunInstall = %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(prefix, "share", "payload.txt")); err != nil || string(data) != "payload-v1\n" {
		t.Fatalf("failed install changed previous payload: %q, %v", data, err)
	}

	// Context cancellation before installation is reported without changes.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	old := s.ctx.Context
	s.ctx.Context = canceled
	if err := RunInstall(s.ctx, result, InstallOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled RunInstall = %v", err)
	}
	s.ctx.Context = old
}

func TestInstallPrefixValidationAndOptions(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	storage := filepath.Join(root, "storage")
	if err := os.MkdirAll(storage, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInstallPrefix(" ", project); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty prefix = %v", err)
	}
	if err := ValidateInstallPrefix(string(filepath.Separator), project); err == nil || !strings.Contains(err.Error(), "filesystem root") {
		t.Fatalf("root prefix = %v", err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInstallPrefix(file, project); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("file prefix = %v", err)
	}
	if err := ValidateInstallPrefix(project, project); err == nil {
		t.Fatal("accepted project root as prefix")
	}
	if err := ValidateInstallPrefix(filepath.Dir(project)+"/../"+filepath.Base(root), project); err == nil {
		t.Fatal("accepted ancestor of project as prefix")
	}
	if err := ValidateInstallPrefix(filepath.Join(project, "build", "x"), project); err == nil || !strings.Contains(err.Error(), "inside project root") {
		t.Fatalf("inside project prefix = %v", err)
	}
	if err := ValidateInstallPrefix(filepath.Join(project, "install", "sub"), project); err != nil {
		t.Fatalf("default install subtree rejected: %v", err)
	}
	if err := ValidateInstallPrefix(storage, project, storage); err == nil || !strings.Contains(err.Error(), "overlaps vmake storage") {
		t.Fatalf("storage prefix = %v", err)
	}
	if err := ValidateInstallPrefix(filepath.Join(project, "install"), project); err != nil {
		t.Fatalf("default install rejected: %v", err)
	}

	// Non-empty custom prefix without marker is refused; empty and marked prefixes pass.
	occupied := filepath.Join(root, "occupied")
	if err := os.MkdirAll(occupied, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(occupied, "existing"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInstallPrefix(occupied, project); err == nil || !strings.Contains(err.Error(), "non-empty custom install prefix") {
		t.Fatalf("occupied custom prefix = %v", err)
	}
	empty := filepath.Join(root, "empty")
	if err := os.MkdirAll(empty, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInstallPrefix(empty, project); err != nil {
		t.Fatalf("empty custom prefix rejected: %v", err)
	}
	if err := os.WriteFile(filepath.Join(occupied, InstallOwnershipMarker), []byte("vmake\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInstallPrefix(occupied, project); err != nil {
		t.Fatalf("marked custom prefix rejected: %v", err)
	}
	linkTarget := filepath.Join(root, "link-target")
	if err := os.MkdirAll(linkTarget, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(linkTarget, link); err != nil {
		if !fs.SymlinksSupported() {
			t.Skip(fs.SymlinkHint)
		}
		t.Fatal(err)
	}
	if err := ValidateInstallPrefix(link, project); err != nil {
		t.Fatalf("symlink prefix rejected: %v", err)
	}

	installer := build.NewArtifactInstaller(nil, nil, filepath.Join(root, "pref"))
	if _, err := (unitInstallOptions{unifiedPrefix: filepath.Join(root, "pref")}).packagePrefix("relative", nil, installer); err == nil || !strings.Contains(err.Error(), "multi-unit installs require one prefix") {
		t.Fatalf("multi-unit relative prefix = %v", err)
	}
	if _, err := (unitInstallOptions{unifiedPrefix: filepath.Join(root, "unified")}).packagePrefix(filepath.Join(root, "other"), nil, installer); err == nil || !strings.Contains(err.Error(), "multi-unit installs require one prefix") {
		t.Fatalf("multi-unit mismatched prefix = %v", err)
	}
	if got, err := (unitInstallOptions{unifiedPrefix: filepath.Join(root, "unified")}).packagePrefix(filepath.Join(root, "unified"), nil, installer); err != nil || got != "" {
		t.Fatalf("multi-unit matching prefix = %q, %v", got, err)
	}
	if got, err := (unitInstallOptions{}).packagePrefix("relative", nil, installer); err == nil || !strings.Contains(err.Error(), "absolute install prefix") || got != "" {
		t.Fatalf("relative prefix = %q, %v", got, err)
	}
	if got, err := (unitInstallOptions{}).packagePrefix(filepath.Join(root, "custom"), nil, installer); err != nil || got == "" {
		t.Fatalf("custom prefix = %q, %v", got, err)
	}
	if got, err := (unitInstallOptions{InstallOptions: InstallOptions{Prefix: filepath.Join(root, "override")}}).packagePrefix(filepath.Join(root, "other"), nil, installer); err != nil || got != "" {
		t.Fatalf("override prefix = %q, %v", got, err)
	}
	if got, err := (unitInstallOptions{}).packagePrefix("", nil, installer); err != nil || got != "" {
		t.Fatalf("empty package prefix = %q, %v", got, err)
	}
}

func TestValidateInstallPrefixReadOnly(t *testing.T) {
	root := canonicalTempDir(t)
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}

	if err := ValidateInstallPrefixReadOnly(" ", project); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty prefix = %v", err)
	}
	custom := filepath.Join(root, "custom-prefix")
	if err := ValidateInstallPrefixReadOnly(custom, project); err != nil {
		t.Fatalf("nonexistent custom prefix rejected: %v", err)
	}
	if _, err := os.Lstat(custom); !os.IsNotExist(err) {
		t.Fatalf("read-only validation created custom prefix: %v", err)
	}

	occupied := filepath.Join(root, "occupied")
	if err := os.MkdirAll(occupied, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(occupied, "keep"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInstallPrefixReadOnly(occupied, project); err == nil || !strings.Contains(err.Error(), "non-empty custom install prefix") {
		t.Fatalf("unowned non-empty prefix = %v", err)
	}
	target, _, projectRoot, err := validateInstallPrefixPath(occupied, project)
	if err != nil {
		t.Fatal(err)
	}
	tx := transactionForTarget(target, projectRoot)
	if err := os.MkdirAll(tx.holding, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInstallPrefixReadOnly(occupied, project); err != nil {
		t.Fatalf("pending recovery holding rejected read-only validation: %v", err)
	}
	if _, err := os.Stat(tx.holding); err != nil {
		t.Fatalf("read-only validation removed pending holding: %v", err)
	}
	if err := os.Remove(tx.holding); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tx.lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInstallPrefixReadOnly(occupied, project); err != nil {
		t.Fatalf("pending install lock rejected read-only validation: %v", err)
	}
	if _, err := os.Stat(tx.lock); err != nil {
		t.Fatalf("read-only validation removed pending lock: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(occupied, "keep")); err != nil || string(data) != "keep" {
		t.Fatalf("read-only validation changed prefix: %q, %v", data, err)
	}
}

func multiUnitInstallFixture(t *testing.T, name, payload string) UnitBuildResult {
	t.Helper()
	skipWithoutHostTools(t)
	s := sessionFixture(t)
	delete(s.ctx.DepGraph.Packages, "//dep")
	s.ctx.DepGraph.Order = []string{"//app"}
	s.ctx.DepGraph.Roots = []string{"//app"}
	s.needed = map[string]bool{"//app": true}
	s.ctx.Context = context.Background()
	app := s.ctx.DepGraph.Packages["//app"]
	if err := os.WriteFile(filepath.Join(app.Source.Dir, "payload.txt"), []byte(payload), 0644); err != nil {
		t.Fatal(err)
	}
	app.Pkg.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").SetKind(api.TargetVoid).SetDefault(true)
		ctx.AddInstalls("payload.txt", "share/payload.txt")
	})
	if err := s.prepareAllPackages(); err != nil {
		t.Fatal(err)
	}
	if err := s.executeOnBuild(); err != nil {
		t.Fatal(err)
	}
	result, err := s.buildAndRunPipeline()
	if err != nil {
		t.Fatal(err)
	}
	unit := singleUnitBuildResult(s.ctx, result, nil)
	unit.Name = name
	unit.Install = true
	return unit
}

func TestMultiUnitInstallDedupConflictAndErrors(t *testing.T) {
	unitA := multiUnitInstallFixture(t, "alpha", "same-payload\n")
	unitB := multiUnitInstallFixture(t, "beta", "same-payload\n")
	prefix := filepath.Join(canonicalTempDir(t), "prefix")
	result := &BuildResult{
		MultiUnit: true,
		Units: []UnitBuildResult{
			{Name: "skipped"},
			unitA,
			unitB,
		},
	}
	if err := installMultiUnitIntoPrefix(unitA.Ctx, result, InstallOptions{}, prefix, nil); err != nil {
		t.Fatal(err)
	}
	if len(result.InstallFiles) != 1 {
		t.Fatalf("installed files = %+v", result.InstallFiles)
	}
	file := result.InstallFiles[0]
	if file.Unit != "alpha" || strings.Join(file.Units, ",") != "alpha,beta" {
		t.Fatalf("deduplicated file attribution = %+v", file)
	}
	if file.Destination != filepath.Join(prefix, "share", "payload.txt") {
		t.Fatalf("destination = %q", file.Destination)
	}
	if data, err := os.ReadFile(file.Destination); err != nil || string(data) != "same-payload\n" {
		t.Fatalf("installed payload = %q, %v", data, err)
	}

	conflict := multiUnitInstallFixture(t, "gamma", "different-payload\n")
	result = &BuildResult{MultiUnit: true, Units: []UnitBuildResult{unitA, conflict}}
	err := installMultiUnitIntoPrefix(unitA.Ctx, result, InstallOptions{}, prefix, nil)
	if err == nil || !strings.Contains(err.Error(), "install conflict at \"share/payload.txt\"") || !strings.Contains(err.Error(), "sha256=") {
		t.Fatalf("conflicting install = %v", err)
	}

	badName := unitA
	badName.Name = "../escape"
	result = &BuildResult{MultiUnit: true, Units: []UnitBuildResult{badName}}
	if err := installMultiUnitIntoPrefix(unitA.Ctx, result, InstallOptions{}, prefix, nil); err == nil || !strings.Contains(err.Error(), "unit") {
		t.Fatalf("invalid unit name install = %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	result = &BuildResult{MultiUnit: true, Units: []UnitBuildResult{unitA}}
	if err := installMultiUnitIntoPrefix(&RuntimeContext{Context: canceled}, result, InstallOptions{}, prefix, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled unit install = %v", err)
	}
}

func TestFilesIdenticalAndFileSHA256(t *testing.T) {
	dir := canonicalTempDir(t)
	write := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	a := write("a", "same")
	b := write("b", "same")
	c := write("c", "other")
	same, prevHash, curHash, err := filesIdentical(a, a, "", a, a)
	if err != nil || !same || prevHash != "" || curHash != "" {
		t.Fatalf("identical source fast path = %v %q %q %v", same, prevHash, curHash, err)
	}
	same, prevHash, curHash, err = filesIdentical(a, a, "", b, b)
	if err != nil || !same || prevHash == "" || prevHash != curHash {
		t.Fatalf("identical content across sources = %v %q %q %v", same, prevHash, curHash, err)
	}
	same, prevHash, curHash, err = filesIdentical("", a, "", "", b)
	if err != nil || !same || prevHash != curHash || prevHash == "" {
		t.Fatalf("identical content = %v %q %q %v", same, prevHash, curHash, err)
	}
	same, prevHash, curHash, err = filesIdentical(a, a, "cached-prev", c, c)
	if err != nil || same || prevHash != "cached-prev" || curHash == "" || curHash == prevHash {
		t.Fatalf("different content = %v %q %q %v", same, prevHash, curHash, err)
	}
	if _, _, _, err := filesIdentical("", filepath.Join(dir, "missing-prev"), "", c, c); err == nil {
		t.Fatal("missing previous staged file succeeded")
	}
	if _, _, _, err := filesIdentical(a, a, "cached-prev", filepath.Join(dir, "missing-cur"), ""); err == nil {
		t.Fatal("missing current staged file succeeded")
	}
	if sum, err := fileSHA256(a); err != nil || len(sum) != 64 {
		t.Fatalf("fileSHA256 = %q, %v", sum, err)
	}
	if _, err := fileSHA256(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("fileSHA256 accepted missing file")
	}
}
