package pipeline

import (
	"errors"
	"strings"

	"github.com/spock2300/vmake/internal/issue"
	"github.com/spock2300/vmake/internal/pkgvis"
	"github.com/spock2300/vmake/internal/yaegibase"
	"github.com/spock2300/vmake/pkg/build"
	"github.com/spock2300/vmake/pkg/resolver"
)

type FailureKind string

const (
	FailureUsage       FailureKind = "usage"
	FailureResolve     FailureKind = "resolve"
	FailureDeclaration FailureKind = "declaration"
	FailureInternal    FailureKind = "internal"
)

// InspectionFailure carries the category, subject and stage of an inspection
// error so every command renders the same classification instead of re-deriving
// it from wrapped error types.
type InspectionFailure struct {
	Kind    FailureKind
	Subject string
	Stage   string
	Cause   error
}

func (f *InspectionFailure) Error() string {
	if f == nil || f.Cause == nil {
		return "inspection failed"
	}
	if f.Subject == "" {
		return f.Cause.Error()
	}
	return f.Subject + ": " + f.Cause.Error()
}

func (f *InspectionFailure) Unwrap() error { return f.Cause }

// Classify reports the category of an inspection error. Command-local flag
// parse errors are not visible here; callers treat those as usage themselves.
func Classify(err error) FailureKind {
	if err == nil {
		return ""
	}
	var failure *InspectionFailure
	if errors.As(err, &failure) {
		return failure.Kind
	}
	var override *OverrideError
	if errors.As(err, &override) {
		return FailureUsage
	}
	if errors.Is(err, ErrUnitFilterSingleUnit) {
		return FailureUsage
	}
	var workspaceErr *ResolveError
	var resolveErr *build.ResolveError
	if errors.As(err, &workspaceErr) || errors.As(err, &resolveErr) {
		return FailureResolve
	}
	if errors.Is(err, issue.ErrCircularDependency) {
		return FailureResolve
	}
	var internalErr *pkgvis.InternalUseError
	if errors.As(err, &internalErr) {
		return FailureResolve
	}
	var exportErr *resolver.ExportVisibilityError
	if errors.As(err, &exportErr) {
		return FailureResolve
	}
	var targetErr *build.TargetError
	if errors.As(err, &targetErr) {
		return FailureDeclaration
	}
	return FailureInternal
}

func isReadOnlyScriptViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, yaegibase.ErrReadOnlyInspection) {
		return true
	}
	return strings.Contains(err.Error(), "read-only inspection")
}
