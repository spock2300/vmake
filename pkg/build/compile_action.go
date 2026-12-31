package build

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spock2300/vmake/internal/fs"
)

// compilePlan is the single derivation of a compile command set. The commands
// are both hashed (by the scheduler's plannedAction) and executed, so the
// signature can never describe a command that is not run.
type compilePlan struct {
	Commands       []commandSpec
	Display        commandSpec
	DepPath        string
	DepFiles       []string
	Intermediate   string
	Outputs        []string
	Asm            bool
	ValidateObject bool
}

func (c *Compiler) planCompile(src, objPath string, opts *CompileOptions, workDir string) (compilePlan, error) {
	return c.planCompileHost(runtime.GOOS, src, objPath, opts, workDir)
}

func (c *Compiler) planCompileHost(hostOS, src, objPath string, opts *CompileOptions, workDir string) (compilePlan, error) {
	sourceArg, err := compileSourceArgFor(hostOS, workDir, src)
	if err != nil {
		return compilePlan{}, err
	}
	commandOpts := *opts
	commandOpts.clang = c.clangCC
	plan := compilePlan{
		DepPath: objPath + ".d",
		Outputs: []string{objPath, objPath + ".d"},
		Asm:     commandOpts.Language == "asm" || commandOpts.Language == "asm-cpp",
	}
	compiler, flags := selectCompilerAndFlags(c.ccPath, c.cxxPath, commandOpts.CFlags, commandOpts.CxxFlags, &commandOpts)
	displayParts, err := compileArgPartsForHost(hostOS, &commandOpts, objPath, sourceArg, flags, "", workDir)
	if err != nil {
		return compilePlan{}, err
	}

	if commandOpts.clang && plan.Asm {
		asmSource := sourceArg
		if commandOpts.Language == "asm-cpp" {
			intermediate := objPath + ".s"
			ppDep := plan.DepPath + ".pp"
			ppDepArg, err := checkedCommandPathFor(hostOS, workDir, ppDep, "-MF")
			if err != nil {
				return compilePlan{}, err
			}
			intermediateArg, err := checkedCommandPathFor(hostOS, workDir, intermediate, "-o")
			if err != nil {
				return compilePlan{}, err
			}
			mtArg, err := checkedCommandPathFor(hostOS, workDir, objPath, "-MT")
			if err != nil {
				return compilePlan{}, err
			}
			ppOpts := commandOpts
			ppOpts.Includes, err = checkedCommandPathsFor(hostOS, workDir, opts.Includes, "-I")
			if err != nil {
				return compilePlan{}, err
			}
			ppFlags, err := checkedCommandFlagsFor(hostOS, workDir, flags)
			if err != nil {
				return compilePlan{}, err
			}
			parts := compileArgParts{
				prefix:  []string{"-E", "-x", "assembler-with-cpp", "-MMD", "-MP", "-MF", ppDepArg, "-MT", mtArg, "-o", intermediateArg},
				options: appendCompileOptions(nil, &ppOpts, ppFlags),
				suffix:  []string{sourceArg},
			}
			ppCmd, err := compileCommandForHost(hostOS, c.ccPath, parts, workDir, opts.rspDir)
			if err != nil {
				return compilePlan{}, err
			}
			plan.Commands = append(plan.Commands, ppCmd)
			plan.DepFiles = []string{ppDep}
			plan.Intermediate = intermediate
			asmSource = intermediateArg
		}

		asmOpts := commandOpts
		asmOpts.Language = "asm"
		asmDep := ""
		if c.targetOS != "darwin" {
			asmDep = plan.DepPath + ".as"
			plan.DepFiles = append(plan.DepFiles, asmDep)
		}
		asmParts, err := compileArgPartsForHost(hostOS, &asmOpts, objPath, asmSource, flags, asmDep, workDir)
		if err != nil {
			return compilePlan{}, err
		}
		asmCmd, err := compileCommandForHost(hostOS, c.ccPath, asmParts, workDir, opts.rspDir)
		if err != nil {
			return compilePlan{}, err
		}
		plan.Commands = append(plan.Commands, asmCmd)
		plan.ValidateObject = true

		plan.Display = commandSpec{Program: compiler, Args: displayParts.args()}
		return plan, nil
	}

	parts, err := compileArgPartsForHost(hostOS, &commandOpts, objPath, sourceArg, flags, plan.DepPath, workDir)
	if err != nil {
		return compilePlan{}, err
	}
	cmd, err := compileCommandForHost(hostOS, compiler, parts, workDir, opts.rspDir)
	if err != nil {
		return compilePlan{}, err
	}
	plan.Commands = []commandSpec{cmd}
	plan.Display = commandSpec{Program: compiler, Args: displayParts.args()}

	if plan.Asm {
		plan.DepFiles = []string{plan.DepPath}
		if commandOpts.Language == "asm-cpp" {
			plan.DepFiles = append(plan.DepFiles, plan.DepPath+".as")
			plan.Intermediate = strings.TrimSuffix(objPath, filepath.Ext(objPath)) + ".s"
		}
	}
	return plan, nil
}

func (c *Compiler) executeCompilePlan(ctx context.Context, plan compilePlan, src, objPath, workDir string) (deps []string, err error) {
	if err := fs.EnsureDir(filepath.Dir(resolveWorkPath(workDir, objPath))); err != nil {
		return nil, err
	}
	depPath := plan.DepPath
	defer func() {
		cleanupErr := removeCompileFiles(workDir, depPath+".as", depPath+".pp")
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, removeCompileFiles(workDir, objPath, depPath, plan.Intermediate))
		}
		err = errors.Join(err, cleanupErr)
	}()

	for _, command := range plan.Commands {
		if err := ensureResponseFile(ctx, command.response); err != nil {
			return nil, err
		}
		if _, runErr := c.run(command.Program, workDir, command.Args...); runErr != nil {
			return nil, runErr
		}
	}

	if plan.ValidateObject {
		if err := validateAssemblyObject(resolveWorkPath(workDir, objPath), c.targetOS); err != nil {
			return nil, fmt.Errorf("Clang external assembler output: %w; check the toolchain --target and -B flags", err)
		}
	}
	if plan.Asm {
		return mergeAssemblyDeps(src, objPath, plan.DepPath, workDir, plan.Intermediate, plan.DepFiles...)
	}
	deps, err = ParseDepFile(resolveWorkPath(workDir, plan.DepPath))
	if err != nil {
		return nil, fmt.Errorf("failed to parse dep file: %w", err)
	}
	return deps, nil
}

func compileArgPartsForHost(hostOS string, opts *CompileOptions, objPath, sourceArg string, flags []string, depPath, dir string) (compileArgParts, error) {
	commandOpts := *opts
	var err error
	commandOpts.Includes, err = checkedCommandPathsFor(hostOS, dir, opts.Includes, "-I")
	if err != nil {
		return compileArgParts{}, err
	}
	checkedFlags, err := checkedCommandFlagsFor(hostOS, dir, flags)
	if err != nil {
		return compileArgParts{}, err
	}
	objArg, err := checkedCommandPathFor(hostOS, dir, objPath, "-o")
	if err != nil {
		return compileArgParts{}, err
	}
	depArg := ""
	asmDepArg := ""
	if depPath != "" {
		depName := "-MF"
		if commandOpts.Language == "asm" {
			depName = "--MD"
		}
		depArg, err = checkedCommandPathFor(hostOS, dir, depPath, depName)
		if err != nil {
			return compileArgParts{}, err
		}
		if commandOpts.Language == "asm-cpp" {
			asmDepArg, err = checkedCommandPathFor(hostOS, dir, depPath+".as", "--MD")
			if err != nil {
				return compileArgParts{}, err
			}
		}
	}
	return buildCompileArgPartsResolved(&commandOpts, objArg, sourceArg, checkedFlags, depArg, asmDepArg), nil
}

func compileCommandForHost(hostOS, program string, parts compileArgParts, workDir, rspDir string) (commandSpec, error) {
	spec := commandSpec{Program: program, Args: parts.args()}
	dir := responseFileDir(hostOS, rspDir)
	if dir == "" {
		return spec, nil
	}
	if len(parts.options) > 0 {
		file := responseFileFor(dir, parts.options)
		rspArg, err := responseFileArg(hostOS, workDir, file)
		if err != nil {
			return commandSpec{}, err
		}
		spec.Args = append(append(append([]string{}, parts.prefix...), rspArg), parts.suffix...)
		spec.response = file
	}
	if commandLineUnits(program, spec.Args) > safeInlineCommandUnits {
		file := responseFileFor(dir, parts.args())
		rspArg, err := responseFileArg(hostOS, workDir, file)
		if err != nil {
			return commandSpec{}, err
		}
		spec.Args = []string{rspArg}
		spec.response = file
	}
	return spec, nil
}
