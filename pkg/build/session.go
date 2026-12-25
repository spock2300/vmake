package build

import (
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/spock2300/vmake/internal/scriptcall"
	"github.com/spock2300/vmake/pkg/api"
	"github.com/spock2300/vmake/pkg/toolchain"
)

type sessionTargetKey struct {
	buildKey string
	fullName string
}

type Session struct {
	ctx       context.Context
	mu        sync.Mutex
	toolsMu   sync.Mutex
	execution sync.Mutex
	results   map[sessionTargetKey]error
	tools     map[string]*ResolvedTools
	outcomes  map[string]targetOutcome
	byKey     map[sessionTargetKey]targetOutcome
	stats     *BuildStats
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
	TargetStatusSkipped  = "skipped"
)

type TargetResult struct {
	Unit       string      `json:"unit,omitempty"`
	Package    string      `json:"package"`
	Target     string      `json:"target"`
	Kind       string      `json:"kind"`
	Outputs    []string    `json:"outputs"`
	Status     string      `json:"status"`
	SkipReason string      `json:"skipReason,omitempty"`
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
	keys := slices.Sorted(maps.Keys(s.outcomes))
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
	s.mu.Lock()
	defer s.mu.Unlock()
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
		results:  make(map[sessionTargetKey]error),
		outcomes: make(map[string]targetOutcome),
		byKey:    make(map[sessionTargetKey]targetOutcome),
		stats:    NewBuildStats(),
	}
}

func (s *Session) ResolveTools(tc *toolchain.Toolchain, platform api.Platform) (*ResolvedTools, error) {
	s.toolsMu.Lock()
	defer s.toolsMu.Unlock()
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

func (s *Session) ExecuteKeyed(buildKey, fullName string, run func() error) error {
	s.execution.Lock()
	defer s.execution.Unlock()
	key := sessionTargetKey{buildKey: buildKey, fullName: fullName}
	if err, done := s.results[key]; done {
		s.mu.Lock()
		if prev, found := s.byKey[key]; found && err == nil {
			prev.Result.Reused = true
			s.outcomes[fullName] = prev
		}
		s.mu.Unlock()
		return err
	}
	var result error
	if err := scriptcall.Run(func() { result = run() }); err != nil {
		result = err
	}
	if s.ctx != nil && s.ctx.Err() != nil {
		result = s.ctx.Err()
	}
	s.results[key] = result
	return result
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
