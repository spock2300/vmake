package kconfig

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/internal/fs"
	"github.com/spock2300/vmake/pkg/api"
)

type editBackup struct {
	Project, Path, Target, Link string
	Exists                      bool
	Mode                        os.FileMode
	Modified                    time.Time
	Original                    []byte
	Digest                      string
}

func editRecord(root string) string { return filepath.Join(root, ".vmake", "_kconfig", "edit.json") }

func CheckRecovery(root string) error {
	if root == "" {
		return nil
	}
	name := editRecord(root)
	if _, err := os.Lstat(name); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	return fmt.Errorf("unfinished Kconfig edit: %s; stop the editor, compare the declared file with the backup, restore manually if needed, then move the record aside", name)
}

func readOriginal(root, path string) (editBackup, error) {
	b := editBackup{Project: root, Path: path}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return b, err
	}
	b.Target = filepath.Join(dir, filepath.Base(path))
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		b.Link, err = os.Readlink(path)
		if err != nil {
			return b, err
		}
		b.Target, err = filepath.EvalSymlinks(path)
		if err != nil {
			return b, err
		}
		info, err = os.Stat(b.Target)
		if err != nil {
			return b, err
		}
	}
	if !info.Mode().IsRegular() {
		return b, fmt.Errorf("not a regular Kconfig file: %s", path)
	}
	b.Exists, b.Mode, b.Modified = true, info.Mode().Perm(), info.ModTime()
	b.Original, err = os.ReadFile(b.Target)
	b.Digest = fmt.Sprintf("%x", sha256.Sum256(b.Original))
	return b, err
}

func (b editBackup) save() ([]byte, error) {
	name := editRecord(b.Project)
	dir := filepath.Dir(name)
	for _, d := range []string{filepath.Dir(dir), dir} {
		if err := os.Mkdir(d, 0700); err != nil && !os.IsExist(err) {
			return nil, err
		}
		if st, err := os.Lstat(d); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("unsafe recovery directory %s", d)
		}
	}
	data, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return nil, err
	}
	return data, nil
}

func (b editBackup) verifyTarget() error {
	dir, err := filepath.EvalSymlinks(filepath.Dir(b.Path))
	if err != nil {
		return err
	}
	st, err := os.Lstat(b.Path)
	if b.Link != "" {
		link, linkErr := os.Readlink(b.Path)
		target, targetErr := filepath.EvalSymlinks(b.Path)
		if linkErr != nil || targetErr != nil || link != b.Link || target != b.Target {
			return fmt.Errorf("Kconfig symlink changed: %s", b.Path)
		}
	} else if filepath.Join(dir, filepath.Base(b.Path)) != b.Target || err == nil && !st.Mode().IsRegular() {
		return fmt.Errorf("Kconfig path replaced: %s", b.Path)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

type editResult struct {
	info os.FileInfo
	data []byte
}

func (b editBackup) capture() (editResult, error) {
	if err := b.verifyTarget(); err != nil {
		return editResult{}, err
	}
	info, err := os.Lstat(b.Target)
	if os.IsNotExist(err) {
		return editResult{}, nil
	}
	if err != nil {
		return editResult{}, err
	}
	if !info.Mode().IsRegular() {
		return editResult{}, fmt.Errorf("not a regular file: %s", b.Target)
	}
	data, err := os.ReadFile(b.Target)
	return editResult{info, data}, err
}

func (b editBackup) checkResult(expected editResult) error {
	now, err := b.capture()
	if err != nil {
		return err
	}
	if now.info == nil && expected.info == nil {
		return nil
	}
	if now.info == nil || expected.info == nil || !os.SameFile(now.info, expected.info) || now.info.Mode() != expected.info.Mode() || !now.info.ModTime().Equal(expected.info.ModTime()) || !bytes.Equal(now.data, expected.data) {
		return fmt.Errorf("Kconfig changed after capture: %s", b.Path)
	}
	return nil
}

func (b editBackup) restore(record []byte, expected editResult) error {
	name := editRecord(b.Project)
	if disk, err := os.ReadFile(name); err != nil || !bytes.Equal(disk, record) {
		return fmt.Errorf("recovery record changed: %s", name)
	}
	if err := b.checkResult(expected); err != nil {
		return err
	}
	if !b.Exists {
		if err := os.Remove(b.Target); err != nil && !os.IsNotExist(err) {
			return err
		}
	} else {
		if expected.info == nil || !bytes.Equal(expected.data, b.Original) {
			f, err := os.CreateTemp(filepath.Dir(b.Target), ".vmake-restore-*")
			if err != nil {
				return err
			}
			defer os.Remove(f.Name())
			if _, err = f.Write(b.Original); err == nil {
				err = f.Chmod(b.Mode)
			}
			if closeErr := f.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
			if err := b.checkResult(expected); err != nil {
				return err
			}
			if err := fs.RenameRetry(f.Name(), b.Target); err != nil {
				return err
			}
		} else if err := os.Chmod(b.Target, b.Mode); err != nil {
			return err
		}
		if err := os.Chtimes(b.Target, b.Modified, b.Modified); err != nil {
			return err
		}
	}
	return os.Remove(name)
}

func Edit(root, path string, run func() error) (text string, err error) {
	if !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return "", fmt.Errorf("Kconfig edit requires absolute project and file paths")
	}
	if err := CheckRecovery(root); err != nil {
		return "", err
	}
	b, err := readOriginal(root, path)
	if err != nil {
		return "", err
	}
	record, err := b.save()
	if err != nil {
		return "", err
	}
	defer func() {
		result, restoreErr := b.capture()
		if restoreErr == nil {
			restoreErr = b.restore(record, result)
		}
		if restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("restore %s: %w; inspect recovery record %s", path, restoreErr, editRecord(root)))
			return
		}
		if err != nil {
			return
		}
		if len(result.data) == 0 {
			err = fmt.Errorf("menuconfig produced no nonempty file at %s (check KCONFIG_CONFIG)", path)
			return
		}
		text = string(result.data)
	}()
	return "", run()
}

type MakeResolver func() (string, error)

type StageInput struct {
	Preset      string
	Text        string
	ForcePreset bool
}

func EditConfigPath(entry *api.KConfigEntry, dir string) (string, error) {
	path, err := ResolveConfigPath(entry, dir)
	if err == nil && path != "" {
		return path, nil
	}
	if err != nil {
		return "", fmt.Errorf("invalid Kconfig config path: %w", err)
	}
	if cfgPath := api.BindKConfigSpec(entry).ConfigPath; entry != nil && cfgPath != "" {
		return "", fmt.Errorf("invalid Kconfig config path %q", cfgPath)
	}
	return "", fmt.Errorf("Kconfig source directory is empty; cannot locate config path")
}

func MenuconfigCommand(entry *api.KConfigEntry, workDir string, resolve MakeResolver) (*exec.Cmd, error) {
	spec := api.BindKConfigSpec(entry)
	dir := ""
	if entry != nil {
		dir = spec.SrcDir
	}
	if dir == "" {
		dir = workDir
	}
	configPath, err := EditConfigPath(entry, dir)
	if err != nil {
		return nil, err
	}
	var program string
	var args []string
	if entry != nil {
		program, args = spec.MenuconfigCmd, spec.MenuconfigArgs
	}
	if program == "" {
		if resolve == nil {
			return nil, fmt.Errorf("menuconfig: make resolver is not configured")
		}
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

func StageEdit(entry *api.KConfigEntry, dir string, input StageInput, resolve MakeResolver) error {
	path, err := EditConfigPath(entry, dir)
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
	_, err = GeneratePreset(PresetRequest{
		Entry:          entry,
		SelectedPreset: input.Preset,
		SourceDir:      dir,
		ConfigPath:     path,
		SkipExisting:   !input.ForcePreset,
		RunMake: func(dir string, env map[string]string, args ...string) error {
			if resolve == nil {
				return fmt.Errorf("generate preset %s: make resolver is not configured", strings.Join(args, " "))
			}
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

func GenerateProtectedPreset(root string, entry *api.KConfigEntry, workDir string, input StageInput, resolve MakeResolver) (string, error) {
	dir := ""
	if entry != nil {
		dir = api.BindKConfigSpec(entry).SrcDir
	}
	if dir == "" {
		dir = workDir
	}
	path, err := EditConfigPath(entry, dir)
	if err != nil {
		return "", err
	}
	return Edit(root, path, func() error {
		return StageEdit(entry, dir, input, resolve)
	})
}

type ExternalEditor struct {
	root    string
	entry   *api.KConfigEntry
	input   StageInput
	resolve MakeResolver
	process *exec.Cmd
	text    string
}

func NewExternalEditor(root string, entry *api.KConfigEntry, workDir string, input StageInput, resolve MakeResolver) (*ExternalEditor, error) {
	cmd, err := MenuconfigCommand(entry, workDir, resolve)
	if err != nil {
		return nil, err
	}
	return &ExternalEditor{
		root:    root,
		entry:   entry,
		input:   input,
		resolve: resolve,
		process: cmd,
	}, nil
}

func NewExternalEditorWithProcess(root string, entry *api.KConfigEntry, process *exec.Cmd, input StageInput, resolve MakeResolver) *ExternalEditor {
	return &ExternalEditor{
		root:    root,
		entry:   entry,
		input:   input,
		resolve: resolve,
		process: process,
	}
}

func (e *ExternalEditor) SetStdin(in io.Reader) {
	e.process.Stdin = in
}

func (e *ExternalEditor) SetStdout(out io.Writer) {
	e.process.Stdout = out
}

func (e *ExternalEditor) SetStderr(out io.Writer) {
	e.process.Stderr = out
}

func (e *ExternalEditor) Text() string {
	return e.text
}

func (e *ExternalEditor) Run() error {
	cmd := e.process
	path, err := EditConfigPath(e.entry, cmd.Dir)
	if err != nil {
		return err
	}
	var before []byte
	text, err := Edit(e.root, path, func() error {
		if err := StageEdit(e.entry, cmd.Dir, e.input, e.resolve); err != nil {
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
		e.text = text
	}
	return err
}
