package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spock2300/vmake/pkg/lockfile"
	"github.com/spock2300/vmake/pkg/pipeline"
)

func TestHLMCUSDKDualSKUEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}

	base := canonicalTempDir(t)
	vmakeDir := canonicalTempDir(t)
	cacheDir := canonicalTempDir(t)
	env := []string{"VMAKE_TRUST_ALL=1", "VMAKE_CACHE=" + cacheDir}

	// Register two distinct host-compatible toolchains to simulate switching
	// target toolchains across SKUs while compiling real C binaries on the host.
	registerFakeHostToolchain(t, "e2e-mcu-tc-a", "", "")
	registerFakeHostToolchain(t, "e2e-mcu-tc-b", "", "")

	// 1. Create a pure script-helper native container: acme/hl-pack-meta (no build.go).
	initTaggedBareHelperRepo(t, base, "hl-pack-meta", map[string]map[string]string{
		"v1.0.0": {
			"vmake.json": `{
				"script": {
					"module": "hl-pack-meta",
					"root": ".",
					"exports": ["meta"]
				}
			}`,
			"meta/meta.go": `package meta
func Banner() string { return "META_V1" }
`,
		},
	})

	// 2. Create the SDK native container: acme/hl-mcu-sdk
	//    - exported script helper buildlib/pack (imports private buildlib/internal/layout and transitive hl-pack-meta/meta)
	//    - static schema asset schemas/manifest-v2.schema.json (read via ScriptModuleDir)
	//    - exported target C library hal
	//    - exported optional target firmware binary bootloader (with AddNamedPostLinkOutput / single output)
	//    - exported host package tools/mcubootpack (C host binary using SetHostPackage(true), AddInputs glob)
	initTaggedBareHelperRepo(t, base, "hl-mcu-sdk", map[string]map[string]string{
		"v1.4.0": {
			"vmake.json": `{
				"dev_roots": ["//hal", "//tools/mcubootpack"],
				"modules": {
					"acme/hl-pack-meta": ">=1.0.0"
				},
				"exports": {
					"hal": "//hal",
					"bootloader": "//bootloader",
					"tools/mcubootpack": "//tools/mcubootpack"
				},
				"script": {
					"module": "hl-mcu-sdk",
					"root": ".",
					"exports": ["buildlib/pack"],
					"imports": ["acme/hl-pack-meta"]
				}
			}`,
			"schemas/manifest-v2.schema.json": `{"schema":"v2"}`,
			"buildlib/internal/layout/layout.go": `package layout
import (
	"fmt"
	"os"
	"strings"
)
func RenderManifest(partFile, schemaFile, outPath, banner string, includeBoot bool, signKey string) error {
	part, err := os.ReadFile(partFile)
	if err != nil {
		return err
	}
	schema, err := os.ReadFile(schemaFile)
	if err != nil {
		return err
	}
	content := fmt.Sprintf("banner=%s|boot=%t|key=%s|part=%s|schema=%s\n",
		banner, includeBoot, signKey, strings.TrimSpace(string(part)), strings.TrimSpace(string(schema)))
	return os.WriteFile(outPath, []byte(content), 0644)
}
`,
			"buildlib/pack/pack.go": `package pack
import (
	"path/filepath"

	"github.com/spock2300/vmake/pkg/api"
	"hl-mcu-sdk/buildlib/internal/layout"
	"hl-pack-meta/meta"
)

const SDKModule = "hl-mcu-sdk"

func ToolPkg(p *api.Package) string { return p.ScriptModulePackage(SDKModule, "tools/mcubootpack") }
func BootPkg(p *api.Package) string { return p.ScriptModulePackage(SDKModule, "bootloader") }

func Require(p *api.Package, ctx *api.RequireContext, bootOpt string) {
	ctx.AddRequires(ToolPkg(p))
	if bootOpt != "" {
		if ctx.When(bootOpt, true) {
			ctx.AddRequires(BootPkg(p))
		}
	}
}

type FirmwareSpec struct {
	AppTarget     string
	PartitionFile string
	IncludeBoot   bool
	SignKeyID     string
	BuildTag      string
	OutputName    string
	InstallSubdir string
}

func AddFirmwareTargets(p *api.Package, ctx *api.BuildContext, spec FirmwareSpec) {
	sdkRoot := ctx.ScriptModuleDir(SDKModule)
	schemaPath := filepath.Join(sdkRoot, "schemas", "manifest-v2.schema.json")

	manifestPath := ctx.BuildPath("pack", spec.OutputName+".layout.json")
	ctx.Target(spec.OutputName + "_layout").
		SetKind(api.TargetVoid).
		SetDefault(true).
		AddInputs(spec.PartitionFile, schemaPath).
		AddActionInput("include_boot", spec.IncludeBoot).
		AddActionInput("sign_key_id", spec.SignKeyID).
		AddActionInput("build_tag", spec.BuildTag).
		AddNamedOutput("manifest", manifestPath).
		SetBuildFunc(func(p *api.Package) error {
			return layout.RenderManifest(
				filepath.Join(ctx.RecipeDir(), spec.PartitionFile),
				schemaPath,
				manifestPath,
				meta.Banner(),
				spec.IncludeBoot,
				spec.SignKeyID,
			)
		})

	imgBin := ctx.BuildPath("pack", spec.OutputName+".img.bin")
	otaPkg := ctx.BuildPath("pack", spec.OutputName+".ota.bin")

	packT := ctx.Target(spec.OutputName + "_image").
		SetKind(api.TargetVoid).
		SetDefault(true).
		SetInstall(true).
		SetInstallDir(spec.InstallSubdir).
		AddActionInput("sign_key_id", spec.SignKeyID).
		AddNamedOutput("image", imgBin).
		AddNamedOutput("ota", otaPkg)

	toolExe := packT.UseTargetOutput(ToolPkg(p) + ":mcubootpack")
	appExe := packT.UseTargetOutput(spec.AppTarget)
	layoutOut := packT.UseTargetOutput(":"+spec.OutputName+"_layout", "manifest")

	var bootImg string
	if spec.IncludeBoot {
		bootImg = packT.UseTargetOutput(BootPkg(p)+":bootloader", "img")
	}

	packT.SetBuildFunc(func(p *api.Package) error {
		args := []string{layoutOut, appExe, imgBin, otaPkg, spec.SignKeyID}
		if bootImg != "" {
			args = append(args, bootImg)
		}
		ctx.Run(toolExe, args...)
		return nil
	})
}
`,
			"hal/include/hal.h": `int hal_version(void);
`,
			"hal/hal.c": `#include "hal.h"
int hal_version(void) { return 14; }
`,
			"hal/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("hal").
			SetKind(api.TargetStatic).
			SetDefault(true).
			AddFiles("hal.c").
			AddPublicIncludes("include")
	})
}
`,
			"bootloader/boot.c": `#include <stdio.h>
int main(void) {
	puts("bootloader");
	return 0;
}
`,
			"bootloader/build.go": `package main
import (
	"os"
	"github.com/spock2300/vmake/pkg/api"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("boot_elf").
			SetKind(api.TargetBinary).
			SetDefault(true).
			AddFiles("boot.c")

		bootImg := ctx.BuildPath("out", "bootloader.bin")
		t := ctx.Target("bootloader").
			SetKind(api.TargetVoid).
			SetDefault(true).
			AddNamedOutput("img", bootImg)
		elfPath := t.UseTargetOutput(":boot_elf")
		t.SetBuildFunc(func(p *api.Package) error {
			return os.WriteFile(bootImg, []byte("BOOT_IMG:"+elfPath), 0644)
		})
	})
}
`,
			"tools/mcubootpack/main.c": `#include <stdio.h>
#include <stdlib.h>

#ifdef TARGET_ONLY_FLAG
#error "TARGET_ONLY_FLAG leaked into host package"
#endif

static void copy_file(FILE *dst, const char *path) {
	FILE *src = fopen(path, "rb");
	if (!src) {
		fprintf(stderr, "cannot open %s\n", path);
		exit(2);
	}
	int ch;
	while ((ch = fgetc(src)) != EOF) {
		fputc(ch, dst);
	}
	fclose(src);
}

int main(int argc, char **argv) {
	if (argc < 6) {
		fprintf(stderr, "usage: mcubootpack layout app out_img out_ota sign_key [boot_img]\n");
		return 1;
	}
	const char *layout_path = argv[1];
	const char *out_img = argv[3];
	const char *out_ota = argv[4];
	const char *sign_key = argv[5];
	const char *boot_img = argc >= 7 ? argv[6] : "";

	FILE *img = fopen(out_img, "wb");
	if (!img) return 3;
	fputs("IMG|", img);
	copy_file(img, layout_path);
	if (boot_img[0] != '\0') {
		fputs("WITH_BOOT\n", img);
	}
	fclose(img);

	FILE *ota = fopen(out_ota, "wb");
	if (!ota) return 4;
	fprintf(ota, "OTA|key=%s|boot=%d\n", sign_key, boot_img[0] != '\0' ? 1 : 0);
	fclose(ota);
	return 0;
}
`,
			"tools/mcubootpack/build.go": `package main
import "github.com/spock2300/vmake/pkg/api"
func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.SetHostPackage(true)
	})
	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("mcubootpack").
			SetKind(api.TargetBinary).
			SetDefault(true).
			AddFiles("main.c").
			AddPublicDefines("HOST_ONLY_LEAK_GUARD=1")
	})
}
`,
		},
	})

	repoTmpl := filepath.ToSlash(base) + "/{name}.git"
	if _, stderr, code := runCLI(t, base, vmakeDir, env, "repo", "add", "--native", "acme", repoTmpl); code != 0 {
		t.Fatalf("repo add acme failed: %s", stderr)
	}

	// 3. Create the dual-SKU product container: my-sensor-fw
	project := canonicalTempDir(t)
	writeCLIFiles(t, project, map[string]string{
		"vmake.json": `{
			"roots": ["//"],
			"modules": {
				"acme/hl-mcu-sdk": ">=1.4.0",
				"acme/hl-pack-meta": ">=1.0.0"
			},
			"script": {
				"imports": ["acme/hl-mcu-sdk"]
			}
		}`,
		"layout/partitions.json": `{"slots":2}`,
		"tag.txt":                `rev1`,
		"src/main.c": `#include <stdio.h>
#include "hal.h"
#ifdef HOST_ONLY_LEAK_GUARD
#error "host PublicDefines leaked across target->host edge"
#endif
int main(void) {
	printf("sensor-%d\n", hal_version());
	return 0;
}
`,
		"build.go": `package main

import (
	"os"
	"strings"

	"github.com/spock2300/vmake/pkg/api"
	"hl-mcu-sdk/buildlib/pack"
)

func Main(p *api.Package) {
	p.OnConfig(func(ctx *api.ConfigContext) {
		ctx.AddGlobalDefines("TARGET_ONLY_FLAG=1")
		ctx.Option("enable_bootloader").
			SetType(api.OptionBool).
			SetDefault(false)
		ctx.Option("sign_key_id").
			SetType(api.OptionString).
			SetDefault("")
	})

	p.OnRequire(func(ctx *api.RequireContext) {
		ctx.AddRequires("acme/hl-mcu-sdk/hal")
		pack.Require(p, ctx, "enable_bootloader")
	})

	p.OnBuild(func(ctx *api.BuildContext) {
		ctx.Target("sensor_app").
			SetKind(api.TargetBinary).
			SetDefault(true).
			AddFiles("src/**/*.c").
			AddDeps("acme/hl-mcu-sdk/hal:hal")

		tagBytes, _ := os.ReadFile("tag.txt")
		pack.AddFirmwareTargets(p, ctx, pack.FirmwareSpec{
			AppTarget:     ":sensor_app",
			PartitionFile: "layout/partitions.json",
			IncludeBoot:   ctx.Bool("enable_bootloader"),
			SignKeyID:     ctx.String("sign_key_id"),
			BuildTag:      strings.TrimSpace(string(tagBytes)),
			OutputName:    "sensor_fw",
			InstallSubdir: "firmware",
		})
	})
}
`,
		"configs/default.json": `{
			"description": "Standard sensor SKU (no bootloader, unsigned)",
			"global": {
				"toolchain": "e2e-mcu-tc-a",
				"options": {
					"optimization": "s",
					"debug_info": "on",
					"assertions": "off"
				}
			},
			"entries": {
				"//": {
					"options": {
						"enable_bootloader": false,
						"sign_key_id": ""
					}
				}
			}
		}`,
		"configs/sku_pro.json": `{
			"description": "Pro sensor SKU (bundled bootloader + signed OTA)",
			"global": {
				"toolchain": "e2e-mcu-tc-b",
				"options": {
					"optimization": "2",
					"debug_info": "off",
					"assertions": "off"
				}
			},
			"entries": {
				"//": {
					"options": {
						"enable_bootloader": true,
						"sign_key_id": "prod-ecdsa-256"
					}
				}
			}
		}`,
	})

	// 4. Verify `vmake config check --all` passes for both SKUs.
	if stdout, stderr, code := runCLI(t, project, vmakeDir, env, "config", "check", "--all"); code != 0 {
		t.Fatalf("config check --all failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
	}

	// 5. Verify `vmake inspect -c sku_pro` reports containers (including pure-helper usages),
	//    host package metadata, namedOutputs, actionInputs, installPaths, and $target_output tokens.
	inspectProOut, stderr, code := runCLI(t, project, vmakeDir, env, "inspect", "-c", "sku_pro")
	if code != 0 {
		t.Fatalf("inspect -c sku_pro failed (code=%d): stderr=%s stdout=%s", code, stderr, inspectProOut)
	}
	var inspectDoc struct {
		Status string `json:"status"`
		Data   struct {
			Containers []struct {
				ID           string   `json:"id"`
				ScriptModule string   `json:"scriptModule"`
				Usages       []string `json:"usages"`
			} `json:"containers"`
			Packages []struct {
				Name      string `json:"name"`
				Host      bool   `json:"host"`
				BuildDir  string `json:"buildDir"`
				Toolchain string `json:"toolchain"`
				Platform  struct {
					TargetOS     string `json:"targetOs"`
					TargetTriple string `json:"targetTriple"`
				} `json:"platform"`
				Targets []struct {
					Name         string            `json:"name"`
					Inputs       []string          `json:"inputs"`
					Outputs      []string          `json:"outputs"`
					NamedOutputs map[string]string `json:"namedOutputs"`
					ActionInputs map[string]any    `json:"actionInputs"`
					InstallPaths []string          `json:"installPaths"`
					NoInstall    bool              `json:"noInstall"`
				} `json:"targets"`
			} `json:"packages"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(inspectProOut), &inspectDoc); err != nil {
		t.Fatalf("parse inspect -c sku_pro json: %v\n%s", err, inspectProOut)
	}
	if inspectDoc.Status != "ok" {
		t.Fatalf("inspect status = %q, want ok", inspectDoc.Status)
	}

	containerByID := map[string]struct {
		ScriptModule string
		Usages       []string
	}{}
	for _, c := range inspectDoc.Data.Containers {
		containerByID[c.ID] = struct {
			ScriptModule string
			Usages       []string
		}{ScriptModule: c.ScriptModule, Usages: c.Usages}
	}
	if sdkC, ok := containerByID["acme/hl-mcu-sdk"]; !ok || sdkC.ScriptModule != "hl-mcu-sdk" || !slices.Equal(sdkC.Usages, []string{"packages", "scripts"}) {
		t.Fatalf("acme/hl-mcu-sdk container = %+v, want scriptModule=hl-mcu-sdk usages=[packages scripts]", sdkC)
	}
	if metaC, ok := containerByID["acme/hl-pack-meta"]; !ok || metaC.ScriptModule != "hl-pack-meta" || !slices.Equal(metaC.Usages, []string{"scripts"}) {
		t.Fatalf("acme/hl-pack-meta container = %+v, want scriptModule=hl-pack-meta usages=[scripts]", metaC)
	}

	var hostBuildDirPro string
	var sawSensorFWImage bool
	for _, pkg := range inspectDoc.Data.Packages {
		if pkg.Name == "acme/hl-mcu-sdk/tools/mcubootpack" {
			if !pkg.Host || pkg.Toolchain != "host" || pkg.Platform.TargetOS != runtime.GOOS || pkg.Platform.TargetTriple != "" {
				t.Fatalf("unexpected host package inspect entry: %+v", pkg)
			}
			hostBuildDirPro = pkg.BuildDir
			if len(pkg.Targets) != 1 || !pkg.Targets[0].NoInstall {
				t.Fatalf("expected host tool target with noInstall=true, got %+v", pkg.Targets)
			}
		}
		if pkg.Name == "//" {
			for _, tgt := range pkg.Targets {
				if tgt.Name == "sensor_fw_image" {
					sawSensorFWImage = true
					if tgt.NamedOutputs["image"] == "" || tgt.NamedOutputs["ota"] == "" {
						t.Fatalf("sensor_fw_image missing namedOutputs: %+v", tgt.NamedOutputs)
					}
					if tgt.ActionInputs["sign_key_id"] != "prod-ecdsa-256" {
						t.Fatalf("sensor_fw_image actionInputs = %+v", tgt.ActionInputs)
					}
					wantInstalls := []string{"firmware/sensor_fw.img.bin", "firmware/sensor_fw.ota.bin"}
					if !slices.Equal(tgt.InstallPaths, wantInstalls) {
						t.Fatalf("sensor_fw_image installPaths = %v, want %v", tgt.InstallPaths, wantInstalls)
					}
					for _, wantToken := range []string{
						"$target_output(acme/hl-mcu-sdk/tools/mcubootpack:mcubootpack)",
						"$target_output(//:sensor_app)",
						"$target_output(//:sensor_fw_layout#manifest)",
						"$target_output(acme/hl-mcu-sdk/bootloader:bootloader#img)",
					} {
						if !slices.Contains(tgt.Inputs, wantToken) {
							t.Fatalf("sensor_fw_image inputs %v missing dry-run token %q", tgt.Inputs, wantToken)
						}
					}
				}
			}
		}
	}
	if hostBuildDirPro == "" {
		t.Fatal("host package acme/hl-mcu-sdk/tools/mcubootpack not found in inspect -c sku_pro")
	}
	if !sawSensorFWImage {
		t.Fatal("sensor_fw_image target not found in inspect -c sku_pro")
	}

	// Verify host package BuildDir is identical under `default` SKU.
	inspectDefOut, stderr, code := runCLI(t, project, vmakeDir, env, "inspect", "-c", "default")
	if code != 0 {
		t.Fatalf("inspect -c default failed (code=%d): stderr=%s", code, stderr)
	}
	var inspectDefDoc struct {
		Data struct {
			Packages []struct {
				Name     string `json:"name"`
				BuildDir string `json:"buildDir"`
			} `json:"packages"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(inspectDefOut), &inspectDefDoc); err != nil {
		t.Fatalf("parse inspect -c default json: %v", err)
	}
	var hostBuildDirDef string
	for _, pkg := range inspectDefDoc.Data.Packages {
		if pkg.Name == "acme/hl-mcu-sdk/tools/mcubootpack" {
			hostBuildDirDef = pkg.BuildDir
		}
	}
	if hostBuildDirDef != hostBuildDirPro {
		t.Fatalf("host package BuildDir rotated across SKUs: sku_pro=%q default=%q", hostBuildDirPro, hostBuildDirDef)
	}

	// 6. Verify `vmake deps why acme/hl-pack-meta --json` explains the pure-helper container chain.
	whyOut, stderr, code := runCLI(t, project, vmakeDir, env, "deps", "why", "acme/hl-pack-meta", "--json")
	if code != 0 {
		t.Fatalf("deps why acme/hl-pack-meta failed (code=%d): stderr=%s stdout=%s", code, stderr, whyOut)
	}
	var whyDoc struct {
		Kind   string     `json:"kind"`
		Exists bool       `json:"exists"`
		Needed bool       `json:"needed"`
		Paths  [][]string `json:"paths"`
	}
	if err := json.Unmarshal([]byte(whyOut), &whyDoc); err != nil {
		t.Fatalf("parse deps why json: %v\n%s", err, whyOut)
	}
	if whyDoc.Kind != "container" || !whyDoc.Exists || !whyDoc.Needed || len(whyDoc.Paths) == 0 {
		t.Fatalf("unexpected deps why output for pure-helper container: %+v", whyDoc)
	}

	// 7. Build + install sku_pro, verify lockfile, build report, installed artifacts, and install manifest.
	installPrefix := filepath.Join(project, "install")
	if stdout, stderr, code := runCLI(t, project, vmakeDir, env, "build", "-c", "sku_pro", "--install", "--prefix", installPrefix); code != 0 {
		t.Fatalf("build -c sku_pro --install failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
	}

	// Lockfile v2 must contain both acme/hl-mcu-sdk and pure-helper acme/hl-pack-meta.
	lf, err := lockfile.Load(filepath.Join(project, ".vmake", "vmake.lock"))
	if err != nil {
		t.Fatalf("load vmake.lock: %v", err)
	}
	if _, ok := lf.Containers["acme/hl-mcu-sdk"]; !ok {
		t.Fatalf("vmake.lock missing acme/hl-mcu-sdk: %+v", lf.Containers)
	}
	if _, ok := lf.Containers["acme/hl-pack-meta"]; !ok {
		t.Fatalf("vmake.lock missing pure-helper acme/hl-pack-meta: %+v", lf.Containers)
	}

	// Build report must record sensor_fw_image outputs and installed firmware artifacts,
	// and must NOT install mcubootpack or sensor_fw_layout.
	readBuildReport := func() (map[string]string, map[string][]string, []string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(project, "build", "vmake-build.json"))
		if err != nil {
			t.Fatalf("read vmake-build.json: %v", err)
		}
		var rep struct {
			Status  string `json:"status"`
			Targets []struct {
				Package string   `json:"package"`
				Target  string   `json:"target"`
				Status  string   `json:"status"`
				Outputs []string `json:"outputs"`
			} `json:"targets"`
			Artifacts []struct {
				Target      string `json:"target"`
				InstallPath string `json:"installPath"`
				SHA256      string `json:"sha256"`
			} `json:"artifacts"`
		}
		if err := json.Unmarshal(data, &rep); err != nil {
			t.Fatalf("parse vmake-build.json: %v", err)
		}
		if rep.Status != "succeeded" {
			t.Fatalf("vmake-build.json status = %q, want succeeded", rep.Status)
		}
		statuses := map[string]string{}
		outputs := map[string][]string{}
		for _, tgt := range rep.Targets {
			key := tgt.Package + ":" + tgt.Target
			statuses[key] = tgt.Status
			outputs[key] = tgt.Outputs
		}
		var artPaths []string
		for _, a := range rep.Artifacts {
			if a.SHA256 == "" {
				t.Fatalf("artifact %+v missing sha256", a)
			}
			artPaths = append(artPaths, filepath.ToSlash(a.InstallPath))
		}
		return statuses, outputs, artPaths
	}

	statusesPro, outputsPro, artPathsPro := readBuildReport()
	if statusesPro["acme/hl-mcu-sdk/tools/mcubootpack:mcubootpack"] != "built" {
		t.Fatalf("sku_pro mcubootpack status = %q, want built", statusesPro["acme/hl-mcu-sdk/tools/mcubootpack:mcubootpack"])
	}
	if len(outputsPro["//:sensor_fw_image"]) != 2 {
		t.Fatalf("sensor_fw_image outputs = %v, want 2 files", outputsPro["//:sensor_fw_image"])
	}
	var sawImgArt, sawOtaArt bool
	for _, p := range artPathsPro {
		if strings.HasSuffix(p, "/firmware/sensor_fw.img.bin") {
			sawImgArt = true
		}
		if strings.HasSuffix(p, "/firmware/sensor_fw.ota.bin") {
			sawOtaArt = true
		}
		if strings.Contains(p, "mcubootpack") || strings.Contains(p, "sensor_fw.layout.json") {
			t.Fatalf("unexpected non-installable target installed: %s", p)
		}
	}
	if !sawImgArt || !sawOtaArt {
		t.Fatalf("installed artifacts missing firmware outputs: %v", artPathsPro)
	}

	imgBytes, err := os.ReadFile(filepath.Join(installPrefix, "firmware", "sensor_fw.img.bin"))
	if err != nil {
		t.Fatalf("read installed sensor_fw.img.bin: %v", err)
	}
	for _, want := range []string{"IMG|", "banner=META_V1", "boot=true", "key=prod-ecdsa-256", `schema={"schema":"v2"}`, "WITH_BOOT"} {
		if !strings.Contains(string(imgBytes), want) {
			t.Fatalf("sensor_fw.img.bin missing %q:\n%s", want, string(imgBytes))
		}
	}

	// Install manifest must include pure-helper container acme/hl-pack-meta.
	mf, err := pipeline.LoadInstallManifest(filepath.Join(installPrefix, "manifest.json"))
	if err != nil {
		t.Fatalf("LoadInstallManifest: %v", err)
	}
	var sawMetaInManifest bool
	for _, entry := range mf.Packages {
		if entry.Name == "acme/hl-pack-meta" && entry.Version == "1.0.0" {
			sawMetaInManifest = true
		}
	}
	if !sawMetaInManifest {
		t.Fatalf("install/manifest.json missing pure-helper container acme/hl-pack-meta: %+v", mf.Packages)
	}

	// 8. Switch SKU to `default` with `--locked --offline`:
	//    - host tool mcubootpack stays up-to-date (zero rebuild)
	//    - sensor_fw_image rebuilds for default SKU (boot=false, key="")
	if stdout, stderr, code := runCLI(t, project, vmakeDir, env, "build", "-c", "default", "--locked", "--offline", "--install", "--prefix", installPrefix); code != 0 {
		t.Fatalf("build -c default --locked --offline failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
	}
	statusesDef, _, _ := readBuildReport()
	if statusesDef["acme/hl-mcu-sdk/tools/mcubootpack:mcubootpack"] != "up-to-date" {
		t.Fatalf("default SKU mcubootpack status = %q, want up-to-date", statusesDef["acme/hl-mcu-sdk/tools/mcubootpack:mcubootpack"])
	}
	imgDefBytes, err := os.ReadFile(filepath.Join(installPrefix, "firmware", "sensor_fw.img.bin"))
	if err != nil {
		t.Fatalf("read default sensor_fw.img.bin: %v", err)
	}
	if !strings.Contains(string(imgDefBytes), "boot=false") || strings.Contains(string(imgDefBytes), "WITH_BOOT") {
		t.Fatalf("default SKU sensor_fw.img.bin unexpected content:\n%s", string(imgDefBytes))
	}

	// 9. Verify `ScriptDigest` + `--explain` via `pkg link` on the pure-helper container:
	//    - Link acme/hl-pack-meta to a local git repo with updated Banner() logic.
	//    - Build with `--explain` -> explains script/helper change and updates output banner.
	//    - Edit only a comment in the linked helper -> remains up-to-date.
	linkedMeta := canonicalTempDir(t)
	writeCLIFiles(t, linkedMeta, map[string]string{
		"vmake.json": `{
			"script": {
				"module": "hl-pack-meta",
				"root": ".",
				"exports": ["meta"]
			}
		}`,
		"meta/meta.go": `package meta
func Banner() string { return "META_LINKED_V2" }
`,
	})
	runGitLine(t, linkedMeta, "init", "-q", "-b", "master")
	runGitLine(t, linkedMeta, "config", "user.email", "test@example.com")
	runGitLine(t, linkedMeta, "config", "user.name", "test")
	runGitLine(t, linkedMeta, "add", "-A")
	runGitLine(t, linkedMeta, "commit", "-q", "-m", "linked meta")

	if _, stderr, code := runCLI(t, project, vmakeDir, env, "pkg", "link", "acme/hl-pack-meta", linkedMeta); code != 0 {
		t.Fatalf("pkg link acme/hl-pack-meta failed: %s", stderr)
	}
	explainOut, stderr, code := runCLI(t, project, vmakeDir, env, "build", "-c", "default", "--explain", "--install", "--prefix", installPrefix)
	if code != 0 {
		t.Fatalf("build --explain after helper link failed (code=%d): stderr=%s stdout=%s", code, stderr, explainOut)
	}
	if !strings.Contains(explainOut, "build script or imported helper changed") {
		t.Fatalf("expected --explain to mention helper change:\n%s", explainOut)
	}
	imgLinkedBytes, err := os.ReadFile(filepath.Join(installPrefix, "firmware", "sensor_fw.img.bin"))
	if err != nil {
		t.Fatalf("read linked sensor_fw.img.bin: %v", err)
	}
	if !strings.Contains(string(imgLinkedBytes), "banner=META_LINKED_V2") {
		t.Fatalf("linked helper change did not propagate to firmware image:\n%s", string(imgLinkedBytes))
	}

	// Comment-only edit in linked helper must NOT re-run sensor_fw_layout.
	writeCLIFiles(t, linkedMeta, map[string]string{
		"meta/meta.go": `package meta
// comment-only edit
func Banner() string { return "META_LINKED_V2" }
`,
	})
	if stdout, stderr, code := runCLI(t, project, vmakeDir, env, "build", "-c", "default"); code != 0 {
		t.Fatalf("build after comment-only helper edit failed (code=%d): stderr=%s stdout=%s", code, stderr, stdout)
	}
	statusesComment, _, _ := readBuildReport()
	if statusesComment["//:sensor_fw_layout"] != "up-to-date" {
		t.Fatalf("sensor_fw_layout re-ran after comment-only helper edit: status=%q", statusesComment["//:sensor_fw_layout"])
	}

	// Action input change in the same BuildDir (without rotating BuildKey via package option)
	// must explain "action inputs changed".
	writeCLIFiles(t, project, map[string]string{
		"tag.txt": "rev2",
	})
	explainActOut, stderr, code := runCLI(t, project, vmakeDir, env, "build", "-c", "default", "--explain")
	if code != 0 {
		t.Fatalf("build with changed action input --explain failed (code=%d): stderr=%s stdout=%s", code, stderr, explainActOut)
	}
	if !strings.Contains(explainActOut, "action inputs changed") {
		t.Fatalf("expected --explain to report action inputs changed:\n%s", explainActOut)
	}

	// 10. Private helper rejection: consumer directly importing hl-mcu-sdk/buildlib/internal/layout must fail.
	badProject := canonicalTempDir(t)
	writeCLIFiles(t, badProject, map[string]string{
		"vmake.json": `{
			"roots": ["//"],
			"modules": {"acme/hl-mcu-sdk": ">=1.4.0"},
			"script": {"imports": ["acme/hl-mcu-sdk"]}
		}`,
		"build.go": `package main
import (
	"github.com/spock2300/vmake/pkg/api"
	"hl-mcu-sdk/buildlib/internal/layout"
)
func Main(p *api.Package) {
	p.OnBuild(func(ctx *api.BuildContext) {
		_ = layout.RenderManifest
	})
}
`,
	})
	_, badStderr, badCode := runCLI(t, badProject, vmakeDir, env, "inspect")
	if badCode == 0 {
		t.Fatal("expected direct import of private SDK helper to fail")
	}
	if !strings.Contains(badStderr, "not exported") && !strings.Contains(badStderr, "internal") {
		t.Fatalf("expected private helper rejection message, got: %s", badStderr)
	}
}
