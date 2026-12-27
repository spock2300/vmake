package toolchain

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestRegistrationPublishesTogetherAndCopiesTools(t *testing.T) {
	m := &Manager{}
	r := NewRegistration(m)
	tc := &Toolchain{Name: "plugin", Tools: Tools{CC: "original"}}
	if err := r.RegisterToolchain("plugin", tc); err != nil {
		t.Fatal(err)
	}
	tc.Tools.CC = "changed"
	r.GetToolchains()["plugin"].Tools.CC = "also changed"
	r.AddGlobalCFlags("first", "repeat", "repeat")
	r.AddGlobalCxxFlags("cxx")
	r.AddGlobalLdFlags("ld")
	r.AddGlobalLinks("m")
	r.SetOnMissing("plugin", func(string) (*Toolchain, error) { return nil, errors.New("missing") })
	flags := BindToolchainGlobalFlags(m)
	if len(m.extensions) != 0 || len(m.onMissing) != 0 || len(flags[0]) != 0 || len(flags[3]) != 0 {
		t.Fatal("registration became visible before commit")
	}
	if err := r.Commit(); err != nil {
		t.Fatal(err)
	}
	if m.extensions["plugin"].Tools.CC != "original" || m.onMissing["plugin"] == nil {
		t.Fatal("toolchain snapshot or missing handler was not published")
	}
	flags = BindToolchainGlobalFlags(m)
	if !slices.Equal(flags[0], []string{"first", "repeat", "repeat"}) || !slices.Equal(flags[1], []string{"cxx"}) || !slices.Equal(flags[2], []string{"ld"}) || !slices.Equal(flags[3], []string{"m"}) {
		t.Fatal("flag ordering changed")
	}
	r.GetToolchains()["plugin"].Tools.CC = "after commit"
	if m.extensions["plugin"].Tools.CC != "original" {
		t.Fatal("toolchain listing exposes manager state")
	}
	if err := r.Commit(); err != nil {
		t.Fatal(err)
	}
	r.AddGlobalCFlags("late")
	r.AddGlobalLinks("pthread")
	flags = BindToolchainGlobalFlags(m)
	if !slices.Equal(flags[0], []string{"first", "repeat", "repeat", "late"}) || !slices.Equal(flags[3], []string{"m", "pthread"}) {
		t.Fatal("late committed flag callback was lost")
	}
}

func TestRegistrationAbortDiscardsEveryMutation(t *testing.T) {
	m := &Manager{}
	r := NewRegistration(m)
	if err := r.RegisterToolchain("plugin", &Toolchain{Name: "plugin"}); err != nil {
		t.Fatal(err)
	}
	r.SetOnMissing("plugin", func(string) (*Toolchain, error) { return nil, nil })
	r.AddGlobalCFlags("failed")
	r.AddGlobalLinks("m")
	r.Abort()
	r.AddGlobalCFlags("late")
	r.AddGlobalLinks("late-link")
	r.SetOnMissing("other", func(string) (*Toolchain, error) { return nil, nil })
	if err := r.Commit(); err == nil {
		t.Fatal("aborted registration committed")
	}
	flags := BindToolchainGlobalFlags(m)
	if len(m.extensions) != 0 || len(m.onMissing) != 0 || len(flags[0]) != 0 || len(flags[3]) != 0 {
		t.Fatal("aborted plugin left registered state")
	}
}

func TestRegistrationConflictDoesNotPartiallyCommit(t *testing.T) {
	m := &Manager{}
	r := NewRegistration(m)
	for _, name := range []string{"new", "conflict"} {
		if err := r.RegisterToolchain(name, &Toolchain{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	r.AddGlobalLdFlags("failed")
	r.SetOnMissing("new", func(string) (*Toolchain, error) { return nil, nil })
	if err := m.RegisterToolchain("conflict", &Toolchain{Name: "conflict"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Commit(); err == nil {
		t.Fatal("conflicting registration succeeded")
	}
	flags := BindToolchainGlobalFlags(m)
	if len(m.extensions) != 1 || m.extensions["new"] != nil || len(m.onMissing) != 0 || len(flags[2]) != 0 {
		t.Fatal("conflicting registration partially committed")
	}
}

func TestRegistrationPostCommitSnapshotsToolchains(t *testing.T) {
	m := &Manager{}
	r := NewRegistration(m)
	if err := r.Commit(); err != nil {
		t.Fatal(err)
	}
	tc := &Toolchain{Name: "plugin", Tools: Tools{CC: "original"}}
	if err := r.RegisterToolchain("plugin", tc); err != nil {
		t.Fatal(err)
	}
	tc.Tools.CC = "changed"
	if m.extensions["plugin"].Tools.CC != "original" {
		t.Fatal("post-commit registration shares the caller toolchain")
	}
	if r.RegisterToolchain("plugin", nil) == nil {
		t.Fatal("post-commit registration accepted a nil toolchain")
	}
}

func TestRegistrationNativeSymbolsAreNotExposed(t *testing.T) {
	for _, name := range []string{"Registration", "NewRegistration", "Manager", "GetManager"} {
		if _, exists := PluginYaegiSymbols()[name]; exists {
			t.Fatalf("native symbol %s is exposed to scripts", name)
		}
	}
}

func TestToolchainRegistrationRequiresAbsoluteInstallPath(t *testing.T) {
	abs := t.TempDir()
	for _, rel := range []string{"toolchain", "./tc", "../tc", "C:rel", "tc\x00", "tc\n"} {
		t.Run("manager/"+rel, func(t *testing.T) {
			m := &Manager{}
			err := m.RegisterToolchain("plugin", &Toolchain{Name: "plugin", InstallPath: rel})
			if err == nil {
				t.Fatalf("Manager.RegisterToolchain accepted relative InstallPath %q", rel)
			}
			if len(m.extensions) != 0 {
				t.Fatalf("failed registration mutated manager: %v", m.extensions)
			}
			if rel == "toolchain" || rel == "./tc" || rel == "../tc" || rel == "C:rel" {
				if !strings.Contains(err.Error(), "absolute") {
					t.Fatalf("error %v does not require absolute path", err)
				}
			}
		})
		t.Run("registration/"+rel, func(t *testing.T) {
			m := &Manager{}
			r := NewRegistration(m)
			if err := r.RegisterToolchain("plugin", &Toolchain{Name: "plugin", InstallPath: abs}); err != nil {
				t.Fatal(err)
			}
			if err := r.RegisterToolchain("bad", &Toolchain{Name: "bad", InstallPath: rel}); err == nil {
				t.Fatalf("Registration.RegisterToolchain accepted relative InstallPath %q", rel)
			}
			if len(r.toolchains) != 1 || r.toolchains["bad"] != nil {
				t.Fatalf("failed registration staged invalid toolchain: %v", r.toolchains)
			}
			r.Abort()
			if len(m.extensions) != 0 {
				t.Fatal("aborted registration left state")
			}
		})
		t.Run("post-commit/"+rel, func(t *testing.T) {
			m := &Manager{}
			r := NewRegistration(m)
			if err := r.Commit(); err != nil {
				t.Fatal(err)
			}
			err := r.RegisterToolchain("plugin", &Toolchain{Name: "plugin", InstallPath: rel})
			if err == nil || len(m.extensions) != 0 {
				t.Fatalf("post-commit relative registration = %v, extensions=%v", err, m.extensions)
			}
			if err.Error() != "" && (rel == "toolchain" || rel == "./tc" || rel == "../tc" || rel == "C:rel") && !strings.Contains(err.Error(), "absolute") {
				t.Fatalf("post-commit error %v does not require absolute path", err)
			}
		})
	}
	m := &Manager{}
	for _, tc := range []*Toolchain{
		{Name: "empty"},
		{Name: "abs", InstallPath: abs},
	} {
		if err := m.RegisterToolchain(tc.Name, tc); err != nil {
			t.Fatalf("valid toolchain %q rejected: %v", tc.Name, err)
		}
	}
}

func TestRegistrationCommitRejectsInvalidStagedToolchainAtomically(t *testing.T) {
	m := &Manager{}
	r := NewRegistration(m)
	abs := t.TempDir()
	if err := r.RegisterToolchain("good", &Toolchain{Name: "good", InstallPath: abs}); err != nil {
		t.Fatal(err)
	}
	r.AddGlobalCFlags("-staged")
	r.toolchains["good"].InstallPath = "relative"
	if err := r.Commit(); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("Commit = %v, want absolute error", err)
	}
	flags := BindToolchainGlobalFlags(m)
	if len(m.extensions) != 0 || len(flags[0]) != 0 {
		t.Fatal("invalid staged registration partially committed")
	}
}
