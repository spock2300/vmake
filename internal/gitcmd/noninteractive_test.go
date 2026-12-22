package gitcmd

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func unsetNonInteractiveEnv(t *testing.T) {
	t.Helper()
	t.Setenv(NonInteractiveEnvVar, "")
	if err := os.Unsetenv(NonInteractiveEnvVar); err != nil {
		t.Fatal(err)
	}
}

func TestArgsNonInteractiveOptIn(t *testing.T) {
	unsetNonInteractiveEnv(t)
	base := slices.Clone(Args("ls-remote", "url"))
	for _, tc := range []struct {
		name  string
		value string
		set   bool
	}{
		{"unset", "", false},
		{"empty", "", true},
		{"0", "0", true},
		{"true", "true", true},
		{"01", "01", true},
	} {
		t.Run("off_"+tc.name, func(t *testing.T) {
			t.Setenv(NonInteractiveEnvVar, tc.value)
			if !tc.set {
				if err := os.Unsetenv(NonInteractiveEnvVar); err != nil {
					t.Fatal(err)
				}
			}
			if got := Args("ls-remote", "url"); !slices.Equal(got, base) {
				t.Fatalf("Args with env %q = %v, want unchanged %v", tc.value, got, base)
			}
		})
	}
	t.Setenv(NonInteractiveEnvVar, "1")
	got := Args("ls-remote", "url")
	joined := strings.Join(got, " ")
	for _, want := range []string{
		"-c credential.helper=",
		"-c core.askPass=",
		"-c credential.interactive=false",
		"-c core.autocrlf=false",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("Args() = %v, missing %q", got, want)
		}
	}
	if strings.Contains(joined, "credential.interactive=never") {
		t.Fatalf("Args() used credential.interactive=never: %v", got)
	}
	if tail := got[len(got)-2:]; tail[0] != "ls-remote" || tail[1] != "url" {
		t.Fatalf("Args() did not preserve original args at end: %v", got)
	}
	metadata := strings.Join(Args("--exec-path"), " ")
	for _, want := range []string{"credential.helper=", "core.askPass=", "credential.interactive=false", "--exec-path"} {
		if !strings.Contains(metadata, want) {
			t.Errorf("metadata Args() missing %q: %s", want, metadata)
		}
	}
}

func TestNonInteractiveEnvContract(t *testing.T) {
	base := []string{
		"GIT_TERMINAL_PROMPT=1",
		"SSH_ASKPASS_REQUIRE=force",
		"GIT_ASKPASS=/bad/askpass",
		"SSH_ASKPASS=/bad/ssh-askpass",
		"GIT_CONFIG=/bad/config",
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=credential.helper",
		"GIT_CONFIG_VALUE_0=/bad/helper",
		"GIT_CONFIG_KEY_10=core.askPass",
		"GIT_CONFIG_VALUE_10=/bad/askpass",
		"GIT_CONFIG_GLOBAL=/kept/global",
		"GIT_CONFIG_SYSTEM=/kept/system",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_PARAMETERS='core.askPass=/bad'",
		"KEEP=yes",
	}
	for _, value := range []string{"", "0", "true"} {
		t.Run("off_"+value, func(t *testing.T) {
			t.Setenv(NonInteractiveEnvVar, value)
			if got := NonInteractiveEnv(slices.Clone(base)); !slices.Equal(got, base) {
				t.Fatalf("off env changed: %v", got)
			}
		})
	}
	t.Setenv(NonInteractiveEnvVar, "1")
	env := NonInteractiveEnv(slices.Clone(base))
	text := strings.Join(env, "\n")
	for _, want := range []string{
		"GIT_TERMINAL_PROMPT=0",
		"SSH_ASKPASS_REQUIRE=never",
		"GIT_CONFIG_GLOBAL=/kept/global",
		"GIT_CONFIG_SYSTEM=/kept/system",
		"GIT_CONFIG_NOSYSTEM=1",
		"KEEP=yes",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("env missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{
		"GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_CONFIG=", "GIT_CONFIG_COUNT=",
		"GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_", "GIT_CONFIG_PARAMETERS=",
		"GIT_TERMINAL_PROMPT=1", "SSH_ASKPASS_REQUIRE=force",
	} {
		if strings.Contains(text, unwanted) {
			t.Errorf("env retained %q:\n%s", unwanted, text)
		}
	}

	if got := nonInteractiveEnv([]string{"git_askpass=/bad", "git_config_key_0=x", "GIT_CONFIG_GLOBAL=/ok"}, true); strings.Contains(strings.Join(got, "\n"), "/bad") || strings.Contains(strings.Join(got, "\n"), "git_config_key_0") {
		t.Fatalf("windows case-insensitive env not stripped: %v", got)
	}
	if got := nonInteractiveEnv([]string{"git_askpass=/unix", "GIT_CONFIG_GLOBAL=/ok"}, false); !slices.Contains(got, "git_askpass=/unix") {
		t.Fatalf("unix lowercase key unexpectedly stripped: %v", got)
	}
}

func TestNonInteractiveArgsPrependsWithoutDuplicates(t *testing.T) {
	t.Setenv(NonInteractiveEnvVar, "0")
	plain := []string{"ls-remote", "url"}
	if got := NonInteractiveArgs(plain); !slices.Equal(got, plain) {
		t.Fatalf("off NonInteractiveArgs = %v", got)
	}
	t.Setenv(NonInteractiveEnvVar, "1")
	got := NonInteractiveArgs(plain)
	joined := strings.Join(got, " ")
	for _, want := range []string{"-c credential.helper=", "-c core.askPass=", "-c credential.interactive=false"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("NonInteractiveArgs missing %q: %v", want, got)
		}
	}
	if got[len(got)-2] != "ls-remote" || got[len(got)-1] != "url" {
		t.Fatalf("NonInteractiveArgs changed trailing args: %v", got)
	}
	already := Args("ls-remote", "url")
	if got := NonInteractiveArgs(already); !slices.Equal(got, already) {
		t.Fatalf("NonInteractiveArgs duplicated existing flags: %v", got)
	}
}
