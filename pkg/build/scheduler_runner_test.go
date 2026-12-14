package build

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spock2300/vmake/pkg/api"
)

func TestRunnerAggregatesErrorsInClosureOrder(t *testing.T) {
	errA := errors.New("err-a")
	errB := errors.New("err-b")
	bDone := make(chan struct{})
	targets := makeTargets("p",
		makeTargetWithDeps("a").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error {
			<-bDone
			time.Sleep(30 * time.Millisecond)
			return errA
		}),
		makeTargetWithDeps("b").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error {
			close(bDone)
			return errB
		}),
	)
	s, _ := newTestScheduler(t, targets)
	s.numWorkers = 2
	err := s.BuildAll()
	if err == nil || !errors.Is(err, errA) || !errors.Is(err, errB) {
		t.Fatalf("BuildAll error = %v", err)
	}
	text := err.Error()
	if strings.Index(text, "err-a") > strings.Index(text, "err-b") {
		t.Fatalf("errors are not in closure order: %q", text)
	}
}

func TestRunnerStopsLaunchingButLetsInflightFinish(t *testing.T) {
	bStarted := make(chan struct{})
	releaseB := make(chan struct{})
	var mu sync.Mutex
	var ran []string
	rec := func(name string, fn func()) func(*api.Package) error {
		return func(*api.Package) error {
			mu.Lock()
			ran = append(ran, name)
			mu.Unlock()
			fn()
			return nil
		}
	}
	targets := makeTargets("p",
		makeTargetWithDeps("a").SetKind(api.TargetVoid).SetBuildFunc(func(*api.Package) error {
			<-bStarted
			time.Sleep(20 * time.Millisecond)
			return errors.New("fail a")
		}),
		makeTargetWithDeps("b").SetKind(api.TargetVoid).SetBuildFunc(rec("b", func() {
			close(bStarted)
			<-releaseB
		})),
		makeTargetWithDeps("c").SetKind(api.TargetVoid).SetBuildFunc(rec("c", func() {})),
	)
	s, _ := newTestScheduler(t, targets)
	s.numWorkers = 2
	done := make(chan error, 1)
	go func() { done <- s.BuildAll() }()
	<-bStarted
	time.Sleep(60 * time.Millisecond)
	close(releaseB)
	err := <-done
	if err == nil || !strings.Contains(err.Error(), "fail a") {
		t.Fatalf("BuildAll error = %v", err)
	}
	mu.Lock()
	got := append([]string(nil), ran...)
	mu.Unlock()
	if !slices.Contains(got, "b") || slices.Contains(got, "c") {
		t.Fatalf("ran %v, want b finished and c not launched", got)
	}
}
