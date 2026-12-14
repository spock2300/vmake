package buildruntime

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

type Gate struct {
	capacity int
	slots    chan struct{}
	active   atomic.Int64
}

func NewGate(capacity int) *Gate {
	if capacity < 1 {
		capacity = 1
	}
	return &Gate{capacity: capacity, slots: make(chan struct{}, capacity)}
}

func (g *Gate) Capacity() int {
	if g == nil {
		return 0
	}
	return g.capacity
}

func (g *Gate) SetActive(n int) {
	if g == nil {
		return
	}
	if n < 0 {
		n = 0
	}
	g.active.Store(int64(n))
}

func (g *Gate) AddActive(delta int) {
	if g == nil {
		return
	}
	value := g.active.Add(int64(delta))
	if value < 0 {
		g.active.Store(0)
	}
}

func (g *Gate) Reserve(ctx context.Context, slots int) (func(), error) {
	if g == nil || slots <= 0 {
		return func() {}, nil
	}
	if slots > g.capacity {
		slots = g.capacity
	}
	if ctx == nil {
		ctx = context.Background()
	}
	acquired := 0
	for acquired < slots {
		select {
		case g.slots <- struct{}{}:
			acquired++
		case <-ctx.Done():
			for i := 0; i < acquired; i++ {
				<-g.slots
			}
			return nil, ctx.Err()
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for i := 0; i < acquired; i++ {
				<-g.slots
			}
		})
	}, nil
}

func (g *Gate) ReserveHelper(ctx context.Context) (int, func(), error) {
	if g == nil {
		return 0, func() {}, nil
	}
	active := int(g.active.Load())
	if active < 1 {
		active = 1
	}
	jobs := g.capacity / active
	if jobs < 1 {
		jobs = 1
	}
	if jobs > g.capacity {
		jobs = g.capacity
	}
	release, err := g.Reserve(ctx, jobs)
	return jobs, release, err
}

type Budget struct {
	Jobs int
	Gate *Gate
}

func NewBudget(jobs int) *Budget {
	if jobs <= 0 {
		jobs = runtime.NumCPU()
	}
	if jobs < 1 {
		jobs = 1
	}
	return &Budget{Jobs: jobs, Gate: NewGate(jobs)}
}

func (b Budget) jobs() int {
	if b.Jobs <= 0 {
		if n := runtime.NumCPU(); n > 0 {
			return n
		}
		return 1
	}
	return b.Jobs
}

func (b Budget) Reserve(ctx context.Context, slots int) (func(), error) {
	if b.Gate == nil {
		return func() {}, nil
	}
	return b.Gate.Reserve(ctx, slots)
}

func (b Budget) ReserveHelper(ctx context.Context) (Budget, func(), error) {
	if b.Gate == nil {
		return b, func() {}, nil
	}
	jobs, release, err := b.Gate.ReserveHelper(ctx)
	if err != nil {
		return b, nil, err
	}
	b.Jobs = jobs
	return b, release, nil
}

func (b Budget) MakeArgs(args []string, env map[string]string) ([]string, error) {
	if b.Jobs < 1 {
		return nil, fmt.Errorf("build jobs budget must be positive, got %d", b.Jobs)
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "-j" || arg == "--jobs" || (strings.HasPrefix(arg, "-j") && !strings.HasPrefix(arg, "--")) || strings.HasPrefix(arg, "--jobs=") {
			return append([]string(nil), args...), nil
		}
	}
	for _, key := range []string{"MAKEFLAGS", "GNUMAKEFLAGS", "MFLAGS"} {
		if v := env[key]; strings.Contains(v, "-j") || strings.Contains(v, "--jobs") {
			return append([]string(nil), args...), nil
		}
	}
	return append([]string{fmt.Sprintf("-j%d", b.jobs())}, args...), nil
}

func (b Budget) CMakeBuildArgs(args []string, env map[string]string) ([]string, error) {
	if b.Jobs < 1 {
		return nil, fmt.Errorf("build jobs budget must be positive, got %d", b.Jobs)
	}
	split := len(args)
	for i, arg := range args {
		if arg == "--" {
			split = i
			break
		}
		if arg == "--parallel" || arg == "-j" || (strings.HasPrefix(arg, "-j") && !strings.HasPrefix(arg, "--")) || strings.HasPrefix(arg, "--parallel=") {
			return append([]string(nil), args...), nil
		}
	}
	if strings.TrimSpace(env["CMAKE_BUILD_PARALLEL_LEVEL"]) != "" {
		return append([]string(nil), args...), nil
	}
	result := make([]string, 0, len(args)+2)
	result = append(result, args[:split]...)
	result = append(result, "--parallel", strconv.Itoa(b.jobs()))
	result = append(result, args[split:]...)
	return result, nil
}

func (b Budget) CMakeInstallArgs(args []string, env map[string]string) ([]string, error) {
	if b.Jobs < 1 {
		return nil, fmt.Errorf("build jobs budget must be positive, got %d", b.Jobs)
	}
	return append([]string(nil), args...), nil
}
