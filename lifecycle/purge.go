package lifecycle

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/filtering"
	"github.com/AndreiCocan/aip/resourcename"
)

// PurgeRequest captures the client parameters of a criteria-based bulk purge operation.
type PurgeRequest struct {
	// Parent is the optional parent resource name (or wildcard parent such as "publishers/-").
	Parent string
	// Filter is the required filter expression selecting resources to purge, or "*" when opted in.
	Filter string
	// Force controls whether the purge executes (true) or runs as a dry-run preview (false).
	Force bool
}

// PurgeResult carries the count and optional dry-run sample returned by a purge operation.
type PurgeResult struct {
	// PurgeCount is the number of resources deleted (when Force is true) or matched for deletion (when Force is false).
	PurgeCount int32
	// PurgeSample is a bounded sample of matched resource names populated only when Force is false.
	PurgeSample []string
}

// PurgePlan is an immutable, validated execution plan constructed by [PlanPurge]
// or [PurgePolicy.Plan]. PurgePlan values are safe for concurrent read access.
type PurgePlan struct {
	valid         bool
	parent        string
	parentName    resourcename.Name
	filter        *filtering.Filter
	wildcardAll   bool
	force         bool
	maxSampleSize int
}

// Parent returns the raw parent string from the planned [PurgeRequest].
func (p PurgePlan) Parent() string {
	return p.parent
}

// ParentName returns the parsed parent [resourcename.Name] when [PurgePolicy.ParentPattern]
// was configured, or the zero [resourcename.Name] otherwise.
func (p PurgePlan) ParentName() resourcename.Name {
	return p.parentName
}

// Filter returns the compiled [filtering.Filter] for the purge criteria, or nil when
// [PurgePlan.IsWildcardAll] is true or p is the zero value.
func (p PurgePlan) Filter() *filtering.Filter {
	return p.filter
}

// IsWildcardAll reports whether the plan represents an explicit "*" purge-all filter.
func (p PurgePlan) IsWildcardAll() bool {
	return p.wildcardAll
}

// Force reports whether the plan will execute deletion rather than previewing a dry run.
func (p PurgePlan) Force() bool {
	return p.force
}

// IsDryRun reports whether the plan is a dry-run preview (the inverse of [PurgePlan.Force]).
func (p PurgePlan) IsDryRun() bool {
	return !p.force
}

// MaxSampleSize returns the maximum sample size configured for dry-run previews.
func (p PurgePlan) MaxSampleSize() int {
	return p.maxSampleSize
}

// BuildResult validates count and constructs a [PurgeResult] respecting p's force mode and sample cap.
//
// Negative counts fail with [ErrInvalidPurgeResult]. When p.Force() is true, PurgeSample is
// always cleared regardless of sample. When p.Force() is false, sample is cloned and truncated
// to p.MaxSampleSize() (defaulting to [DefaultMaxPurgeSample] on a zero-value plan).
func (p PurgePlan) BuildResult(count int32, sample []string) (PurgeResult, error) {
	if count < 0 {
		return PurgeResult{}, fmt.Errorf("%w: purge count must not be negative", ErrInvalidPurgeResult)
	}
	if p.force {
		return PurgeResult{PurgeCount: count}, nil
	}
	limit := p.maxSampleSize
	if limit <= 0 {
		limit = DefaultMaxPurgeSample
	}
	if len(sample) == 0 {
		return PurgeResult{PurgeCount: count}, nil
	}
	n := min(len(sample), limit)
	return PurgeResult{
		PurgeCount:  count,
		PurgeSample: slices.Clone(sample[:n]),
	}, nil
}

// PurgePolicy validates and plans criteria-based bulk purge operations.
// The zero value disallows wildcard "*" filters and wildcard parents, uses
// [DefaultMaxPurgeSample], and is safe for concurrent use.
type PurgePolicy struct {
	// AllowPurgeAll permits the explicit wildcard filter "*" to match all resources.
	AllowPurgeAll bool
	// MaxSampleSize overrides [DefaultMaxPurgeSample] when positive. Negative values fail with [ErrInvalidOption].
	MaxSampleSize int
	// ParentPattern requires PurgeRequest.Parent to match this pattern and populates [PurgePlan.ParentName] when non-nil.
	ParentPattern *resourcename.Pattern
	// AllowWildcardParent allows wildcard ("-") segments in PurgeRequest.Parent.
	AllowWildcardParent bool
}

func (p PurgePolicy) validateParent(parent string) (resourcename.Name, error) {
	if p.ParentPattern == nil && parent == "" {
		return resourcename.Name{}, nil
	}
	np := resourcename.NameParser{
		AllowWildcards: p.AllowWildcardParent,
		AllowFullName:  strings.HasPrefix(parent, "//"),
	}
	var (
		name resourcename.Name
		err  error
	)
	if p.ParentPattern != nil {
		name, err = np.Parse(p.ParentPattern, parent)
	} else {
		err = np.Validate(parent)
	}
	if err != nil {
		return resourcename.Name{}, aipstatus.WithDomain(err, DefaultErrorDomain)
	}
	return name, nil
}

// PlanPurge validates req against schema using the default [PurgePolicy] and
// returns an immutable [PurgePlan].
func PlanPurge(req PurgeRequest, schema *filtering.Schema) (PurgePlan, error) {
	return (PurgePolicy{}).Plan(req, schema)
}

// Plan validates req against schema and p and returns an immutable [PurgePlan].
//
// A nil schema fails with [filtering.ErrInvalidSchema]; invalid policy fields
// fail with [ErrInvalidOption]. Empty or whitespace-only filters always fail
// with [aipstatus.CodeInvalidArgument] wrapping [ErrPurgeFilterEmpty]. The
// wildcard filter "*" fails with [ErrPurgeAllNotAllowed] unless
// [PurgePolicy.AllowPurgeAll] is true. All other filters are compiled with
// [filtering.Schema.Parse].
func (p PurgePolicy) Plan(req PurgeRequest, schema *filtering.Schema) (PurgePlan, error) {
	if p.MaxSampleSize < 0 {
		return PurgePlan{}, fmt.Errorf("%w: max sample size must not be negative", ErrInvalidOption)
	}
	maxSample := DefaultMaxPurgeSample
	if p.MaxSampleSize > 0 {
		maxSample = p.MaxSampleSize
	}

	if schema == nil {
		return PurgePlan{}, fmt.Errorf("%w: schema must not be nil", filtering.ErrInvalidSchema)
	}

	parentName, err := p.validateParent(req.Parent)
	if err != nil {
		return PurgePlan{}, err
	}

	trimmed := strings.TrimSpace(req.Filter)
	if trimmed == "" {
		return PurgePlan{}, invalidArgError(
			ReasonPurgeFilterEmpty,
			ErrPurgeFilterEmpty,
			"Purge filter must not be empty.",
			nil,
		)
	}

	if trimmed == "*" {
		if !p.AllowPurgeAll {
			return PurgePlan{}, invalidArgError(
				ReasonPurgeAllNotAllowed,
				ErrPurgeAllNotAllowed,
				"Wildcard filter '*' is not allowed for purge.",
				nil,
			)
		}
		return PurgePlan{
			valid:         true,
			parent:        req.Parent,
			parentName:    parentName,
			wildcardAll:   true,
			force:         req.Force,
			maxSampleSize: maxSample,
		}, nil
	}

	compiled, err := schema.Parse(req.Filter)
	if err != nil {
		return PurgePlan{}, aipstatus.WithDomain(err, DefaultErrorDomain)
	}

	return PurgePlan{
		valid:         true,
		parent:        req.Parent,
		parentName:    parentName,
		filter:        compiled,
		force:         req.Force,
		maxSampleSize: maxSample,
	}, nil
}

// ExecutePurge dispatches plan to either preview (when plan.Force() is false) or execute
// (when plan.Force() is true) and normalizes the result via [PurgePlan.BuildResult].
//
// When plan.Force() is false, execute is never called; when plan.Force() is true, preview
// is never called and [PurgeResult.PurgeSample] is guaranteed to be nil. Passing a nil ctx,
// zero/unplanned plan, or nil callback returns [ErrInvalidOption]; a cancelled ctx returns
// ctx.Err() before invoking either callback.
func ExecutePurge(
	ctx context.Context,
	plan PurgePlan,
	preview func(ctx context.Context, plan PurgePlan) (count int32, sample []string, err error),
	execute func(ctx context.Context, plan PurgePlan) (count int32, err error),
) (PurgeResult, error) {
	if ctx == nil {
		return PurgeResult{}, fmt.Errorf("%w: context must not be nil", ErrInvalidOption)
	}
	if !plan.valid {
		return PurgeResult{}, fmt.Errorf("%w: purge plan must be created by PlanPurge", ErrInvalidOption)
	}
	if preview == nil {
		return PurgeResult{}, fmt.Errorf("%w: preview callback must not be nil", ErrInvalidOption)
	}
	if execute == nil {
		return PurgeResult{}, fmt.Errorf("%w: execute callback must not be nil", ErrInvalidOption)
	}
	if err := ctx.Err(); err != nil {
		return PurgeResult{}, err
	}

	if !plan.force {
		count, sample, err := preview(ctx, plan)
		if err != nil {
			return PurgeResult{}, err
		}
		return plan.BuildResult(count, sample)
	}

	count, err := execute(ctx, plan)
	if err != nil {
		return PurgeResult{}, err
	}
	return plan.BuildResult(count, nil)
}
