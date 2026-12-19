package yaegibase

import (
	"context"
	"io"
	"reflect"
)

type inspectionCmd struct {
	Path    string
	Args    []string
	Env     []string
	Dir     string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	Process *inspectionProcess
}

func (*inspectionCmd) Run() error              { panic(inspectionDenied("os/exec.Cmd.Run")) }
func (*inspectionCmd) Start() error            { panic(inspectionDenied("os/exec.Cmd.Start")) }
func (*inspectionCmd) Wait() error             { panic(inspectionDenied("os/exec.Cmd.Wait")) }
func (*inspectionCmd) Output() ([]byte, error) { panic(inspectionDenied("os/exec.Cmd.Output")) }
func (*inspectionCmd) CombinedOutput() ([]byte, error) {
	panic(inspectionDenied("os/exec.Cmd.CombinedOutput"))
}
func (*inspectionCmd) StdinPipe() (io.WriteCloser, error) {
	panic(inspectionDenied("os/exec.Cmd.StdinPipe"))
}
func (*inspectionCmd) StdoutPipe() (io.ReadCloser, error) {
	panic(inspectionDenied("os/exec.Cmd.StdoutPipe"))
}
func (*inspectionCmd) StderrPipe() (io.ReadCloser, error) {
	panic(inspectionDenied("os/exec.Cmd.StderrPipe"))
}
func (*inspectionCmd) Environ() []string { panic(inspectionDenied("os/exec.Cmd.Environ")) }
func (*inspectionCmd) String() string    { return "exec.Cmd (read-only inspection)" }

func inspectionExecBindings() map[string]reflect.Value {
	return map[string]reflect.Value{
		"Cmd": reflect.ValueOf((*inspectionCmd)(nil)),
		"Command": reflect.ValueOf(func(string, ...string) *inspectionCmd {
			panic(inspectionDenied("os/exec.Command"))
		}),
		"CommandContext": reflect.ValueOf(func(context.Context, string, ...string) *inspectionCmd {
			panic(inspectionDenied("os/exec.CommandContext"))
		}),
	}
}
