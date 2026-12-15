package yaegibase

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"reflect"
)

type inspectionCmd exec.Cmd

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

type inspectionClient http.Client

func (*inspectionClient) Do(*http.Request) (*http.Response, error) {
	panic(inspectionDenied("net/http.Client.Do"))
}
func (*inspectionClient) Get(string) (*http.Response, error) {
	panic(inspectionDenied("net/http.Client.Get"))
}
func (*inspectionClient) Head(string) (*http.Response, error) {
	panic(inspectionDenied("net/http.Client.Head"))
}
func (*inspectionClient) Post(string, string, io.Reader) (*http.Response, error) {
	panic(inspectionDenied("net/http.Client.Post"))
}
func (*inspectionClient) PostForm(string, url.Values) (*http.Response, error) {
	panic(inspectionDenied("net/http.Client.PostForm"))
}
func (*inspectionClient) CloseIdleConnections() {
	panic(inspectionDenied("net/http.Client.CloseIdleConnections"))
}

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
