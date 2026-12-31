package log

import (
	"fmt"
	"io"
	"os"
	"sync"
)

type Level int

const (
	Quiet Level = iota
	Normal
	VerboseLevel
	VeryVerbose
)

var (
	mu     sync.Mutex
	level  Level = Normal
	stdout io.Writer
	stderr io.Writer
)

// outWriter and errWriter follow os.Stdout/os.Stderr until the command layer
// binds the invocation's writers.
func outWriter() io.Writer {
	if stdout != nil {
		return stdout
	}
	return os.Stdout
}

func errWriter() io.Writer {
	if stderr != nil {
		return stderr
	}
	return os.Stderr
}

func SetLevel(l Level) {
	level = l
}

func GetLevel() Level {
	return level
}

// SetOutput redirects informational output. The command layer points it at the
// writer of the running invocation.
func SetOutput(w io.Writer) {
	stdout = w
}

// SetErrorOutput redirects error output.
func SetErrorOutput(w io.Writer) {
	stderr = w
}

// IsQuiet reports whether output is suppressed (-q).
func IsQuiet() bool {
	return level <= Quiet
}

// IsVerbose reports whether verbose detail output (-v / -V) is enabled.
func IsVerbose() bool {
	return level >= VerboseLevel
}

func writeLine(w io.Writer, format string, args ...any) {
	mu.Lock()
	defer mu.Unlock()
	fmt.Fprintf(w, format+"\n", args...)
}

func Debug(format string, args ...any) {
	if level >= VeryVerbose {
		writeLine(outWriter(), format, args...)
	}
}

// Verbose prints detail-only output (-v) that is not part of the default
// progress view.
func Verbose(format string, args ...any) {
	if level >= VerboseLevel {
		writeLine(outWriter(), format, args...)
	}
}

func Info(format string, args ...any) {
	if level >= Normal {
		writeLine(outWriter(), format, args...)
	}
}

func Error(format string, args ...any) {
	writeLine(errWriter(), format, args...)
}

func Fatal(format string, args ...any) {
	writeLine(errWriter(), format, args...)
	os.Exit(1)
}
