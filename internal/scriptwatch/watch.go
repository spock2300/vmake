package scriptwatch

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const interruptGrace = 2 * time.Second

type Failure struct {
	Code        int
	Timeout     time.Duration
	RecoveryErr error
}

func (e *Failure) Error() string {
	if e.Timeout != 0 {
		return fmt.Sprintf("script timed out after %s", e.Timeout)
	}
	return "interrupted during script execution"
}

// HardExit is the process-level escape used after a watchdog finalizes state.
func HardExit(code int) {
	os.Exit(code)
}

func (e *Failure) Unwrap() error {
	if e.Timeout != 0 {
		return context.DeadlineExceeded
	}
	return context.Canceled
}

type watch struct {
	ctx       context.Context
	cancel    context.CancelFunc
	limit     func() time.Duration
	abort     func(*Failure)
	rollback  func() error
	mu        sync.Mutex
	active    int
	interrupt int
	grace     *time.Timer
}

var current atomic.Pointer[watch]

func Start(limit func() time.Duration, abort func(*Failure)) func() {
	ctx, cancel := context.WithCancel(context.Background())
	w := &watch{ctx: ctx, cancel: cancel, limit: limit, abort: abort}
	if !current.CompareAndSwap(nil, w) {
		panic("script watchdog already active")
	}
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		current.CompareAndSwap(w, nil)
		if w.grace != nil {
			w.grace.Stop()
		}
		cancel()
	}
}

func Context() context.Context {
	if w := current.Load(); w != nil {
		return w.ctx
	}
	return context.Background()
}

func OnAbort(rollback func() error) func() {
	w := current.Load()
	if w == nil {
		return func() {}
	}
	w.mu.Lock()
	previous := w.rollback
	w.rollback = rollback
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		w.rollback = previous
		w.mu.Unlock()
	}
}

func (w *watch) terminate(failure *Failure) {
	rollback := w.rollback
	if rollback != nil {
		done := make(chan error, 1)
		go func() { done <- rollback() }()
		select {
		case failure.RecoveryErr = <-done:
		case <-time.After(500 * time.Millisecond):
			failure.RecoveryErr = context.DeadlineExceeded
		}
	}
	w.abort(failure)
}

func Interrupt(code int) {
	w := current.Load()
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.interrupt != 0 {
		return
	}
	w.interrupt = code
	w.cancel()
	w.grace = time.AfterFunc(interruptGrace, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.grace = nil
		if current.Load() == w && w.active != 0 {
			w.terminate(&Failure{Code: code})
		}
	})
}

func Enter() func() {
	w := current.Load()
	if w == nil {
		return func() {}
	}
	w.mu.Lock()
	if w.interrupt != 0 && w.grace == nil {
		w.terminate(&Failure{Code: w.interrupt})
	}
	w.active++
	w.mu.Unlock()
	timeout := w.limit()
	var timer *time.Timer
	var returned, stopped chan struct{}
	if timeout > 0 {
		returned, stopped = make(chan struct{}), make(chan struct{})
		timer = time.AfterFunc(timeout, func() {
			defer close(stopped)
			w.mu.Lock()
			defer w.mu.Unlock()
			if current.Load() != w || w.interrupt != 0 {
				return
			}
			w.cancel()
			select {
			case <-returned:
			case <-time.After(100 * time.Millisecond):
			}
			w.terminate(&Failure{Code: 1, Timeout: timeout})
		})
	}
	return func() {
		if timer != nil && !timer.Stop() {
			close(returned)
			<-stopped
		}
		w.mu.Lock()
		w.active--
		w.mu.Unlock()
	}
}

func Run(fn func()) {
	defer Enter()()
	fn()
}
