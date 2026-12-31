package build

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	iexec "github.com/spock2300/vmake/internal/exec"
	"github.com/spock2300/vmake/pkg/api"
	vlog "github.com/spock2300/vmake/pkg/log"
)

func (s *Scheduler) postLinkCommands(prof *toolProfile, target *api.Target, workDir, outputPath string) ([]commandSpec, error) {
	steps := api.BindTargetPostLinkSteps(target)
	commands := make([]commandSpec, 0, len(steps))
	for _, step := range steps {
		tool := resolvePostLinkTool(prof, step.Tool)
		if tool == "" {
			return nil, fmt.Errorf("post-link tool not found: %s", step.Tool)
		}
		args, err := expandPostLinkArgsHost(runtime.GOOS, step.Args, workDir, outputPath)
		if err != nil {
			return nil, err
		}
		commands = append(commands, commandSpec{Program: tool, Args: args})
	}
	return commands, nil
}

func (s *Scheduler) postLink(resolved *ResolvedTarget) error {
	workDir := s.pkgInfo(resolved.Node.PkgName).RecipeDir
	prof := s.profileFor(resolved.Node.PkgName)
	commands, err := s.postLinkCommands(prof, resolved.Node.Target, workDir, resolved.OutputPath)
	if err != nil {
		return err
	}
	return s.runPostLinkCommands(s.ctx, prof, commands, resolved)
}

func (s *Scheduler) runPostLinkCommands(ctx context.Context, prof *toolProfile, commands []commandSpec, resolved *ResolvedTarget) error {
	workDir := s.pkgInfo(resolved.Node.PkgName).RecipeDir
	for _, command := range commands {
		vlog.Info("  %s %s", filepath.Base(command.Program), strings.Join(command.Args, " "))
		out, err := iexec.RunWithOptions(command.Program, command.Args, iexec.RunOptions{Dir: workDir, Env: prof.toolchainEnv(), Context: ctx, CaptureStderr: true})
		if err != nil {
			return err
		}
		if isSizeTool(command.Program) {
			if size := parseBerkeleySize(string(out)); size != nil {
				s.stats.RecordTargetSize(resolved.Node.FullName, size)
			}
		}
	}
	return nil
}

func isSizeTool(program string) bool {
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(program)), ".exe")
	return base == "size" || strings.HasSuffix(base, "-size")
}

func parseBerkeleySize(output string) *TargetSize {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		text, err1 := strconv.ParseInt(fields[0], 10, 64)
		data, err2 := strconv.ParseInt(fields[1], 10, 64)
		bss, err3 := strconv.ParseInt(fields[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		total := text + data + bss
		if len(fields) >= 4 {
			if dec, err := strconv.ParseInt(fields[3], 10, 64); err == nil {
				total = dec
			}
		}
		return &TargetSize{
			Text:  text,
			Data:  data,
			Bss:   bss,
			Total: total,
		}
	}
	return nil
}

func resolvePostLinkTool(prof *toolProfile, name string) string {
	if prof == nil || prof.resolvedTools == nil {
		return ""
	}
	switch name {
	case "objcopy":
		return prof.resolvedTools.OBJCOPY
	case "size":
		return prof.resolvedTools.SIZE
	case "objdump":
		return prof.resolvedTools.OBJDUMP
	case "nm":
		return prof.resolvedTools.NM
	case "strip":
		return prof.resolvedTools.STRIP
	}
	return ""
}
