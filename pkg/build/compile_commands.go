package build

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/jsonio"
)

type CompileCommand struct {
	Directory string   `json:"directory"`
	Command   string   `json:"command,omitempty"`
	Arguments []string `json:"arguments"`
	File      string   `json:"file"`
}

type CompileCommandsWriter struct {
	commands []CompileCommand
	mu       sync.Mutex
}

func NewCompileCommandsWriter() *CompileCommandsWriter {
	return &CompileCommandsWriter{
		commands: make([]CompileCommand, 0),
	}
}

// AddSpec records one already-derived compile command. The scheduler uses the
// same command value for the action record, so compile_commands.json and the
// incremental signature cannot describe different compilers or flags.
func (w *CompileCommandsWriter) AddSpec(dir, src string, spec commandSpec) {
	cmdStr := iexec.FormatCommandLine(spec.Program, spec.Args)

	w.mu.Lock()
	w.commands = append(w.commands, CompileCommand{
		Directory: dir,
		Command:   cmdStr,
		Arguments: append([]string{spec.Program}, spec.Args...),
		File:      resolveWorkPath(dir, src),
	})
	w.mu.Unlock()
}

func (w *CompileCommandsWriter) Save(outputPath string) error {
	w.mu.Lock()
	commands := append([]CompileCommand{}, w.commands...)
	w.mu.Unlock()

	var existing []CompileCommand
	if _, err := os.Stat(outputPath); err == nil {
		if err := jsonio.Load(outputPath, &existing); err != nil {
			return fmt.Errorf("merge existing %s: %w", outputPath, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	byOutput := make(map[[2]string]CompileCommand, len(existing)+len(commands))
	for _, c := range append(existing, commands...) {
		output := ""
		for i := 0; i+1 < len(c.Arguments); i++ {
			if c.Arguments[i] == "-o" {
				output = c.Arguments[i+1]
			}
		}
		if output == "" {
			return fmt.Errorf("compile command for %s has no output argument", c.File)
		}
		key := [2]string{filepath.Clean(resolveWorkPath(c.Directory, c.File)), filepath.Clean(resolveWorkPath(c.Directory, output))}
		byOutput[key] = c
	}
	merged := make([]CompileCommand, 0, len(byOutput))
	for _, c := range byOutput {
		merged = append(merged, c)
	}

	slices.SortFunc(merged, func(a, b CompileCommand) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Command, b.Command))
	})
	return jsonio.Save(outputPath, merged)
}
