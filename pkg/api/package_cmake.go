package api

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/spock2300/vmake/internal/exec"
	vlog "github.com/spock2300/vmake/pkg/log"
)

// printCMakeDetail streams default-visible CMake detail. Warning/error lines
// and their indented continuation lines go to stderr; allErrors sends every
// line there too (the quiet failure path). A diagnostic block ends with a
// blank stderr line so consumers can delimit continuation lines even when the
// captured output drops CMake's own separators.
func printCMakeDetail(lines []string, allErrors bool) {
	inDiagnostic := false
	endDiagnostic := func() {
		if inDiagnostic {
			vlog.Error("")
			inDiagnostic = false
		}
	}
	for _, line := range lines {
		switch {
		case cmakeDiagnosticL1n3(line):
			inDiagnostic = true
		case line == "" || line[0] != ' ' && line[0] != '\t':
			endDiagnostic()
		}
		if inDiagnostic || allErrors {
			vlog.Error("%s", line)
		} else {
			vlog.Info("%s", line)
		}
	}
	endDiagnostic()
}

var cmakeHeartbeatInterval = exec.DefaultProgressInterval

var cmakeProgressLine = regexp.MustCompile(`^(?:\[\d+/\d+\]|\[\s*\d+%\])`)

// renderCMakeOutput reports the one-line summary and the default-visible
// detail lines for a captured configure/build/install stage. Ninja progress and
// CMake up-to-date chatter are counted but hidden; install scaffolding is
// hidden. Configure hides its "-- ..." progress scaffolding while keeping
// warning and error lines.
func renderCMakeOutput(phase, output string) (string, []string) {
	var steps, installed, upToDate int
	var detail []string
	for _, line := range splitCMakeLines(output) {
		switch {
		case cmakeProgressLine.MatchString(line):
			steps++
		case strings.HasPrefix(line, "ninja: no work to do"):
		case strings.HasPrefix(line, "-- Up-to-date:"):
			upToDate++
		case strings.HasPrefix(line, "-- Install configuration:"):
		case strings.HasPrefix(line, "-- Installing:"):
			installed++
			detail = append(detail, line)
		case phase == "configure" && strings.HasPrefix(line, "-- ") && !cmakeDiagnosticL1n3(line):
		default:
			detail = append(detail, line)
		}
	}
	if phase == "configure" {
		return "  cmake configure: done", detail
	}
	if phase == "install" {
		return fmt.Sprintf("  cmake install: %d installed, %d up to date", installed, upToDate), detail
	}
	switch steps {
	case 0:
		return "  cmake build: up to date", detail
	case 1:
		return "  cmake build: 1 step", detail
	}
	return fmt.Sprintf("  cmake build: %d steps", steps), detail
}

func cmakeDiagnosticL1n3(line string) bool {
	lower := strings.ToLower(line)
	return strings.Contains(lower, "warning:") || strings.Contains(lower, "cmake warning") ||
		strings.Contains(lower, "cmake deprecation warning") || strings.Contains(lower, "cmake dev warning") ||
		strings.Contains(lower, "cmake author warning") || strings.Contains(lower, "error:") ||
		strings.Contains(lower, "cmake error")
}

func splitCMakeLines(output string) []string {
	var lines []string
	for _, line := range strings.Split(output, "\n") {
		if line = strings.TrimSuffix(line, "\r"); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}
