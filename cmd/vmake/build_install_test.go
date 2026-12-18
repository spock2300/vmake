package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/pipeline"
	"github.com/spock2300/vmake/pkg/resolver"
)

func runInstallCLI(t *testing.T, project, state, prefix, wantError string) {
	t.Helper()
	args := []string{"build", "-i", "-j", "1"}
	if prefix != "" {
		args = append(args, "--prefix", prefix)
	}
	env := []string{"HOME=" + state, "VMAKE_HOME=" + state, "VMAKE_CACHE=" + filepath.Join(state, "cache")}
	out, stderr, code := runCLI(t, project, state, env, args...)
	if wantError == "" {
		if code != 0 {
			t.Fatalf("build -i: exit %d: %s%s", code, out, stderr)
		}
		return
	}
	if code == 0 || !strings.Contains(stderr, wantError) {
		t.Errorf("build -i: exit %d, want error containing %q: %s%s", code, wantError, out, stderr)
	}
	switch wantError {
	case "AddInstalls:", "SetInstallDir:":
		if !strings.Contains(stderr, "relative to the install prefix") {
			t.Errorf("missing destination rule: %s", stderr)
		}
	case "multi-unit":
		if !strings.Contains(stderr, "SetInstallDir") || !strings.Contains(stderr, "--prefix") {
			t.Errorf("missing prefix guidance: %s", stderr)
		}
	}
	if report := loadBuildReport(t, project); report.Status != "failed" || len(report.Artifacts) != 0 {
		t.Errorf("status = %s, artifacts = %+v", report.Status, report.Artifacts)
	}
}

func TestInstallRejectsEscapingDeclarations(t *testing.T) {
	for _, tc := range []struct{ op, build, install string }{
		{"SetInstallDir", `target.SetInstallDir("../escaped")`, ""},
		{"AddInstalls", `c.AddInstalls("data.txt", "../../extra-escape")`, ""},
		{"OnInstall", "", `c.AddInstalls("data.txt", "../../extra-escape")`},
	} {
		for _, custom := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/custom=%t", tc.op, custom), func(t *testing.T) {
				root := canonicalTempDir(t)
				project := filepath.Join(root, "project")
				prefix, override := filepath.Join(project, "install"), ""
				if custom {
					prefix = filepath.Join(root, "delivery", "prefix")
					override = prefix
				}
				writeCLIFiles(t, project, map[string]string{
					"data.txt": "data",
					"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		target := c.Target("app").SetKind(api.TargetVoid).SetInstall(true).AddInputs("build.go").AddOutputs("data.txt")
		target.SetBuildFunc(func(p *api.Package) error { return nil })
		` + tc.build + `
	})
	p.OnInstall(func(c *api.InstallContext) { ` + tc.install + ` })
}`,
				})
				op := tc.op
				if op == "OnInstall" {
					op = "AddInstalls"
				}
				runInstallCLI(t, project, canonicalTempDir(t), override, op+":")
				for _, path := range []string{filepath.Join(filepath.Dir(prefix), "escaped"), filepath.Join(root, "extra-escape"), prefix} {
					if _, err := os.Lstat(path); !os.IsNotExist(err) {
						t.Errorf("unexpected path %s after rejection: %v", path, err)
					}
				}
			})
		}
	}
}

func TestInstallRejectsSymlinksAndRestoresPreviousDelivery(t *testing.T) {
	if !fs.SymlinksSupported() {
		t.Skip("symlinks unavailable")
	}
	for _, tc := range []struct {
		name, link    string
		custom, multi bool
	}{
		{"default", "share", false, false},
		{"custom", "share", true, false},
		{"multi", "share", false, true},
		{"manifest", "manifest.json", false, false},
		{"manifest-temp", "manifest.json.tmp", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := canonicalTempDir(t), canonicalTempDir(t)
			project, outside := filepath.Join(root, "project"), filepath.Join(root, "outside")
			prefix, override := filepath.Join(project, "install"), ""
			previous := map[string]string{"old": "original", "manifest.json": "previous"}
			if tc.custom {
				prefix = filepath.Join(root, "delivery")
				override = prefix
				previous[installOwnershipMarker] = "vmake\n"
			}
			writeCLIFiles(t, prefix, previous)
			if tc.multi {
				writeCLIFiles(t, project, map[string]string{"configs/default.json": `{"version":"1","units":{"app":{"root":"//"}}}`})
			}
			if err := os.Mkdir(outside, 0755); err != nil {
				t.Fatal(err)
			}
			target := outside
			if tc.link != "share" {
				target = filepath.Join(outside, "leak")
			}
			writeCLIFiles(t, project, map[string]string{
				"data.txt": "new",
				"build.go": fmt.Sprintf(`package main
import ("os"; "github.com/spock2300/vmake/pkg/api")
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid)
		c.AddInstalls("data.txt", "share/new")
	})
	p.OnInstall(func(c *api.InstallContext) {
		if err := os.Symlink(%q, %q); err != nil { panic(err) }
	})
}`, target, filepath.Join(prefix, tc.link)),
			})
			runInstallCLI(t, project, state, override, "symlink")
			if files, err := os.ReadDir(outside); err != nil || len(files) != 0 {
				t.Errorf("outside contents: %v, %v", files, err)
			}
			for name, want := range previous {
				if data, err := os.ReadFile(filepath.Join(prefix, name)); err != nil || string(data) != want {
					t.Errorf("previous %s not restored: %q, %v", name, data, err)
				}
			}
			writeCLIFiles(t, project, map[string]string{"build.go": installPrefixScript("", "share/new")})
			runInstallCLI(t, project, state, override, "")
			if data, err := os.ReadFile(filepath.Join(prefix, "share", "new")); err != nil || string(data) != "new" {
				t.Fatalf("retry: %q, %v", data, err)
			}
		})
	}
}

func checkNoInstallStaging(t *testing.T, project, prefix string) {
	t.Helper()
	for _, pattern := range []string{
		filepath.Join(project, ".vmake", "_install"),
		filepath.Join(filepath.Dir(prefix), "."+filepath.Base(prefix)+".vmake-installing"),
		filepath.Join(filepath.Dir(prefix), ".vmake-unit-install-*"),
		filepath.Join(filepath.Dir(prefix), ".vmake-install-start-*"),
		filepath.Join(filepath.Dir(prefix), ".vmake-install-retired-*"),
	} {
		if staged, err := filepath.Glob(pattern); err != nil || len(staged) != 0 {
			t.Errorf("staging after rollback: %v, %v", staged, err)
		}
	}
}

func TestInstallRejectsReservedMetadataPaths(t *testing.T) {
	for _, path := range []string{"manifest.json", "manifest.json.tmp", ".vmake-install", ".vmake-install.tmp", ".vmake-install/", ".vmake-install.tmp/"} {
		for _, multi := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/multi=%t", path, multi), func(t *testing.T) {
				name := strings.TrimSuffix(path, "/")
				root, state := canonicalTempDir(t), canonicalTempDir(t)
				project := filepath.Join(root, "project")
				prefix, override := filepath.Join(project, "install"), ""
				previous := map[string]string{"old": "original", "manifest.json": "previous"}
				pkg, src, dest, retry := project, "data/"+name, "", "share/"+name
				if strings.HasSuffix(name, ".tmp") {
					dest = "."
				}
				if multi || strings.HasPrefix(name, installOwnershipMarker) {
					previous[installOwnershipMarker] = "vmake\n"
				}
				if multi {
					prefix = filepath.Join(root, "delivery")
					override = prefix
					writeCLIFiles(t, project, map[string]string{
						"vmake.json":           `{"roots":["//a","//b"]}`,
						"configs/default.json": `{"version":"1","units":{"a":{"root":"//a"},"b":{"root":"//b"}}}`,
						"a/build.go":           installPrefixScript("", "a.txt"),
						"a/data.txt":           "A",
					})
					pkg, src, retry = filepath.Join(project, "b"), "data", "share"
				}
				writeCLIFiles(t, prefix, previous)
				if path != name {
					src, dest, retry = "empty", name, "share/"+name
					if err := os.MkdirAll(filepath.Join(pkg, src), 0755); err != nil {
						t.Fatal(err)
					}
				}
				script := func(dest string) string {
					return fmt.Sprintf(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("pack").SetKind(api.TargetVoid)
		c.AddInstalls("new.txt", "new.txt")
		c.AddInstalls(%q, %q)
	})
}`, src, dest)
				}
				writeCLIFiles(t, pkg, map[string]string{"build.go": script(dest), "new.txt": "new", "data/" + name: "payload"})
				runInstallCLI(t, project, state, override, "reserved")
				if files, err := os.ReadDir(prefix); err != nil || len(files) != len(previous) {
					t.Errorf("unexpected files after rollback: %v, %v", files, err)
				}
				for file, want := range previous {
					if got, err := os.ReadFile(filepath.Join(prefix, file)); err != nil || string(got) != want {
						t.Errorf("previous %s not restored: %q, %v", file, got, err)
					}
				}
				checkNoInstallStaging(t, project, prefix)
				if path != name {
					writeCLIFiles(t, pkg, map[string]string{"empty/asset": "payload"})
					name += "/asset"
				}
				writeCLIFiles(t, pkg, map[string]string{"build.go": script(retry)})
				runInstallCLI(t, project, state, override, "")
				if got, err := os.ReadFile(filepath.Join(prefix, "share", name)); err != nil || string(got) != "payload" {
					t.Errorf("retry: %q, %v", got, err)
				}
				if _, err := pipeline.LoadInstallManifest(filepath.Join(prefix, "manifest.json")); err != nil {
					t.Errorf("retry manifest: %v", err)
				}
				if multi {
					if marker, err := os.ReadFile(filepath.Join(prefix, installOwnershipMarker)); err != nil || string(marker) != "vmake\n" {
						t.Errorf("retry ownership marker: %q, %v", marker, err)
					}
				}
			})
		}
	}
}

func TestInstallManifestRequiresProjectRoot(t *testing.T) {
	prefix := t.TempDir()
	ctx := &RuntimeContext{DepGraph: resolver.NewGraph()}
	if err := pipeline.WriteManifest(ctx, &BuildResult{}, prefix); err == nil || !strings.Contains(err.Error(), "project root") {
		t.Fatalf("expected missing project root error, got %v", err)
	}
	if entries, err := os.ReadDir(prefix); err != nil || len(entries) != 0 {
		t.Errorf("expected untouched prefix, got %v, %v", entries, err)
	}
}

func TestInstallRejectsMetadataDirectoryAndFileAlias(t *testing.T) {
	for _, kind := range []string{"directory", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			prefix := t.TempDir()
			reserved := filepath.Join(prefix, ".vmake-install.tmp")
			dest := filepath.Join(prefix, "payload")
			if kind == "directory" {
				dest = filepath.Join(reserved, "payload")
			}
			writeExtensionFile(t, dest, "artifact")
			if kind == "hardlink" {
				if err := os.Link(dest, reserved); err != nil {
					t.Skipf("hardlinks unavailable: %v", err)
				}
			}
			ctx := &RuntimeContext{DepGraph: resolver.NewGraph(), Paths: &pipeline.Paths{ProjectDir: t.TempDir()}}
			result := &BuildResult{InstallFiles: []build.InstalledFile{{Destination: dest}}}
			if err := pipeline.WriteManifest(ctx, result, prefix); err == nil || !strings.Contains(err.Error(), "reserved") {
				t.Errorf("expected reserved metadata conflict, got %v", err)
			}
			if _, err := os.Lstat(filepath.Join(prefix, "manifest.json")); !os.IsNotExist(err) {
				t.Errorf("manifest published despite conflict: %v", err)
			}
		})
	}
}

func TestInstallRejectsNonRegularOwnershipMarkers(t *testing.T) {
	testInstallRejectsMarker(t, "directory", os.ModeDir, func(t *testing.T, marker string) {
		if err := os.Mkdir(marker, 0755); err != nil {
			t.Fatal(err)
		}
	})
	testInstallRejectsMarker(t, "symlink", os.ModeSymlink, func(t *testing.T, marker string) {
		if err := os.Symlink(filepath.Join(filepath.Dir(marker), "keep"), marker); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	})
}

func testInstallRejectsMarker(t *testing.T, kind string, wantType os.FileMode, create func(*testing.T, string)) {
	t.Helper()
	for _, mode := range []string{"cli", "package", "default"} {
		t.Run(mode+"/"+kind, func(t *testing.T) {
			root, state := canonicalTempDir(t), canonicalTempDir(t)
			project, prefix := filepath.Join(root, "project"), filepath.Join(root, "custom")
			var override, pkg string
			switch mode {
			case "cli":
				override = prefix
			case "package":
				pkg = prefix
			case "default":
				prefix = filepath.Join(project, "install")
			}
			writeCLIFiles(t, project, map[string]string{"build.go": installPrefixScript(pkg, "new"), "data.txt": "payload"})
			writeCLIFiles(t, prefix, map[string]string{"keep": "original"})
			marker := filepath.Join(prefix, installOwnershipMarker)
			create(t, marker)
			before, err := os.Lstat(marker)
			if err != nil || before.Mode().Type() != wantType {
				t.Fatalf("expected %s marker: %v, %v", kind, before, err)
			}
			runInstallCLI(t, project, state, override, "regular file")
			checkNoInstallStaging(t, project, prefix)
			if after, err := os.Lstat(marker); err != nil || !os.SameFile(before, after) {
				t.Errorf("invalid marker replaced: %v, %v", after, err)
			}
			if got, err := os.ReadFile(filepath.Join(prefix, "keep")); err != nil || string(got) != "original" {
				t.Errorf("changed previous content: %q, %v", got, err)
			}
			if files, err := os.ReadDir(prefix); err != nil || len(files) != 2 {
				t.Errorf("unexpected install contents: %v, %v", files, err)
			}
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			writeCLIFiles(t, prefix, map[string]string{installOwnershipMarker: "vmake\n"})
			runInstallCLI(t, project, state, override, "")
			if data, err := os.ReadFile(filepath.Join(prefix, "new")); err != nil || string(data) != "payload" {
				t.Errorf("retry: %q, %v", data, err)
			}
		})
	}
}

func TestInstallProtectsPackagePrefixMarker(t *testing.T) {
	for _, kind := range []string{"file", "recursive", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			root, state := canonicalTempDir(t), canonicalTempDir(t)
			project, custom := filepath.Join(root, "project"), filepath.Join(root, "custom")
			prefix := filepath.Join(project, "install")
			writeCLIFiles(t, prefix, map[string]string{"old": "original", "manifest.json": "previous"})
			writeCLIFiles(t, custom, map[string]string{installOwnershipMarker: "legacy\n", "keep": "retained"})
			marker := filepath.Join(custom, installOwnershipMarker)
			before, err := os.Lstat(marker)
			if err != nil {
				t.Fatal(err)
			}
			dest, retry := installOwnershipMarker, "share/"+installOwnershipMarker
			inputs := map[string]string{"data.txt": "payload"}
			switch kind {
			case "recursive":
				dest, retry = ".", "share"
				inputs = map[string]string{"data.txt/" + installOwnershipMarker: "payload"}
			case "hardlink":
				dest = "alias"
				if err := os.Link(marker, filepath.Join(custom, dest)); err != nil {
					t.Skipf("hardlinks unavailable: %v", err)
				}
			}
			inputs["build.go"] = installPrefixScript(custom, dest)
			writeCLIFiles(t, project, inputs)
			runInstallCLI(t, project, state, "", "reserved")
			checkNoInstallStaging(t, project, prefix)
			if after, err := os.Lstat(marker); err != nil || !os.SameFile(before, after) {
				t.Errorf("marker replaced: %v, %v", after, err)
			}
			for path, want := range map[string]string{
				marker: "legacy\n", filepath.Join(custom, "keep"): "retained",
				filepath.Join(prefix, "old"): "original", filepath.Join(prefix, "manifest.json"): "previous",
			} {
				if got, err := os.ReadFile(path); err != nil || string(got) != want {
					t.Errorf("changed %s: %q, %v", path, got, err)
				}
			}
			writeCLIFiles(t, project, map[string]string{"build.go": installPrefixScript(custom, retry)})
			runInstallCLI(t, project, state, "", "")
			if got, err := os.ReadFile(filepath.Join(custom, "share", installOwnershipMarker)); err != nil || string(got) != "payload" {
				t.Errorf("retry: %q, %v", got, err)
			}
			if got, err := os.ReadFile(marker); err != nil || string(got) != "legacy\n" {
				t.Errorf("retry rewrote legacy marker: %q, %v", got, err)
			}
		})
	}
}

func TestInstallRejectsMarkerBeforeClaimingPackagePrefix(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	project, custom := filepath.Join(root, "project"), filepath.Join(root, "custom")
	if err := os.Mkdir(custom, 0755); err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(project, "install")
	install := func(payload, dest, wantError string) {
		t.Helper()
		writeCLIFiles(t, project, map[string]string{
			"data.txt": payload,
			"build.go": fmt.Sprintf(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid)
		c.AddInstalls("data.txt", "earlier")
		c.AddInstalls("data.txt", %q)
	})
	p.OnInstall(func(c *api.InstallContext) { c.SetPrefix(%q) })
}`, dest, custom),
		})
		runInstallCLI(t, project, state, "", wantError)
		checkNoInstallStaging(t, project, prefix)
	}
	writeCLIFiles(t, prefix, map[string]string{"old": "original"})
	install("payload", installOwnershipMarker, "reserved")
	if entries, err := os.ReadDir(custom); err != nil || len(entries) != 0 {
		t.Errorf("claimed external prefix before rejecting marker conflict: %v, %v", entries, err)
	}
	if got, err := os.ReadFile(filepath.Join(prefix, "old")); err != nil || string(got) != "original" {
		t.Errorf("changed previous install: %q, %v", got, err)
	}
	checkDelivery := func(payload string) {
		t.Helper()
		for name, want := range map[string]string{
			installOwnershipMarker: "vmake\n",
			"earlier":              payload,
			"share/.vmake-install": payload,
		} {
			if got, err := os.ReadFile(filepath.Join(custom, name)); err != nil || string(got) != want {
				t.Errorf("package delivery %s: got %q, %v; want %q", name, got, err, want)
			}
		}
	}
	for range 2 {
		install("payload", "share/.vmake-install", "")
		checkDelivery("payload")
	}
	manifest := filepath.Join(prefix, "manifest.json")
	previous, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	install("updated", installOwnershipMarker, "reserved")
	checkDelivery("payload")
	if got, err := os.ReadFile(manifest); err != nil || string(got) != string(previous) {
		t.Errorf("changed previous manifest: %q, %v", got, err)
	}
	install("updated", "share/.vmake-install", "")
	checkDelivery("updated")
}

func TestInstallChecksGlobalMetadataBeforeClaimingPackagePrefix(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	project, custom := filepath.Join(root, "project"), filepath.Join(root, "custom")
	writeCLIFiles(t, project, map[string]string{
		"vmake.json":  `{"roots":["//a","//b"]}`,
		"a/build.go":  installPrefixScript(custom, "a.txt"),
		"a/data.txt":  "A",
		"b/build.go":  installPrefixScript("", "manifest.json.tmp"),
		"b/data.txt":  "B",
		"install/old": "original",
	})
	runInstallCLI(t, project, state, "", "reserved")
	checkNoInstallStaging(t, project, filepath.Join(project, "install"))
	if _, err := os.Lstat(custom); !os.IsNotExist(err) {
		t.Errorf("created package prefix despite a global metadata conflict: %v", err)
	}
	writeCLIFiles(t, project, map[string]string{"b/build.go": installPrefixScript("", "share/manifest.json.tmp")})
	runInstallCLI(t, project, state, "", "")
	if got, err := os.ReadFile(filepath.Join(custom, installOwnershipMarker)); err != nil || string(got) != "vmake\n" {
		t.Errorf("retry marker: %q, %v", got, err)
	}
}

func TestInstallChecksMetadataAtResolvedPrefix(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	project, delivery, custom := filepath.Join(root, "project"), filepath.Join(root, "delivery"), filepath.Join(root, "custom")
	writeCLIFiles(t, delivery, map[string]string{installOwnershipMarker: "legacy\n", "manifest.json": "previous"})
	writeCLIFiles(t, project, map[string]string{
		"vmake.json": `{"roots":["//a","//b"]}`,
		"a/build.go": installPrefixScript(custom, "a.txt"),
		"a/data.txt": "A",
		"b/build.go": installPrefixScript(delivery, "manifest.json"),
		"b/data.txt": "B",
	})
	if err := os.Symlink(delivery, filepath.Join(project, "install")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	runInstallCLI(t, project, state, "", "reserved")
	checkNoInstallStaging(t, project, delivery)
	if _, err := os.Lstat(custom); !os.IsNotExist(err) {
		t.Errorf("claimed package prefix before detecting global root alias: %v", err)
	}
	for name, want := range map[string]string{installOwnershipMarker: "legacy\n", "manifest.json": "previous"} {
		if got, err := os.ReadFile(filepath.Join(delivery, name)); err != nil || string(got) != want {
			t.Errorf("changed previous %s: %q, %v", name, got, err)
		}
	}
	writeCLIFiles(t, project, map[string]string{"b/build.go": installPrefixScript(delivery, "share/manifest.json")})
	runInstallCLI(t, project, state, "", "")
	if got, err := os.ReadFile(filepath.Join(delivery, "share", "manifest.json")); err != nil || string(got) != "B" {
		t.Errorf("retry via alias: %q, %v", got, err)
	}
}

func TestInstallCLIOverrideProtectsEffectiveMarker(t *testing.T) {
	for _, multi := range []bool{false, true} {
		t.Run(fmt.Sprintf("multi=%t", multi), func(t *testing.T) {
			root, state := canonicalTempDir(t), canonicalTempDir(t)
			project, cli, ignored := filepath.Join(root, "project"), filepath.Join(root, "cli"), filepath.Join(root, "ignored")
			writeCLIFiles(t, cli, map[string]string{installOwnershipMarker: "legacy\n", "old": "original", "manifest.json": "previous"})
			pkg := project
			if multi {
				writeCLIFiles(t, project, map[string]string{
					"vmake.json":           `{"roots":["//a","//b"]}`,
					"configs/default.json": `{"version":"1","units":{"a":{"root":"//a"},"b":{"root":"//b"}}}`,
					"a/build.go":           installPrefixScript(ignored, "other"),
					"a/data.txt":           "other",
				})
				pkg = filepath.Join(project, "b")
			}
			writeCLIFiles(t, pkg, map[string]string{"build.go": installPrefixScript(ignored, installOwnershipMarker), "data.txt": "payload"})
			runInstallCLI(t, project, state, cli, "reserved")
			checkNoInstallStaging(t, project, cli)
			for name, want := range map[string]string{installOwnershipMarker: "legacy\n", "old": "original", "manifest.json": "previous"} {
				if got, err := os.ReadFile(filepath.Join(cli, name)); err != nil || string(got) != want {
					t.Errorf("changed previous %s: %q, %v", name, got, err)
				}
			}
			writeCLIFiles(t, pkg, map[string]string{"build.go": installPrefixScript(ignored, "share/.vmake-install")})
			runInstallCLI(t, project, state, cli, "")
			for name, want := range map[string]string{installOwnershipMarker: "vmake\n", "share/.vmake-install": "payload"} {
				if got, err := os.ReadFile(filepath.Join(cli, name)); err != nil || string(got) != want {
					t.Errorf("CLI retry %s: %q, %v", name, got, err)
				}
			}
			if _, err := os.Lstat(ignored); !os.IsNotExist(err) {
				t.Errorf("overridden package prefix was touched: %v", err)
			}
		})
	}
}

func TestInstallProtectsNestedPackagePrefixMarker(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	project, custom := filepath.Join(root, "project"), filepath.Join(root, "custom")
	nested := filepath.Join(custom, "share")
	writeCLIFiles(t, project, map[string]string{
		"vmake.json":                      `{"roots":["//a","//b"]}`,
		"a/data.txt/share/.vmake-install": "payload",
	})
	for _, tc := range []struct{ dest, prefix string }{
		{".", nested},
		{"assets", filepath.Join(custom, installOwnershipMarker)},
	} {
		writeCLIFiles(t, project, map[string]string{
			"a/build.go": installPrefixScript(custom, tc.dest),
			"b/build.go": installPrefixScript(tc.prefix, "b.txt"),
		})
		runInstallCLI(t, project, state, "", "reserved")
		checkNoInstallStaging(t, project, filepath.Join(project, "install"))
		if _, err := os.Lstat(custom); !os.IsNotExist(err) {
			t.Fatalf("claimed overlapping package prefixes %s: %v", tc.prefix, err)
		}
	}
	writeCLIFiles(t, project, map[string]string{
		"a/build.go": installPrefixScript(custom, "assets"),
		"b/build.go": installPrefixScript(nested, "b.txt"),
		"b/data.txt": "B",
	})
	runInstallCLI(t, project, state, "", "")
	if got, err := os.ReadFile(filepath.Join(custom, "assets", "share", installOwnershipMarker)); err != nil || string(got) != "payload" {
		t.Errorf("retry payload: %q, %v", got, err)
	}
	for _, prefix := range []string{custom, nested} {
		if got, err := os.ReadFile(filepath.Join(prefix, installOwnershipMarker)); err != nil || string(got) != "vmake\n" {
			t.Errorf("marker at %s: %q, %v", prefix, got, err)
		}
	}
}

func TestInstallAllowsPackagePrefixMetadataNames(t *testing.T) {
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	project, custom := filepath.Join(root, "project"), filepath.Join(root, "custom")
	writeCLIFiles(t, project, map[string]string{"data.txt": "payload"})
	for _, name := range []string{"manifest.json", "manifest.json.tmp", ".vmake-install.tmp", "share/.vmake-install"} {
		writeCLIFiles(t, project, map[string]string{"build.go": installPrefixScript(custom, name)})
		runInstallCLI(t, project, state, "", "")
		if got, err := os.ReadFile(filepath.Join(custom, name)); err != nil || string(got) != "payload" {
			t.Errorf("package prefix %s: %q, %v", name, got, err)
		}
		if got, err := os.ReadFile(filepath.Join(custom, installOwnershipMarker)); err != nil || string(got) != "vmake\n" {
			t.Errorf("root marker after installing %s: %q, %v", name, got, err)
		}
	}
}

func installPrefixScript(prefix, dest string) string {
	return fmt.Sprintf(`package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(c *api.BuildContext) {
		c.Target("app").SetKind(api.TargetVoid)
		c.AddInstalls("data.txt", %q)
	})
	p.OnInstall(func(c *api.InstallContext) { c.SetPrefix(%q) })
}`, dest, prefix)
}

func TestInstallReusesBuildDeclaration(t *testing.T) {
	root := t.TempDir()
	input := filepath.Join(root, "data.txt")
	if err := os.WriteFile(input, []byte("declared once"), 0644); err != nil {
		t.Fatal(err)
	}
	var declarations, installs int
	pkg := api.NewPackage().SetName("app")
	pkg.OnBuild(func(ctx *api.BuildContext) {
		declarations++
		ctx.Target("data").SetKind(api.TargetVoid)
		ctx.AddInstalls("data.txt", "share/data.txt")
	})
	pkg.OnInstall(func(*api.InstallContext) { installs++ })
	buildRes, err := api.BindEvalBuild(api.BindBuildInput{WorkDir: root, Facts: testBuildFacts(t, pkg, "app", root)})
	if err != nil {
		t.Fatal(err)
	}
	declared := buildRes.Ctx
	targets := map[string]map[string]*api.Target{"app": buildRes.Targets}
	graph, err := build.NewBuildGraph(targets, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := &RuntimeContext{Config: &config.ConfigFile{}}
	dirs := map[string]*api.PkgDirs{"app": {SourceDir: root, BuildDir: filepath.Join(root, "build")}}
	result := &BuildResult{AllTargets: targets, Graph: graph, PkgDirs: dirs, BuildCtxs: map[string]*api.BuildContext{"app": declared}}
	installer := build.NewArtifactInstaller(graph, dirs, filepath.Join(root, "install"))
	if err := pipeline.InstallOnePackage(ctx, "app", &resolver.PackageNode{Pkg: pkg}, result, installer, nil, map[string]*api.Option{}, prefixFlag); err != nil {
		t.Fatal(err)
	}
	if err := installer.InstallAll(nil); err != nil {
		t.Fatal(err)
	}
	if declarations != 1 || installs != 1 {
		t.Fatalf("OnBuild=%d OnInstall=%d", declarations, installs)
	}
	if data, err := os.ReadFile(filepath.Join(root, "install", "share", "data.txt")); err != nil || string(data) != "declared once" {
		t.Fatalf("declaration install item: %q, %v", data, err)
	}
}

func TestValidateInstallPrefixRejectsDestructiveTargets(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(project, 0755); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"", project, root, filepath.Dir(root)} {
		if err := pipeline.ValidateInstallPrefix(prefix, project); err == nil {
			t.Errorf("pipeline.ValidateInstallPrefix(%q) accepted a destructive target", prefix)
		}
	}
	if err := pipeline.ValidateInstallPrefix(filepath.Join(project, "src"), project); err == nil {
		t.Errorf("project subdirectory accepted as install prefix")
	}
	if cwd, err := os.Getwd(); err == nil {
		if err := pipeline.ValidateInstallPrefix(cwd, project); err == nil {
			t.Errorf("current working directory accepted as install prefix")
		}
	}
	if err := pipeline.ValidateInstallPrefix(filepath.Join(project, "install"), project); err != nil {
		t.Errorf("project-local prefix rejected: %v", err)
	}
	if err := pipeline.ValidateInstallPrefix(filepath.Join(project, "install", "nested"), project); err != nil {
		t.Errorf("default install subdirectory rejected: %v", err)
	}
	storage := filepath.Join(root, "vmake-state")
	if err := os.MkdirAll(filepath.Join(storage, "cache"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.ValidateInstallPrefix(filepath.Join(storage, "cache"), project, storage); err == nil {
		t.Error("vmake storage subdirectory accepted as install prefix")
	}
	regular := filepath.Join(root, "not-a-directory")
	if err := os.WriteFile(regular, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.ValidateInstallPrefix(regular, project); err == nil {
		t.Error("regular file accepted as install prefix")
	}
	nonEmpty := filepath.Join(root, "existing-custom")
	if err := os.MkdirAll(nonEmpty, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "keep"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.ValidateInstallPrefix(nonEmpty, project); err == nil {
		t.Error("non-empty custom install prefix accepted without an ownership marker")
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, installOwnershipMarker), []byte("vmake\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.ValidateInstallPrefix(nonEmpty, project); err != nil {
		t.Errorf("owned custom install prefix rejected: %v", err)
	}
	empty := filepath.Join(root, "empty-custom")
	if err := os.MkdirAll(empty, 0755); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.ValidateInstallPrefix(empty, project); err != nil {
		t.Errorf("empty custom install prefix rejected: %v", err)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if err := pipeline.ValidateInstallPrefix(home, project); err == nil {
			t.Errorf("home directory accepted as install prefix")
		}
	}
	if runtime.GOOS != "windows" {
		if err := pipeline.ValidateInstallPrefix(string(filepath.Separator), project); err == nil {
			t.Errorf("filesystem root accepted as install prefix")
		}
	}
}

func TestValidateInstallPrefixFollowsSymlinkedDirectory(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	outside := filepath.Join(root, "outside")
	for _, dir := range []string{project, outside} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "install-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := pipeline.ValidateInstallPrefix(link, project); err != nil {
		t.Fatalf("symlinked install directory rejected: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outside, "keep"), []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.ValidateInstallPrefix(link, project); err == nil {
		t.Error("non-empty symlinked install directory accepted without an ownership marker")
	}
	fileTarget := filepath.Join(root, "file-target")
	if err := os.WriteFile(fileTarget, []byte("keep"), 0644); err != nil {
		t.Fatal(err)
	}
	fileLink := filepath.Join(root, "file-link")
	if err := os.Symlink(fileTarget, fileLink); err != nil {
		t.Fatal(err)
	}
	if err := pipeline.ValidateInstallPrefix(fileLink, project); err == nil {
		t.Error("symlink to a regular file accepted as install prefix")
	}
}

func TestInstallRejectsUnsafeSymlinkedDefaultPrefix(t *testing.T) {
	if !fs.SymlinksSupported() {
		t.Skip("symlinks unavailable")
	}
	for _, tc := range []struct{ name, target, want string }{
		{"source", "project/src", "inside project root"},
		{"external", "external", "non-empty custom install prefix"},
		{"explicit", "external", "non-empty custom install prefix"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := canonicalTempDir(t), canonicalTempDir(t)
			project, target := filepath.Join(root, "project"), filepath.Join(root, tc.target)
			writeCLIFiles(t, project, map[string]string{"build.go": installPrefixScript("", "new"), "data.txt": "data"})
			if err := os.Mkdir(target, 0755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(project, "install")
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if tc.name == "source" {
				t.Run("empty", func(t *testing.T) {
					runInstallCLI(t, project, state, "", tc.want)
					if files, err := os.ReadDir(target); err != nil || len(files) != 0 {
						t.Errorf("changed empty source directory: %v, %v", files, err)
					}
				})
			}
			writeCLIFiles(t, target, map[string]string{"keep": "original"})
			override := ""
			if tc.name == "explicit" {
				override = target
			}
			runInstallCLI(t, project, state, override, tc.want)
			if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("default symlink replaced: %v, %v", info, err)
			}
			if data, err := os.ReadFile(filepath.Join(target, "keep")); err != nil || string(data) != "original" {
				t.Errorf("symlink target lost original file: %q, %v", data, err)
			}
			if files, err := os.ReadDir(target); err != nil || len(files) != 1 {
				t.Errorf("changed symlink target: %v, %v", files, err)
			}
		})
	}
}

func TestInstallAllowsSymlinkedPrefix(t *testing.T) {
	if !fs.SymlinksSupported() {
		t.Skip("symlinks unavailable")
	}
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	project, dest := filepath.Join(root, "project"), filepath.Join(root, "dest")
	writeCLIFiles(t, project, map[string]string{
		"configs/default.json": `{"version":"1","units":{"app":{"root":"//"}}}`,
		"build.go":             installPrefixScript(dest, "data.txt"),
		"data.txt":             "content",
	})
	if err := os.Mkdir(dest, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dest, filepath.Join(project, "install")); err != nil {
		t.Fatal(err)
	}
	runInstallCLI(t, project, state, "", "")
	if data, err := os.ReadFile(filepath.Join(dest, "data.txt")); err != nil || string(data) != "content" {
		t.Fatalf("symlinked prefix: %q, %v", data, err)
	}
	if marker, err := os.ReadFile(filepath.Join(dest, installOwnershipMarker)); err != nil || string(marker) != "vmake\n" {
		t.Errorf("symlink target ownership marker: %q, %v", marker, err)
	}
	runInstallCLI(t, project, state, "", "")
}

func TestInstallAllowsAliasIntoDefaultTree(t *testing.T) {
	if !fs.SymlinksSupported() {
		t.Skip("symlinks unavailable")
	}
	root, state := canonicalTempDir(t), canonicalTempDir(t)
	project, alias := filepath.Join(root, "project"), filepath.Join(root, "alias")
	dest := filepath.Join(project, "install", "sub")
	writeCLIFiles(t, project, map[string]string{"build.go": installPrefixScript("", "new"), "data.txt": "data"})
	if err := os.MkdirAll(dest, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dest, alias); err != nil {
		t.Fatal(err)
	}
	runInstallCLI(t, project, state, alias, "")
	if got, err := os.ReadFile(filepath.Join(dest, "new")); err != nil || string(got) != "data" {
		t.Errorf("install via alias: %q, %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(dest, installOwnershipMarker)); !os.IsNotExist(err) {
		t.Errorf("unexpected marker in default tree: %v", err)
	}
}

func TestInstallPackagePrefixValidation(t *testing.T) {
	root := canonicalTempDir(t)
	project, state := filepath.Join(root, "project"), filepath.Join(root, "state")
	unowned := filepath.Join(root, "unowned")
	writeCLIFiles(t, project, map[string]string{"data.txt": "data"})
	writeCLIFiles(t, unowned, map[string]string{"keep": "old"})
	for _, prefix := range []string{"relative", project, filepath.Join(project, "src"), state, filepath.Join(state, "storage"), unowned} {
		writeCLIFiles(t, project, map[string]string{"build.go": installPrefixScript(prefix, "refused")})
		runInstallCLI(t, project, state, "", "SetPrefix")
		if !filepath.IsAbs(prefix) {
			prefix = filepath.Join(project, prefix)
		}
		if _, err := os.Lstat(filepath.Join(prefix, "refused")); !os.IsNotExist(err) {
			t.Errorf("wrote to rejected prefix %q: %v", prefix, err)
		}
	}
	if fs.SymlinksSupported() {
		alias := filepath.Join(root, "alias")
		if err := os.Symlink(project, alias); err != nil {
			t.Fatal(err)
		}
		writeCLIFiles(t, project, map[string]string{"build.go": installPrefixScript(filepath.Join(alias, "src", "new", "sub"), "refused")})
		runInstallCLI(t, project, state, "", "SetPrefix")
		if _, err := os.Lstat(filepath.Join(project, "src")); !os.IsNotExist(err) {
			t.Error("created a directory in the source tree through a prefix alias")
		}
	}
	custom := filepath.Join(root, "custom")
	writeCLIFiles(t, project, map[string]string{"build.go": installPrefixScript(custom, "share/./data.txt")})
	runInstallCLI(t, project, state, "", "")
	writeCLIFiles(t, custom, map[string]string{"retained": "old"})
	runInstallCLI(t, project, state, "", "")
	for name, want := range map[string]string{"share/data.txt": "data", "retained": "old", installOwnershipMarker: "vmake\n"} {
		if data, err := os.ReadFile(filepath.Join(custom, name)); err != nil || string(data) != want {
			t.Errorf("package prefix %s: %q, %v", name, data, err)
		}
	}
}

func TestInstallPrefixPriority(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cliFlag bool
	}{
		{"package prefix without cli flag", false},
		{"cli prefix overrides package prefix", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			custom := filepath.Join(root, "custom-prefix")
			defaultPrefix := filepath.Join(root, "install")
			cliPrefix := filepath.Join(root, "cli-prefix")
			for _, file := range []struct{ name, content string }{{"data.txt", "extra data"}, {"app-input", "binary bytes"}} {
				if err := os.WriteFile(filepath.Join(root, file.name), []byte(file.content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			buildDir := filepath.Join(root, "build")
			if err := os.MkdirAll(buildDir, 0755); err != nil {
				t.Fatal(err)
			}
			appName := api.TargetFilename(api.TargetBinary, "app", runtime.GOOS)
			if err := os.WriteFile(filepath.Join(buildDir, appName), []byte("binary bytes"), 0755); err != nil {
				t.Fatal(err)
			}

			installerPrefix := defaultPrefix
			if tc.cliFlag {
				previous := prefixFlag
				prefixFlag = cliPrefix
				t.Cleanup(func() { prefixFlag = previous })
				installerPrefix = cliPrefix
			}

			pkg := api.NewPackage().SetName("app")
			pkg.OnBuild(func(ctx *api.BuildContext) {
				ctx.Target("app").SetKind(api.TargetBinary).SetPrebuilt("app-input")
				ctx.AddInstalls("data.txt", "share/data.txt")
			})
			pkg.OnInstall(func(ctx *api.InstallContext) { ctx.SetPrefix(custom) })

			buildRes, err := api.BindEvalBuild(api.BindBuildInput{WorkDir: root, Facts: testBuildFacts(t, pkg, "app", root)})
			if err != nil {
				t.Fatal(err)
			}
			declared := buildRes.Ctx
			targets := map[string]map[string]*api.Target{"app": buildRes.Targets}
			graph, err := build.NewBuildGraph(targets, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx := &RuntimeContext{Config: &config.ConfigFile{}}
			dirs := map[string]*api.PkgDirs{"app": {SourceDir: root, BuildDir: buildDir}}
			layouts := map[string]*build.PackageLayout{"app": {Dirs: *dirs["app"], BuildKey: "test-key", Ready: true}}
			placements := map[string]build.ArtifactPlacement{"app:app": {
				OutputPath:    filepath.Join(buildDir, appName),
				InstallSubdir: "bin",
				InstallName:   appName,
				Kind:          api.TargetBinary,
			}}
			result := &BuildResult{AllTargets: targets, Graph: graph, PkgDirs: dirs, Layouts: layouts, TargetPlacements: placements, BuildCtxs: map[string]*api.BuildContext{"app": declared}}
			installer := build.NewArtifactInstaller(graph, dirs, installerPrefix)
			if err := pipeline.InstallOnePackage(ctx, "app", &resolver.PackageNode{Pkg: pkg}, result, installer, nil, map[string]*api.Option{}, prefixFlag); err != nil {
				t.Fatal(err)
			}
			if err := installer.InstallAll(nil); err != nil {
				t.Fatal(err)
			}

			want := custom
			unused := defaultPrefix
			if tc.cliFlag {
				want, unused = cliPrefix, custom
			}
			for _, rel := range []string{filepath.Join("bin", appName), filepath.Join("share", "data.txt")} {
				if _, err := os.Stat(filepath.Join(want, rel)); err != nil {
					t.Fatalf("expected %s under %s: %v", rel, want, err)
				}
			}
			if _, err := os.Stat(unused); !os.IsNotExist(err) {
				t.Fatalf("unexpected install under %s: %v", unused, err)
			}
		})
	}
}
