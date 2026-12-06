package quiet

import (
	"os"
	"testing"

	iexec "github.com/spock2300/vmake/internal/exec"
	vlog "github.com/spock2300/vmake/pkg/log"
)

func restoreLogAndExec(t *testing.T) {
	t.Helper()
	level, execQuiet := vlog.GetLevel(), iexec.IsQuiet()
	t.Cleanup(func() {
		vlog.SetLevel(level)
		iexec.SetQuiet(execQuiet)
	})
	vlog.SetLevel(vlog.VerboseLevel)
	iexec.SetQuiet(false)
}

func TestProbeScopeRestoresAndNests(t *testing.T) {
	restoreLogAndExec(t)

	outer := ProbeScope(true, true)
	if !vlog.IsQuiet() || !iexec.IsQuiet() {
		t.Fatalf("ProbeScope(true, true) did not quiet log=%v exec=%v", vlog.IsQuiet(), iexec.IsQuiet())
	}

	inner := ProbeScope(false, false)
	if !vlog.IsQuiet() || !iexec.IsQuiet() {
		t.Fatalf("inner no-op scope changed the outer quiet state: log=%v exec=%v", vlog.IsQuiet(), iexec.IsQuiet())
	}
	inner()
	if !vlog.IsQuiet() || !iexec.IsQuiet() {
		t.Fatalf("inner restore ended the outer scope: log=%v exec=%v", vlog.IsQuiet(), iexec.IsQuiet())
	}

	outer()
	if vlog.GetLevel() != vlog.VerboseLevel || iexec.IsQuiet() {
		t.Fatalf("outer restore did not recover the previous state: level=%v execQuiet=%v", vlog.GetLevel(), iexec.IsQuiet())
	}

	outer()
	if vlog.GetLevel() != vlog.VerboseLevel || iexec.IsQuiet() {
		t.Fatalf("restore is not idempotent: level=%v execQuiet=%v", vlog.GetLevel(), iexec.IsQuiet())
	}
}

func TestLogQuietRestoresThePreviousLevel(t *testing.T) {
	restoreLogAndExec(t)

	restore := LogQuiet()
	if !vlog.IsQuiet() {
		t.Fatalf("LogQuiet did not quiet the logger")
	}
	restore()
	if vlog.GetLevel() != vlog.VerboseLevel {
		t.Fatalf("LogQuiet restore left level=%v, want VerboseLevel", vlog.GetLevel())
	}
	restore()
}

func TestStreamsSilenceAndRestoreProcessStreams(t *testing.T) {
	out, errOut := os.Stdout, os.Stderr
	t.Cleanup(func() {
		os.Stdout, os.Stderr = out, errOut
	})

	restore := Streams()
	if os.Stdout == out || os.Stderr == errOut {
		t.Fatalf("Streams did not replace the process streams")
	}
	if _, err := os.Stdout.WriteString("discarded"); err != nil {
		t.Fatalf("write to silenced stdout: %v", err)
	}
	restore()
	if os.Stdout != out || os.Stderr != errOut {
		t.Fatalf("Streams restore did not recover os.Stdout/os.Stderr")
	}
}

func TestSilenceStdoutKeepsStderr(t *testing.T) {
	out, errOut := os.Stdout, os.Stderr
	t.Cleanup(func() {
		os.Stdout, os.Stderr = out, errOut
	})

	restore := SilenceStdout()
	if os.Stdout == out {
		t.Fatalf("SilenceStdout did not replace os.Stdout")
	}
	if os.Stderr != errOut {
		t.Fatalf("SilenceStdout replaced os.Stderr")
	}
	restore()
	if os.Stdout != out {
		t.Fatalf("SilenceStdout restore did not recover os.Stdout")
	}
}

func TestEnterScriptSilencesOnlyStreams(t *testing.T) {
	restoreLogAndExec(t)
	out, errOut := os.Stdout, os.Stderr
	t.Cleanup(func() {
		os.Stdout, os.Stderr = out, errOut
	})

	restore := Enter(Script)
	if vlog.GetLevel() != vlog.VerboseLevel {
		t.Fatalf("Enter(Script) changed the log level to %v", vlog.GetLevel())
	}
	if os.Stdout == out {
		t.Fatalf("Enter(Script) did not silence os.Stdout")
	}
	restore()
	if os.Stdout != out || os.Stderr != errOut {
		t.Fatalf("Enter(Script) restore did not recover the process streams")
	}
}
