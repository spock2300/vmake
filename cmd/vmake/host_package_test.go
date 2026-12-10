package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/toolchain"
)

func writeProjectFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func registerFakeHostToolchain(t *testing.T, name, targetOS, targetTriple string) {
	t.Helper()
	hostTC := toolchain.GetBuiltinHost()
	tc := &toolchain.Toolchain{
		Name:         name,
		TargetOS:     targetOS,
		TargetTriple: targetTriple,
		Tools:        hostTC.Tools,
		InstallPath:  hostTC.InstallPath,
	}
	if err := toolchain.GetManager().RegisterToolchain(name, tc); err != nil {
		t.Fatalf("register toolchain %s: %v", name, err)
	}
}

func TestHostPackageBuildKeyStableAcrossSKUsAndAxes(t *testing.T) {
	root := t.TempDir()
	vmakeDir := t.TempDir()
	registerFakeHostToolchain(t, "t14-fake-cross-a", "", "")
	registerFakeHostToolchain(t, "t14-fake-cross-b", "", "")

	writeProjectFile(t, filepath.Join(root, "vmake.json"), `{"roots": ["//"]}`)
	// Host package with OnConfigureDeps from target package still receives derived
	// package option values (while respecting internal option rules).
	writeProjectFile(t, filepath.Join(root, "tool", "tool.c"), `
#include <stdio.h>
int main(void) {
#ifdef TARGET_ONLY_MACRO
#error "TARGET_ONLY_MACRO leaked into host package"
#endif
#ifdef CONFIG_SKU_NAME
#error "CONFIG_SKU_NAME leaked into host package"
#endif
    puts("host-tool-ok");
    return 0;
}
`)
	writeProjectFile(t, filepath.Join(root, "tool", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
		ctx.Option("tool_mode").SetType(api.OptionString).SetDefault("fast")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("hosttool").
			SetKind(api.TargetBinary).
			SetDefault(true).
			AddFiles("tool.c")
	})
}
`)
	writeProjectFile(t, filepath.Join(root, "app.c"), `
#include <stdio.h>
int main(void) {
#ifndef TARGET_ONLY_MACRO
#error "TARGET_ONLY_MACRO missing from target package"
#endif
    puts("app-ok");
    return 0;
}
`)
	writeProjectFile(t, filepath.Join(root, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.GlobalOption("sku_name").SetType(api.OptionString).SetDefault("sku_a")
		ctx.AddGlobalDefines("TARGET_ONLY_MACRO=1")
	})
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//tool")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			SetDefault(true).
			AddFiles("app.c")
	})
}
`)
	writeProjectFile(t, filepath.Join(root, "configs", "sku_a.json"), `{
	"global": {
		"toolchain": "t14-fake-cross-a",
		"options": {
			"optimization": "0",
			"debug_info": "on",
			"assertions": "on",
			"sku_name": "sku_a"
		}
	}
}`)
	writeProjectFile(t, filepath.Join(root, "configs", "sku_b.json"), `{
	"global": {
		"toolchain": "t14-fake-cross-b",
		"options": {
			"optimization": "s",
			"debug_info": "off",
			"assertions": "off",
			"sku_name": "sku_b"
		}
	}
}`)

	readBuildReport := func() map[string]string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, "build", "vmake-build.json"))
		if err != nil {
			t.Fatalf("read vmake-build.json: %v", err)
		}
		var report struct {
			Targets []struct {
				Package string `json:"package"`
				Target  string `json:"target"`
				Status  string `json:"status"`
			} `json:"targets"`
		}
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatalf("parse vmake-build.json: %v", err)
		}
		statuses := make(map[string]string)
		for _, tgt := range report.Targets {
			statuses[tgt.Package+":"+tgt.Target] = tgt.Status
		}
		return statuses
	}

	readToolBuildDir := func(cfgName string) string {
		t.Helper()
		stdout, stderr, code := runCLI(t, root, vmakeDir, nil, "inspect", "-c", cfgName)
		if code != 0 {
			t.Fatalf("inspect -c %s failed (code %d): %s", cfgName, code, stderr)
		}
		var doc struct {
			Data struct {
				Packages []struct {
					Name     string `json:"name"`
					BuildDir string `json:"buildDir"`
				} `json:"packages"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
			t.Fatalf("parse inspect json: %v", err)
		}
		for _, pkg := range doc.Data.Packages {
			if pkg.Name == "//tool" {
				return pkg.BuildDir
			}
		}
		t.Fatalf("package //tool not found in inspect output")
		return ""
	}

	dirA := readToolBuildDir("sku_a")
	dirB := readToolBuildDir("sku_b")
	if dirA == "" || dirA != dirB {
		t.Fatalf("//tool buildDir rotated across SKUs: sku_a=%q, sku_b=%q", dirA, dirB)
	}

	// First build under sku_a builds //tool:hosttool.
	_, stderr, code := runCLI(t, root, vmakeDir, nil, "build", "-c", "sku_a")
	if code != 0 {
		t.Fatalf("build -c sku_a failed (code %d): %s", code, stderr)
	}
	statusesA := readBuildReport()
	if statusesA["//tool:hosttool"] != "built" {
		t.Fatalf("sku_a //tool:hosttool status = %q, want built", statusesA["//tool:hosttool"])
	}

	// Switching to sku_b (different toolchain, optimization, debug_info, assertions, GlobalOption)
	// must keep //tool:hosttool up-to-date with zero rebuild.
	_, stderr, code = runCLI(t, root, vmakeDir, nil, "build", "-c", "sku_b")
	if code != 0 {
		t.Fatalf("build -c sku_b failed (code %d): %s", code, stderr)
	}
	statusesB := readBuildReport()
	if statusesB["//tool:hosttool"] != "up-to-date" {
		t.Fatalf("sku_b //tool:hosttool status = %q, want up-to-date", statusesB["//tool:hosttool"])
	}
}

func TestSharedSourcePreparationDoesNotBindHostPackageDefault(t *testing.T) {
	root := canonicalTempDir(t)
	writeCLIFiles(t, root, map[string]string{
		"configs/default.json": `{"units":{
			"a":{"root":"//","entries":{"//":{"options":{"toolchain":"host"}}}},
			"b":{"root":"//","entries":{"//":{"options":{"toolchain":"host"}}}}
		}}`,
		"build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
		ctx.ToolchainOption().SetValues("host", "unregistered-sdk-host").SetDefault("unregistered-sdk-host")
	})
	p.OnBuild(func(ctx *api.BuildContext) { ctx.Target("pack").SetKind(api.TargetVoid) })
}`,
	})
	t.Setenv("PATH", t.TempDir())
	if stdout, stderr, code := runCLI(t, root, t.TempDir(), nil, "build"); code != 0 {
		t.Fatalf("build with both units overriding the package default: %s\n%s", stdout, stderr)
	}
}

func TestHostPackagePureTargetVoidWithoutHostCC(t *testing.T) {
	root := t.TempDir()
	vmakeDir := t.TempDir()
	missingTC := &toolchain.Toolchain{
		Name: "t14-missing-cc-host",
		Tools: toolchain.Tools{
			CC:  "nonexistent-t14-cc",
			CXX: "nonexistent-t14-cxx",
			AR:  "nonexistent-t14-ar",
			LD:  "nonexistent-t14-ld",
		},
	}
	if err := toolchain.GetManager().RegisterToolchain(missingTC.Name, missingTC); err != nil {
		t.Fatalf("register missing toolchain: %v", err)
	}

	writeProjectFile(t, filepath.Join(root, "vmake.json"), `{"roots": ["//"]}`)
	writeProjectFile(t, filepath.Join(root, "input.txt"), "hello\n")
	writeProjectFile(t, filepath.Join(root, "build.go"), `package main

import (
	"os"
	"path/filepath"
	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
		ctx.ToolchainOption().SetDefault("t14-missing-cc-host")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("out.txt")
		ctx.Target("gen").
			SetKind(api.TargetVoid).
			SetDefault(true).
			AddInputs("input.txt").
			AddOutputs(out).
			SetBuildFunc(func(p *api.Package) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
					return err
				}
				return os.WriteFile(out, []byte("ok:"+ctx.TargetOS()), 0644)
			})
	})
}
`)
	writeProjectFile(t, filepath.Join(root, "configs", "default.json"), `{
	"global": {
		"toolchain": "t14-missing-cc-host"
	}
}`)

	_, stderr, code := runCLI(t, root, vmakeDir, nil, "build")
	if code != 0 {
		t.Fatalf("pure TargetVoid host build failed (code %d): %s", code, stderr)
	}
	// Second run should be up-to-date.
	_, stderr, code = runCLI(t, root, vmakeDir, nil, "build")
	if code != 0 {
		t.Fatalf("second pure TargetVoid host build failed (code %d): %s", code, stderr)
	}
	data, err := os.ReadFile(filepath.Join(root, "build", "vmake-build.json"))
	if err != nil {
		t.Fatalf("read vmake-build.json: %v", err)
	}
	if !strings.Contains(string(data), `"up-to-date"`) {
		t.Fatalf("expected second build to be up-to-date, got: %s", string(data))
	}
	_ = runtime.GOOS
}

func TestOrdinaryPackageToolchainOptionDefaultCLI(t *testing.T) {
	root := t.TempDir()
	vmakeDir := t.TempDir()
	registerFakeHostToolchain(t, "t14-ordinary-project-tc", "", "")
	registerFakeHostToolchain(t, "t14-ordinary-pkg-default-tc", "", "")

	writeProjectFile(t, filepath.Join(root, "vmake.json"), `{"roots": ["//"]}`)
	writeProjectFile(t, filepath.Join(root, "main.c"), "int main(void) { return 0; }\n")
	writeProjectFile(t, filepath.Join(root, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.ToolchainOption().SetDefault("t14-ordinary-pkg-default-tc")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			SetDefault(true).
			AddFiles("main.c")
	})
}
`)
	writeProjectFile(t, filepath.Join(root, "configs", "default.json"), `{
	"global": {
		"toolchain": "t14-ordinary-project-tc"
	}
}`)

	stdout, stderr, code := runCLI(t, root, vmakeDir, nil, "inspect")
	if code != 0 {
		t.Fatalf("inspect failed (code %d): %s", code, stderr)
	}
	var doc struct {
		Data struct {
			Packages []struct {
				Name      string `json:"name"`
				Toolchain string `json:"toolchain"`
			} `json:"packages"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("parse inspect json: %v", err)
	}
	for _, pkg := range doc.Data.Packages {
		if pkg.Name == "//" {
			if pkg.Toolchain != "t14-ordinary-pkg-default-tc" {
				t.Fatalf("// toolchain = %q, want t14-ordinary-pkg-default-tc", pkg.Toolchain)
			}
			return
		}
	}
	t.Fatalf("package // not found in inspect output")
}

func TestHostPackageConfigValidationCLI(t *testing.T) {
	root := t.TempDir()
	vmakeDir := t.TempDir()
	registerFakeHostToolchain(t, "t14-cross-arm", "none", "arm-none-eabi")

	writeProjectFile(t, filepath.Join(root, "vmake.json"), `{"roots": ["//"]}`)
	writeProjectFile(t, filepath.Join(root, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
		ctx.Option("tool_opt").SetType(api.OptionString).SetDefault("a")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("gen").SetKind(api.TargetVoid).SetDefault(true)
	})
}
`)
	writeProjectFile(t, filepath.Join(root, "configs", "bad_tc.json"), `{
	"entries": {
		"//": {
			"options": {
				"toolchain": "t14-cross-arm"
			}
		}
	}
}`)
	writeProjectFile(t, filepath.Join(root, "configs", "bad_os.json"), `{
	"entries": {
		"//": {
			"options": {
				"target_os": "none"
			}
		}
	}
}`)
	writeProjectFile(t, filepath.Join(root, "configs", "bad_triple.json"), `{
	"entries": {
		"//": {
			"options": {
				"target_triple": "arm-none-eabi"
			}
		}
	}
}`)

	for _, cfg := range []string{"bad_tc", "bad_os", "bad_triple"} {
		stdout, stderr, code := runCLI(t, root, vmakeDir, nil, "config", "check", "-c", cfg)
		if code == 0 {
			t.Fatalf("config check -c %s succeeded, want failure", cfg)
		}
		if !strings.Contains(stdout+stderr, "host package") {
			t.Fatalf("config check -c %s output = %q / %q, want mention of host package", cfg, stdout, stderr)
		}
	}
}

func TestHostPackageConfigSetAndBuildSetCLI(t *testing.T) {
	root := t.TempDir()
	vmakeDir := t.TempDir()
	registerFakeHostToolchain(t, "t19-cross-arm", "none", "arm-none-eabi")
	registerFakeHostToolchain(t, "t19-host-compat", "", "")

	writeProjectFile(t, filepath.Join(root, "vmake.json"), `{"roots": ["//"]}`)
	writeProjectFile(t, filepath.Join(root, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
		ctx.ToolchainOption()
		ctx.Option("tool_opt").SetType(api.OptionString).SetDefault("a")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("gen").SetKind(api.TargetVoid).SetDefault(true)
	})
}
`)
	writeProjectFile(t, filepath.Join(root, "configs", "default.json"), `{}`)

	for _, args := range [][]string{
		{"config", "--set", "//:target_os=none"},
		{"config", "--set", "//:target_triple=arm-none-eabi"},
		{"config", "--set", "//:toolchain=t19-cross-arm"},
		{"build", "--set", "//:target_os=none"},
		{"build", "--set", "//:target_triple=arm-none-eabi"},
		{"build", "--set", "//:toolchain=t19-cross-arm"},
		{"inspect", "--set", "//:target_os=none"},
		{"inspect", "--set", "//:toolchain=t19-cross-arm"},
	} {
		stdout, stderr, code := runCLI(t, root, vmakeDir, nil, args...)
		if code == 0 {
			t.Fatalf("%v succeeded, want failure", args)
		}
		if !strings.Contains(stdout+stderr, "host package") {
			t.Fatalf("%v output = %q / %q, want mention of host package", args, stdout, stderr)
		}
	}

	// Host-compatible toolchain override and regular package option should succeed.
	if _, stderr, code := runCLI(t, root, vmakeDir, nil, "config", "--set", "//:toolchain=t19-host-compat", "--set", "//:tool_opt=b"); code != 0 {
		t.Fatalf("config --set host-compatible toolchain failed (code %d): %s", code, stderr)
	}
	if _, stderr, code := runCLI(t, root, vmakeDir, nil, "config", "check"); code != 0 {
		t.Fatalf("config check after host-compatible --set failed (code %d): %s", code, stderr)
	}
	// Host package without explicit ctx.ToolchainOption() should still reject
	// cross toolchains via --set.
	rootNoTC := t.TempDir()
	writeProjectFile(t, filepath.Join(rootNoTC, "vmake.json"), `{"roots": ["//"]}`)
	writeProjectFile(t, filepath.Join(rootNoTC, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("gen").SetKind(api.TargetVoid).SetDefault(true)
	})
}
`)
	writeProjectFile(t, filepath.Join(rootNoTC, "configs", "default.json"), `{}`)
	if stdout, stderr, code := runCLI(t, rootNoTC, vmakeDir, nil, "config", "--set", "//:toolchain=t19-cross-arm"); code == 0 {
		t.Fatalf("config --set cross toolchain on host pkg without ToolchainOption succeeded, want failure")
	} else if !strings.Contains(stdout+stderr, "host package") {
		t.Fatalf("output = %q / %q, want mention of host package", stdout, stderr)
	}
}

func TestHostPackageDAGSchedulingIsolationAndCompileCommandsCLI(t *testing.T) {
	root := t.TempDir()
	vmakeDir := t.TempDir()
	registerFakeHostToolchain(t, "t15-target-tc", "", "")

	// Local path container exposing a host tool package via standard vmake.json exports.
	sdkRoot := filepath.Join(root, "sdk")
	writeProjectFile(t, filepath.Join(sdkRoot, "vmake.json"), `{
	"exports": {
		"tools/cgen": "//tools/cgen",
		"tools/voidtool": "//tools/voidtool"
	}
}`)
	writeProjectFile(t, filepath.Join(sdkRoot, "tools", "cgen", "hostlib.h"), `
#define HOST_ONLY_MACRO 99
int host_helper_val(void);
`)
	writeProjectFile(t, filepath.Join(sdkRoot, "tools", "cgen", "hostlib.c"), `
#include "hostlib.h"
int host_helper_val(void) { return HOST_ONLY_MACRO; }
`)
	writeProjectFile(t, filepath.Join(sdkRoot, "tools", "cgen", "cgen.c"), `
#include <stdio.h>
#include "hostlib.h"
int main(void) {
    printf("cgen=%d\n", host_helper_val());
    return 0;
}
`)
	writeProjectFile(t, filepath.Join(sdkRoot, "tools", "cgen", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("hlib").
			SetKind(api.TargetStatic).
			SetDefault(true).
			AddFiles("hostlib.c").
			AddPublicIncludes(".").
			AddPublicDefines("HOST_ONLY_PUBLIC_DEF=1")
		ctx.Target("cgen").
			SetKind(api.TargetBinary).
			SetDefault(true).
			AddFiles("cgen.c").
			AddDeps("hlib").
			AddPublicDefines("HOST_TOOL_PUBLIC_DEF=1")
		ctx.Target("cgen_meta").
			SetKind(api.TargetStatic).
			SetDefault(true).
			AddFiles("hostlib.c").
			AddPublicDefines("HOST_META_PUBLIC_DEF=1").
			AddPublicLdFlags("-Wl,--nonexistent-host-flag").
			AddPublicLinks("nonexistent_host_lib")
	})
}
`)
	writeProjectFile(t, filepath.Join(sdkRoot, "tools", "voidtool", "src", "data.txt"), "hello-void-tool\n")
	writeProjectFile(t, filepath.Join(sdkRoot, "tools", "voidtool", "build.go"), `package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		exe := ctx.BuildPath("bin", api.HostExeName("voidtool"))
		ctx.Target("voidtool").
			SetKind(api.TargetVoid).
			SetDefault(true).
			AddInputs("src/**/*.txt").
			AddOutputs(exe).
			SetBuildFunc(func(p *api.Package) error {
				data, err := os.ReadFile(filepath.Join(ctx.RecipeDir(), "src", "data.txt"))
				if err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(exe), 0755); err != nil {
					return err
				}
				return os.WriteFile(exe, data, 0755)
			})
	})
}
`)

	writeProjectFile(t, filepath.Join(root, "vmake.json"), `{
	"roots": ["//"],
	"modules": {
		"local/sdk": {"path": "sdk"}
	}
}`)
	writeProjectFile(t, filepath.Join(root, "configs", "default.json"), `{
	"global": {
		"toolchain": "t15-target-tc"
	}
}`)
	writeProjectFile(t, filepath.Join(root, "app.c"), `
#include <stdio.h>
#ifdef HOST_TOOL_PUBLIC_DEF
#error "HOST_TOOL_PUBLIC_DEF leaked into target package"
#endif
#ifdef HOST_ONLY_PUBLIC_DEF
#error "HOST_ONLY_PUBLIC_DEF leaked into target package"
#endif
#ifdef HOST_META_PUBLIC_DEF
#error "HOST_META_PUBLIC_DEF leaked into target package"
#endif
int main(void) {
    puts("app-built-after-host-tools");
    return 0;
}
`)
	writeProjectFile(t, filepath.Join(root, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("local/sdk/tools/cgen", "local/sdk/tools/voidtool")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			SetDefault(true).
			AddFiles("app.c").
			AddDeps("local/sdk/tools/cgen:cgen", "local/sdk/tools/cgen:cgen_meta", "local/sdk/tools/voidtool:voidtool")
	})
}
`)

	_, stderr, code := runCLI(t, root, vmakeDir, nil, "build")
	if code != 0 {
		t.Fatalf("build failed (code %d): %s", code, stderr)
	}

	// Verify compile_commands.json includes both target app.c and host cgen.c / hostlib.c.
	ccData, err := os.ReadFile(filepath.Join(root, "build", "compile_commands.json"))
	if err != nil {
		t.Fatalf("read compile_commands.json: %v", err)
	}
	var ccEntries []struct {
		File string `json:"file"`
	}
	if err := json.Unmarshal(ccData, &ccEntries); err != nil {
		t.Fatalf("parse compile_commands.json: %v", err)
	}
	seenFiles := make(map[string]bool)
	for _, e := range ccEntries {
		seenFiles[filepath.Base(e.File)] = true
	}
	for _, want := range []string{"app.c", "cgen.c", "hostlib.c"} {
		if !seenFiles[want] {
			t.Errorf("compile_commands.json missing %q; entries=%+v", want, ccEntries)
		}
	}

	// Verify second build is up-to-date (including voidtool with glob input).
	_, stderr, code = runCLI(t, root, vmakeDir, nil, "build")
	if code != 0 {
		t.Fatalf("second build failed (code %d): %s", code, stderr)
	}
	reportData, err := os.ReadFile(filepath.Join(root, "build", "vmake-build.json"))
	if err != nil {
		t.Fatalf("read vmake-build.json: %v", err)
	}
	var report struct {
		Targets []struct {
			Package string `json:"package"`
			Target  string `json:"target"`
			Status  string `json:"status"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(reportData, &report); err != nil {
		t.Fatalf("parse vmake-build.json: %v", err)
	}
	for _, tgt := range report.Targets {
		if tgt.Status != "up-to-date" {
			t.Errorf("second build target %s:%s status = %q, want up-to-date", tgt.Package, tgt.Target, tgt.Status)
		}
	}
}

func TestHostPackageReverseDependencyRejectedCLI(t *testing.T) {
	root := t.TempDir()
	vmakeDir := t.TempDir()

	writeProjectFile(t, filepath.Join(root, "vmake.json"), `{"roots": ["//hosttool"]}`)
	writeProjectFile(t, filepath.Join(root, "targetlib", "lib.c"), "int target_val(void) { return 1; }\n")
	writeProjectFile(t, filepath.Join(root, "targetlib", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("lib").SetKind(api.TargetStatic).SetDefault(true).AddFiles("lib.c")
	})
}
`)
	writeProjectFile(t, filepath.Join(root, "hosttool", "tool.c"), "int main(void) { return 0; }\n")
	writeProjectFile(t, filepath.Join(root, "hosttool", "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("//targetlib")
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("tool").SetKind(api.TargetBinary).SetDefault(true).AddFiles("tool.c").AddDeps("//targetlib:lib")
	})
}
`)

	// build must fail
	stdout, stderr, code := runCLI(t, root, vmakeDir, nil, "build")
	if code == 0 {
		t.Fatalf("build succeeded for host -> target reverse dependency, want failure")
	}
	if !strings.Contains(stdout+stderr, "cannot depend on non-host package") {
		t.Fatalf("build output = %q / %q, want host-dependency error", stdout, stderr)
	}

	// deps check must report [host-dependency]
	stdout, stderr, code = runCLI(t, root, vmakeDir, nil, "deps", "check")
	if code == 0 {
		t.Fatalf("deps check succeeded for host -> target reverse dependency, want failure")
	}
	if !strings.Contains(stdout+stderr, "host-dependency") {
		t.Fatalf("deps check output = %q / %q, want host-dependency", stdout, stderr)
	}
}

func TestHostPackageNonVoidRedeclareTargetOutputAndDepOutputCLI(t *testing.T) {
	root := t.TempDir()
	vmakeDir := t.TempDir()

	writeProjectFile(t, filepath.Join(root, "vmake.json"), `{"roots": ["//hosttool"]}`)
	writeProjectFile(t, filepath.Join(root, "hosttool", "tool.c"), `
#include <stdio.h>
int main(void) {
    puts("tool-ok");
    return 0;
}
`)
	writeProjectFile(t, filepath.Join(root, "hosttool", "build.go"), `package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("toolbin").
			SetKind(api.TargetBinary).
			SetDefault(true).
			AddFiles("tool.c")

		depOut := ctx.DepOutput(":toolbin")
		targetOut := ctx.TargetOutput(":toolbin")
		stamped := ctx.BuildPath("stamped.txt")
		stampTarget := ctx.Target("stamp").
			SetKind(api.TargetVoid).
			SetDefault(true).
			AddOutputs(stamped).
			SetBuildFunc(func(p *api.Package) error {
				if depOut == "" || targetOut == "" {
					return fmt.Errorf("empty output path: depOut=%q targetOut=%q", depOut, targetOut)
				}
				if depOut != targetOut {
					return fmt.Errorf("depOut %q != targetOut %q", depOut, targetOut)
				}
				if _, err := os.Stat(targetOut); err != nil {
					return fmt.Errorf("stat targetOut %q: %w", targetOut, err)
				}
				if err := os.MkdirAll(filepath.Dir(stamped), 0755); err != nil {
					return err
				}
				return os.WriteFile(stamped, []byte(targetOut), 0644)
			})
		usedOut := stampTarget.UseTargetOutput(":toolbin")
		if usedOut != targetOut {
			panic(fmt.Sprintf("UseTargetOutput %q != TargetOutput %q", usedOut, targetOut))
		}
	})
}
`)

	_, stderr, code := runCLI(t, root, vmakeDir, nil, "build")
	if code != 0 {
		t.Fatalf("build failed (code %d): %s", code, stderr)
	}
	_, stderr, code = runCLI(t, root, vmakeDir, nil, "build")
	if code != 0 {
		t.Fatalf("second build failed (code %d): %s", code, stderr)
	}
	reportData, err := os.ReadFile(filepath.Join(root, "build", "vmake-build.json"))
	if err != nil {
		t.Fatalf("read vmake-build.json: %v", err)
	}
	var report struct {
		Targets []struct {
			Package string `json:"package"`
			Target  string `json:"target"`
			Status  string `json:"status"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(reportData, &report); err != nil {
		t.Fatalf("parse vmake-build.json: %v", err)
	}
	for _, tgt := range report.Targets {
		if tgt.Status != "up-to-date" {
			t.Errorf("second build target %s:%s status = %q, want up-to-date", tgt.Package, tgt.Target, tgt.Status)
		}
	}
}

func TestHostPackagePureTargetVoidInspectMatchesBuildDirAndKeyCLI(t *testing.T) {
	root := t.TempDir()
	vmakeDir := t.TempDir()

	writeProjectFile(t, filepath.Join(root, "vmake.json"), `{"roots": ["//"]}`)
	writeProjectFile(t, filepath.Join(root, "in.txt"), "data\n")
	writeProjectFile(t, filepath.Join(root, "build.go"), `package main

import (
	"os"
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		out := ctx.BuildPath("out.txt")
		ctx.Target("gen").
			SetKind(api.TargetVoid).
			SetDefault(true).
			AddInputs("in.txt").
			AddOutputs(out).
			SetBuildFunc(func(p *api.Package) error {
				if err := os.MkdirAll(filepath.Dir(out), 0755); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(ctx.RecipeDir(), "actual_build_dir.txt"), []byte(ctx.BuildDir()), 0644); err != nil {
					return err
				}
				return os.WriteFile(out, []byte("ok"), 0644)
			})
	})
}
`)

	stdout, stderr, code := runCLI(t, root, vmakeDir, nil, "inspect")
	if code != 0 {
		t.Fatalf("inspect failed (code %d): %s", code, stderr)
	}
	var doc struct {
		Data struct {
			Packages []struct {
				Name     string `json:"name"`
				BuildDir string `json:"buildDir"`
				BuildKey string `json:"buildKey"`
			} `json:"packages"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("parse inspect json: %v", err)
	}
	var inspectDir, inspectKey string
	for _, pkg := range doc.Data.Packages {
		if pkg.Name == "//" {
			inspectDir = pkg.BuildDir
			inspectKey = pkg.BuildKey
			break
		}
	}
	if inspectDir == "" || inspectKey == "" {
		t.Fatalf("inspect did not report buildDir/buildKey for //: dir=%q key=%q", inspectDir, inspectKey)
	}

	_, stderr, code = runCLI(t, root, vmakeDir, nil, "build")
	if code != 0 {
		t.Fatalf("build failed (code %d): %s", code, stderr)
	}
	actualDirBytes, err := os.ReadFile(filepath.Join(root, "actual_build_dir.txt"))
	if err != nil {
		t.Fatalf("read actual_build_dir.txt: %v", err)
	}
	actualDir := strings.TrimSpace(string(actualDirBytes))
	if inspectDir != actualDir {
		t.Fatalf("inspect buildDir %q != build BuildDir %q", inspectDir, actualDir)
	}
	if filepath.Base(inspectDir) != inspectKey[:16] {
		t.Fatalf("inspect buildDir %q does not match buildKey %q", inspectDir, inspectKey)
	}
}

func TestInspectInstallPathsOmittedForNonVoidTargetsCLI(t *testing.T) {
	root := t.TempDir()
	vmakeDir := t.TempDir()

	writeProjectFile(t, filepath.Join(root, "vmake.json"), `{"roots": ["//"]}`)
	writeProjectFile(t, filepath.Join(root, "main.c"), "int main(void) { return 0; }\n")
	writeProjectFile(t, filepath.Join(root, "build.go"), `package main

import "github.com/spock2300/vmake/pkg/api"

func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("app").
			SetKind(api.TargetBinary).
			SetDefault(true).
			AddFiles("main.c")
	})
}
`)

	stdout, stderr, code := runCLI(t, root, vmakeDir, nil, "inspect")
	if code != 0 {
		t.Fatalf("inspect failed (code %d): %s", code, stderr)
	}
	var doc struct {
		Data struct {
			Packages []struct {
				Name    string `json:"name"`
				Targets []struct {
					Name         string   `json:"name"`
					InstallPath  string   `json:"installPath"`
					InstallPaths []string `json:"installPaths"`
				} `json:"targets"`
			} `json:"packages"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("parse inspect json: %v", err)
	}
	for _, pkg := range doc.Data.Packages {
		if pkg.Name != "//" {
			continue
		}
		for _, tgt := range pkg.Targets {
			if tgt.Name != "app" {
				continue
			}
			if tgt.InstallPath == "" {
				t.Fatalf("expected non-empty installPath for TargetBinary")
			}
			if len(tgt.InstallPaths) != 0 {
				t.Fatalf("TargetBinary installPaths = %v, want omitted/empty", tgt.InstallPaths)
			}
			return
		}
	}
	t.Fatalf("target //:app not found in inspect output")
}
