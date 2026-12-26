package build

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

func TestPostLinkPrefixedWindowsOutput(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project space")
	buildDir := filepath.Join(dir, "build")
	output := filepath.Join(buildDir, "firmware")
	derived := output + ".bin"
	if err := os.MkdirAll(buildDir, 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{output, derived} {
		if err := os.WriteFile(path, []byte("firmware"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	target := api.NewTargetRegistry().Target("firmware").SetKind(api.TargetBinary).SetDefault(true).
		AddPostLink("objcopy", "-O", "binary", "{output}", "./{output}.bin").
		AddOutputs("./{output}.bin", "./{output}")
	args := expandPostLinkArgs(api.BindTargetPostLinkSteps(target)[0].Args, dir, output)
	wantArgs := []string{"-O", "binary", "build/firmware", "./build/firmware.bin"}
	if !reflect.DeepEqual(args, wantArgs) {
		t.Fatalf("post-link arguments=%v, want %v", args, wantArgs)
	}
	if paths := postLinkOutputPaths(target, dir, output); !reflect.DeepEqual(paths, []string{derived}) {
		t.Fatalf("declared outputs=%v, want [%s]", paths, derived)
	}
	graph, err := NewBuildGraph(map[string]map[string]*api.Target{"p": {"firmware": target}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	node := graph.Nodes["p:firmware"]
	resolved := &ResolvedTarget{Node: node, OutputPath: output}
	dirs := &api.PkgDirs{SourceDir: dir, BuildDir: buildDir}
	scheduler := &Scheduler{
		ctx:      context.Background(),
		packages: map[string]PackageSpec{"p": {Info: &PkgInfo{PkgDirs: *dirs}}},
		defaultProfile: &toolProfile{
			toolchain:     &toolchain.Toolchain{},
			platform:      api.Platform{OS: "none"},
			linker:        NewLinker(&ResolvedTools{CC: "cc", AR: "ar"}),
			resolvedTools: &ResolvedTools{OBJCOPY: "objcopy"},
		},
	}
	saveTestLinkRecord(t, scheduler, resolved, nil)
	if testNeedRelink(t, scheduler, resolved, nil) {
		t.Fatal("existing prefixed post-link output triggers relinking")
	}
	prefix := filepath.Join(dir, "install")
	installer := NewArtifactInstaller(graph, map[string]*api.PkgDirs{"p": dirs}, prefix)
	installer.SetPackageInfo("p", installInfoFor(t, "p", graph, dirs, "", "none"))
	if err := installer.InstallAll(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(prefix, "bin", "firmware.bin")); err != nil {
		t.Fatalf("prefixed post-link output not installed: %v", err)
	}
	if err := os.Remove(derived); err != nil {
		t.Fatal(err)
	}
	if !testNeedRelink(t, scheduler, resolved, nil) {
		t.Fatal("missing prefixed post-link output does not trigger relinking")
	}
}
