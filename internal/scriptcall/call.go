package scriptcall

import (
	"errors"
	"fmt"
	"reflect"
)

var ErrReadOnlyInspection = errors.New("read-only inspection")

func ReadOnlyDenied(name string) error {
	return fmt.Errorf("%s is unavailable during %w", name, ErrReadOnlyInspection)
}

func DenyReadOnlyFunc(fn reflect.Value, name string) reflect.Value {
	return reflect.MakeFunc(fn.Type(), func([]reflect.Value) []reflect.Value {
		panic(ReadOnlyDenied(name))
	})
}

type exitSignal interface {
	VmakeExitCode() int
}

func Recover(err *error) {
	value := recover()
	if value == nil {
		return
	}
	if _, ok := value.(exitSignal); ok {
		panic(value)
	}
	if recovered, ok := value.(error); ok && !isNilError(recovered) {
		*err = recovered
	} else {
		*err = fmt.Errorf("script panic: %v", value)
	}
}

func isNilError(err error) bool {
	value := reflect.ValueOf(err)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Ptr, reflect.Slice:
		return value.IsNil()
	}
	return false
}

func Run(fn func()) (err error) {
	defer Recover(&err)
	fn()
	return nil
}
