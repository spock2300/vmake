package scriptwatch_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/spock2300/vmake/internal/scriptwatch"
)

func TestDeadlinesArePerCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var failure *scriptwatch.Failure
		limit := time.Second
		defer scriptwatch.Start(func() time.Duration { return limit }, func(err *scriptwatch.Failure) { failure = err })()
		for range 3 {
			scriptwatch.Run(func() { <-time.After(800 * time.Millisecond) })
		}
		func() {
			defer func() { _ = recover() }()
			scriptwatch.Run(func() { panic("script panic") })
		}()
		limit = 0
		scriptwatch.Run(func() { <-time.After(time.Hour) })
		synctest.Wait()
		if failure != nil || scriptwatch.Context().Err() != nil {
			t.Fatal("a completed callback or disabled deadline cancelled another callback")
		}
		limit = time.Second
		scriptwatch.Run(func() { <-scriptwatch.Context().Done() })
		if !errors.Is(failure, context.DeadlineExceeded) || failure.Code != 1 {
			t.Fatalf("timeout failure: %v", failure)
		}
	})
}

func TestInterruptTakesPrecedenceAndDisarmsOnReturn(t *testing.T) {
	for _, blocked := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			var failure *scriptwatch.Failure
			defer scriptwatch.Start(func() time.Duration { return time.Second }, func(err *scriptwatch.Failure) { failure = err })()
			scriptwatch.Run(func() {
				scriptwatch.Interrupt(143)
				if scriptwatch.Context().Err() == nil {
					t.Fatal("command was not cancelled first")
				}
				if blocked {
					<-time.After(3 * time.Second)
				}
			})
			<-time.After(3 * time.Second)
			synctest.Wait()
			if blocked && (failure == nil || !errors.Is(failure, context.Canceled) || failure.Code != 143) {
				t.Fatalf("interrupt: %v", failure)
			}
			if !blocked && failure != nil {
				t.Fatalf("cooperative cancellation should unwind normally: %v", failure)
			}
		})
	}
}
