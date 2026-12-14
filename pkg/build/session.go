package build

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type targetResult struct {
	done bool
	err  error
}

type sessionTargetKey struct {
	buildKey string
	fullName string
}

type Session struct {
	ctx      context.Context
	mu       sync.Mutex
	results  map[string]targetResult
	running  map[string]chan struct{}
	tools    map[string]*ResolvedTools
	active   string
	outcomes map[string]targetOutcome
	byKey    map[sessionTargetKey]targetOutcome
	stats    *BuildStats
}

type targetOutcome struct {
	FullName  string
	BuildKey  string
	Result    TargetResult
	Placement ArtifactPlacement
}

const (
	TargetStatusBuilt    = "built"
	TargetStatusUpToDate = "up-to-date"
)

type TargetResult struct {
	Unit       string      `json:"unit,omitempty"`
	Package    string      `json:"package"`
	Target     string      `json:"target"`
	Kind       string      `json:"kind"`
	Outputs    []string    `json:"outputs"`
	Status     string      `json:"status"`
	DurationMs int64       `json:"durationMs"`
	Size       *TargetSize `json:"size,omitempty"`
	Reused     bool        `json:"-"`
}

func (s *Session) TargetResults() []TargetResult {
	if s == nil {
		return []TargetResult{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.outcomes))
	for key := range s.outcomes {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	result := make([]TargetResult, 0, len(keys))
	for _, key := range keys {
		target := s.outcomes[key].Result
		target.Outputs = append([]string{}, target.Outputs...)
		if target.Size != nil {
			size := *target.Size
			target.Size = &size
		}
		result = append(result, target)
	}
	return result
}

func (s *Session) TargetPlacements() map[string]ArtifactPlacement {
	out := make(map[string]ArtifactPlacement)
	if s == nil {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, outcome := range s.outcomes {
		if outcome.Placement.Kind == api.TargetVoid {
			if outcome.Placement.NoInstall || (len(outcome.Placement.VoidOutputs) == 0 && len(outcome.Placement.PostLinkOutputs) == 0) {
				continue
			}
		}
		placement := outcome.Placement
		placement.VoidOutputs = append([]string(nil), placement.VoidOutputs...)
		placement.PostLinkOutputs = append([]string(nil), placement.PostLinkOutputs...)
		out[name] = placement
	}
	return out
}

func (s *Session) recordTarget(outcome targetOutcome) {
	if s == nil || outcome.FullName == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.outcomes == nil {
		s.outcomes = make(map[string]targetOutcome)
	}
	if s.byKey == nil {
		s.byKey = make(map[sessionTargetKey]targetOutcome)
	}
	if outcome.BuildKey != "" {
		s.byKey[sessionTargetKey{buildKey: outcome.BuildKey, fullName: outcome.FullName}] = outcome
	}
	if _, exists := s.outcomes[outcome.FullName]; exists {
		return
	}
	s.outcomes[outcome.FullName] = outcome
}

func (s *Session) ResetUnitOutcomes() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomes = make(map[string]targetOutcome)
}

func (s *Session) Stats() *BuildStats {
	if s.stats == nil {
		s.stats = NewBuildStats()
	}
	return s.stats
}

func NewSession(ctx context.Context) *Session {
	if ctx == nil {
		ctx = context.Background()
	}
	return &Session{
		ctx:      ctx,
		results:  make(map[string]targetResult),
		running:  make(map[string]chan struct{}),
		outcomes: make(map[string]targetOutcome),
		byKey:    make(map[sessionTargetKey]targetOutcome),
		stats:    NewBuildStats(),
	}
}

func (s *Session) ResolveTools(tc *toolchain.Toolchain, platform api.Platform) (*ResolvedTools, error) {
	if s.ctx != nil {
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
	}
	platform.OS = platform.OSOrHost()
	env, err := environmentSignature(tc.CommandEnv())
	if err != nil {
		return nil, err
	}
	key, err := digestValue(struct {
		Toolchain *toolchain.Toolchain
		Platform  api.Platform
		Env       string
	}{tc, platform, env})
	if err != nil {
		return nil, err
	}
	if tools := s.tools[key]; tools != nil {
		return tools, nil
	}
	tools, err := resolveTools(s.ctx, tc, platform)
	if err != nil {
		return nil, err
	}
	if s.tools == nil {
		s.tools = make(map[string]*ResolvedTools)
	}
	s.tools[key] = tools
	return tools, nil
}

func (s *Session) ActiveTarget() string {
	return s.active
}

func (s *Session) ExecuteKeyed(buildKey, fullName string, run func() error) error {
	key := sessionTargetKey{buildKey: buildKey, fullName: fullName}
	dedupKey := fullName
	if buildKey != "" {
		dedupKey = buildKey + "\x00" + fullName
	}
	for {
		s.mu.Lock()
		if s.running == nil {
			s.running = make(map[string]chan struct{})
		}
		if ch, ok := s.running[dedupKey]; ok {
			s.mu.Unlock()
			<-ch
			continue
		}
		if res, ok := s.results[dedupKey]; ok && res.done {
			if res.err == nil && s.byKey != nil {
				if prev, found := s.byKey[key]; found {
					reused := prev
					reused.Result.Reused = true
					if s.outcomes == nil {
						s.outcomes = make(map[string]targetOutcome)
					}
					s.outcomes[fullName] = reused
				}
			}
			s.mu.Unlock()
			return res.err
		}
		ch := make(chan struct{})
		s.running[dedupKey] = ch
		s.mu.Unlock()

		var result error
		if err := scriptcall.Run(func() { result = run() }); err != nil {
			result = err
		}
		if s.ctx != nil && s.ctx.Err() != nil {
			result = s.ctx.Err()
		}

		s.mu.Lock()
		s.results[dedupKey] = targetResult{done: true, err: result}
		delete(s.running, dedupKey)
		close(ch)
		s.mu.Unlock()
		return result
	}
}

func (s *Session) targetOutcomeForPlacement(fullName, buildKey string) (ArtifactPlacement, bool) {
	if s == nil {
		return ArtifactPlacement{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	outcome, ok := s.outcomes[fullName]
	if !ok || outcome.BuildKey != buildKey {
		return ArtifactPlacement{}, false
	}
	return outcome.Placement, true
}

func (s *Session) Execute(name string, run func() error) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.active != "" {
		return fmt.Errorf("cannot build target %s while target %s is running", name, s.active)
	}
	if result, ok := s.results[name]; ok {
		if result.done {
			return result.err
		}
		return fmt.Errorf("recursive target build: %s", name)
	}
	s.results[name] = targetResult{}
	s.active = name
	defer func() { s.active = "" }()
	var result error
	if err := scriptcall.Run(func() { result = run() }); err != nil {
		result = err
	}
	if s.ctx.Err() != nil {
		result = s.ctx.Err()
	}
	s.results[name] = targetResult{done: true, err: result}
	return result
}
