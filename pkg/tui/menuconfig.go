package tui

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/config"
	"github.com/spock2300/vmake/pkg/kconfig"
)

type makeResolver func() (string, error)

type menuconfigDone struct {
	unit, pkgName string
	input         config.KConfigInput
	text          string
	err           error
}

type menuconfigEdit struct {
	root    string
	entry   *api.KConfigEntry
	resolve makeResolver
	process *exec.Cmd
	result  menuconfigDone
}

func (e *menuconfigEdit) SetStdin(in io.Reader)   { e.process.Stdin = in }
func (e *menuconfigEdit) SetStdout(out io.Writer) { e.process.Stdout = out }
func (e *menuconfigEdit) SetStderr(out io.Writer) { e.process.Stderr = out }

func menuconfigConfigPath(entry *api.KConfigEntry, dir string) (string, error) {
	path, err := kconfig.ResolveConfigPath(entry, dir)
	if err == nil && path != "" {
		return path, nil
	}
	if err != nil {
		return "", fmt.Errorf("invalid Kconfig config path: %w", err)
	}
	if entry != nil && entry.ConfigPath() != "" {
		return "", fmt.Errorf("invalid Kconfig config path %q", entry.ConfigPath())
	}
	return "", fmt.Errorf("Kconfig source directory is empty; cannot locate config path")
}

func menuconfigProcess(entry *api.KConfigEntry, workDir string, resolve makeResolver) (*exec.Cmd, error) {
	dir := entry.SrcDir()
	if dir == "" {
		dir = workDir
	}
	configPath, err := menuconfigConfigPath(entry, dir)
	if err != nil {
		return nil, err
	}
	program, args := entry.MenuconfigCmd(), entry.MenuconfigArgs()
	if program == "" {
		var err error
		program, err = resolve()
		if err != nil {
			return nil, fmt.Errorf("menuconfig: %w", err)
		}
		args = []string{"menuconfig"}
	}
	cmd := exec.Command(program, args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "KCONFIG_CONFIG="+filepath.ToSlash(configPath))
	return cmd, nil
}

func prepareMenuconfig(entry *api.KConfigEntry, dir string, input config.KConfigInput, resolve makeResolver) error {
	path, err := menuconfigConfigPath(entry, dir)
	if err != nil {
		return err
	}
	if input.Text != "" {
		return os.WriteFile(path, []byte(input.Text), 0600)
	}
	if input.ForcePreset {
		if err := os.Truncate(path, 0); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	_, err = kconfig.GeneratePreset(kconfig.PresetRequest{
		Entry:          entry,
		SelectedPreset: input.Preset,
		SourceDir:      dir,
		ConfigPath:     path,
		SkipExisting:   !input.ForcePreset,
		RunMake: func(dir string, env map[string]string, args ...string) error {
			makeTool, err := resolve()
			if err != nil {
				return fmt.Errorf("generate preset %s: %w", strings.Join(args, " "), err)
			}
			if env == nil {
				env = map[string]string{}
			}
			env["KCONFIG_CONFIG"] = filepath.ToSlash(path)
			makeArgs := append([]string{"-C", filepath.ToSlash(dir)}, args...)
			_, err = iexec.RunWithOptions(makeTool, makeArgs, iexec.RunOptions{Quiet: true, Env: env})
			if err == nil && input.ForcePreset {
				if info, statErr := os.Stat(path); statErr != nil || info.Size() == 0 {
					return fmt.Errorf("preset %s produced no nonempty file at %s (check KCONFIG_CONFIG)", input.Preset, path)
				}
			}
			return err
		},
	})
	return err
}

func (e *menuconfigEdit) Run() error {
	cmd := e.process
	path, err := menuconfigConfigPath(e.entry, cmd.Dir)
	if err != nil {
		return err
	}
	var before []byte
	text, err := kconfig.Edit(e.root, path, func() error {
		if err := prepareMenuconfig(e.entry, cmd.Dir, e.result.input, e.resolve); err != nil {
			return err
		}
		var err error
		before, err = os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", iexec.FormatCommandLine(cmd.Path, cmd.Args[1:]), err)
		}
		return nil
	})
	if err == nil && text != string(before) {
		e.result.text = text
	}
	return err
}

func (m *Model) runMenuconfig(entry *api.KConfigEntry) tea.Cmd {
	pkg, ed := m.selectedPkg, m.ed()
	done := menuconfigDone{unit: ed.Name(), pkgName: pkg, input: ed.KConfigInput(pkg)}
	resolve := m.resolveMake()
	cmd, err := menuconfigProcess(entry, m.workDir, resolve)
	if err != nil {
		done.err = err
		return func() tea.Msg { return done }
	}
	edit := &menuconfigEdit{root: m.workDir, entry: entry, resolve: resolve, process: cmd, result: done}
	return tea.Exec(edit, func(err error) tea.Msg { result := edit.result; result.err = err; return result })
}
