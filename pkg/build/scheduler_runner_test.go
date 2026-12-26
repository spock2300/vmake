package build

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spock2300/vmake/pkg/api"
)

func TestRunnerFailureWithMultipleCompileWorkers(t *testing.T) {
	for _, keep := range []bool{false, true} {
		errA := errors.New("err-a")
		errB := errors.New("err-b")
		var startedB atomic.Bool
		s, _ := newTestScheduler(t, makeTargets("p",
			makeTargetWithDeps("a").SetKind(api.TargetVoid).SetBuildFunc(func(*api.ActionContext) error { return errA }),
			makeTargetWithDeps("b").SetKind(api.TargetVoid).SetBuildFunc(func(*api.ActionContext) error {
				startedB.Store(true)
				return errB
			}),
		))
		s.numWorkers = 2
		s.keepGoing = keep
		err := s.BuildAll()
		if !errors.Is(err, errA) || errors.Is(err, errB) != keep || startedB.Load() != keep {
			t.Fatalf("keepGoing=%v, b started=%v, error=%v", keep, startedB.Load(), err)
		}
		if keep && strings.Index(err.Error(), "err-a") > strings.Index(err.Error(), "err-b") {
			t.Fatalf("errors are not in closure order: %v", err)
		}
	}
}
