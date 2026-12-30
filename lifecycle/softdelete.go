package lifecycle

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/etag"
	"github.com/AndreiCocan/aip/values"
)

// SoftDeleteState records the soft-deletion timestamp and optional scheduled permanent
// purge timestamp of a resource. The zero value represents a live, non-deleted resource.
type SoftDeleteState struct {
	// DeleteTime is the UTC timestamp when the resource was soft-deleted, or zero if live.
	DeleteTime time.Time
	// PurgeTime is the UTC timestamp when the resource is eligible for permanent removal,
	// or zero when retained indefinitely or when the resource is live.
	PurgeTime time.Time
}

// IsDeleted reports whether the resource is currently soft-deleted (DeleteTime is non-zero).
func (s SoftDeleteState) IsDeleted() bool {
	return !s.DeleteTime.IsZero()
}

// IsPurgeDue reports whether a scheduled PurgeTime is set and now is at or after PurgeTime.
func (s SoftDeleteState) IsPurgeDue(now time.Time) bool {
	return !s.PurgeTime.IsZero() && !now.Before(s.PurgeTime)
}

// Validate checks that s satisfies soft-delete timestamp invariants: PurgeTime cannot be
// set when DeleteTime is zero, non-zero timestamps must fall within RFC 3339 years 0001..9999,
// and PurgeTime must not precede DeleteTime.
//
// Violations return an [*aipstatus.Error] with [aipstatus.CodeInvalidArgument] wrapping
// [ErrInvalidSoftDeleteState].
func (s SoftDeleteState) Validate() error {
	if s.DeleteTime.IsZero() {
		if !s.PurgeTime.IsZero() {
			return invalidArgError(
				ReasonInvalidSoftDeleteState,
				ErrInvalidSoftDeleteState,
				"Purge time cannot be set when delete time is zero.",
				nil,
			)
		}
		return nil
	}
	if !isValidRFC3339Year(s.DeleteTime) {
		return invalidArgError(
			ReasonInvalidSoftDeleteState,
			ErrInvalidSoftDeleteState,
			"Delete time year must be between 0001 and 9999.",
			nil,
		)
	}
	if !s.PurgeTime.IsZero() {
		if !isValidRFC3339Year(s.PurgeTime) {
			return invalidArgError(
				ReasonInvalidSoftDeleteState,
				ErrInvalidSoftDeleteState,
				"Purge time year must be between 0001 and 9999.",
				nil,
			)
		}
		if s.PurgeTime.Before(s.DeleteTime) {
			return invalidArgError(
				ReasonInvalidSoftDeleteState,
				ErrInvalidSoftDeleteState,
				"Purge time must not precede delete time.",
				nil,
			)
		}
	}
	return nil
}

func isValidRFC3339Year(t time.Time) bool {
	y := t.UTC().Year()
	return y >= 1 && y <= 9999
}

// SoftDeletePolicy configures soft-delete checks, timestamp computation,
// undelete checks, and expunge checks.
// The zero value performs optional strong ETag matching, uses
// [DefaultPurgeGracePeriod], returns [aipstatus.CodeNotFound] for already
// soft-deleted resources unless AllowMissing is true, skips purge-time expiry
// checks on undelete, and permits expunging soft-deleted or ready resources.
// SoftDeletePolicy is safe for concurrent use.
type SoftDeletePolicy struct {
	// RequireETag rejects absent ETags on existing resources with [etag.ErrMissingETag].
	RequireETag bool
	// WeakETag switches ETag validation from strong comparison to weak comparison.
	WeakETag bool
	// AllowAlreadyDeletedNoOp returns [SoftDeleteActionNoOp] instead of [aipstatus.CodeNotFound]
	// for already soft-deleted resources in [SoftDeletePolicy.Check].
	AllowAlreadyDeletedNoOp bool
	// GracePeriod overrides [DefaultPurgeGracePeriod] in [SoftDeletePolicy.Compute] when positive.
	// Negative values or combining with PurgeTime or DisableAutoPurge fail with [ErrInvalidOption].
	GracePeriod time.Duration
	// PurgeTime sets an explicit scheduled PurgeTime in [SoftDeletePolicy.Compute] when non-zero.
	PurgeTime time.Time
	// DisableAutoPurge leaves PurgeTime zero for indefinite retention in [SoftDeletePolicy.Compute].
	DisableAutoPurge bool
	// RejectPastPurgeAt rejects resources whose PurgeTime is due at this timestamp in
	// [SoftDeletePolicy.CheckUndelete] when non-zero.
	RejectPastPurgeAt time.Time
	// AllowCreating permits expunging resources in [ExpungeStateCreating] in [SoftDeletePolicy.CheckExpunge].
	// Mutually exclusive with RequireSoftDeleted.
	AllowCreating bool
	// RequireSoftDeleted restricts [SoftDeletePolicy.CheckExpunge] to [ExpungeStateSoftDeleted] only.
	// Mutually exclusive with AllowCreating.
	RequireSoftDeleted bool
}

// ComputeSoftDelete computes a UTC-normalized [SoftDeleteState] for a soft
// deletion occurring at now with PurgeTime set to now plus [DefaultPurgeGracePeriod].
func ComputeSoftDelete(now time.Time) (SoftDeleteState, error) {
	return (SoftDeletePolicy{}).Compute(now)
}

// Compute computes a UTC-normalized [SoftDeleteState] for a soft deletion occurring at now.
//
// By default, PurgeTime is set to now plus [DefaultPurgeGracePeriod]. Callers may set at
// most one of GracePeriod, PurgeTime, or DisableAutoPurge on p. Invalid or conflicting
// fields return [ErrInvalidOption]. Invalid timestamps fail with [aipstatus.CodeInvalidArgument]
// wrapping [values.ErrInvalidTimestamp], [ErrPastPurgeTime], or [ErrInvalidSoftDeleteState].
func (p SoftDeletePolicy) Compute(now time.Time) (SoftDeleteState, error) {
	if p.GracePeriod < 0 {
		return SoftDeleteState{}, fmt.Errorf("%w: grace period must not be negative", ErrInvalidOption)
	}
	hasGrace := p.GracePeriod > 0
	hasPurgeTime := !p.PurgeTime.IsZero()
	policyCount := 0
	if hasGrace {
		policyCount++
	}
	if hasPurgeTime {
		policyCount++
	}
	if p.DisableAutoPurge {
		policyCount++
	}
	if policyCount > 1 {
		return SoftDeleteState{}, fmt.Errorf("%w: GracePeriod, PurgeTime, and DisableAutoPurge are mutually exclusive", ErrInvalidOption)
	}

	if err := validateTimestamp(now); err != nil {
		return SoftDeleteState{}, err
	}
	deleteTime := values.NormalizeTimestamp(now)

	if p.DisableAutoPurge {
		return SoftDeleteState{DeleteTime: deleteTime}, nil
	}

	purgeTime, err := p.computePurgeTime(deleteTime, hasGrace, hasPurgeTime)
	if err != nil {
		return SoftDeleteState{}, err
	}

	return SoftDeleteState{
		DeleteTime: deleteTime,
		PurgeTime:  purgeTime,
	}, nil
}

func (p SoftDeletePolicy) computePurgeTime(deleteTime time.Time, hasGrace, hasPurgeTime bool) (time.Time, error) {
	if hasPurgeTime {
		if err := validateTimestamp(p.PurgeTime); err != nil {
			return time.Time{}, err
		}
		purgeTime := values.NormalizeTimestamp(p.PurgeTime)
		if purgeTime.Before(deleteTime) {
			return time.Time{}, invalidArgError(
				ReasonPastPurgeTime,
				ErrPastPurgeTime,
				"Purge time must not precede delete time.",
				nil,
			)
		}
		return purgeTime, nil
	}

	grace := DefaultPurgeGracePeriod
	if hasGrace {
		grace = p.GracePeriod
	}
	purgeTime := values.NormalizeTimestamp(deleteTime.Add(grace))
	if purgeTime.Before(deleteTime) || !isValidRFC3339Year(purgeTime) {
		return time.Time{}, invalidArgError(
			ReasonInvalidSoftDeleteState,
			ErrInvalidSoftDeleteState,
			"Computed purge time exceeds valid timestamp range.",
			nil,
		)
	}
	return purgeTime, nil
}

func validateTimestamp(t time.Time) error {
	err := values.ValidateTimestamp(t)
	if err == nil {
		return nil
	}
	return aipstatus.WithDomain(err, DefaultErrorDomain)
}

// SoftDeleteAction describes the outcome decided by [CheckSoftDelete] or [SoftDeletePolicy.Check]
// for a soft-delete request.
type SoftDeleteAction uint8

const (
	// SoftDeleteActionUnspecified indicates an uninitialized or rejected soft-delete decision.
	SoftDeleteActionUnspecified SoftDeleteAction = iota
	// SoftDeleteActionSoftDelete indicates the resource should be marked soft-deleted.
	SoftDeleteActionSoftDelete
	// SoftDeleteActionNoOp indicates the request succeeded without state change because the resource is absent or already soft-deleted under permissive settings.
	SoftDeleteActionNoOp
	// SoftDeleteActionCascade indicates the resource and its non-singleton child resources should be soft-deleted because Force is true.
	SoftDeleteActionCascade
)

// Valid reports whether a is a concrete soft-delete decision ([SoftDeleteActionSoftDelete],
// [SoftDeleteActionNoOp], or [SoftDeleteActionCascade]).
func (a SoftDeleteAction) Valid() bool {
	return a >= SoftDeleteActionSoftDelete && a <= SoftDeleteActionCascade
}

// String returns the canonical uppercase name of a, or "SOFT_DELETE_ACTION(n)" for undefined values.
func (a SoftDeleteAction) String() string {
	switch a {
	case SoftDeleteActionUnspecified:
		return "UNSPECIFIED"
	case SoftDeleteActionSoftDelete:
		return "SOFT_DELETE"
	case SoftDeleteActionNoOp:
		return "NO_OP"
	case SoftDeleteActionCascade:
		return "CASCADE"
	default:
		return "SOFT_DELETE_ACTION(" + strconv.FormatUint(uint64(a), 10) + ")"
	}
}

// SoftDeleteDecision holds the action decided by [CheckSoftDelete] or [SoftDeletePolicy.Check]
// and the parsed client [etag.ETag] (zero when omitted or when Action is [SoftDeleteActionNoOp]).
type SoftDeleteDecision struct {
	Action SoftDeleteAction
	ETag   etag.ETag
}

// IsNoOp reports whether d.Action is [SoftDeleteActionNoOp].
func (d SoftDeleteDecision) IsNoOp() bool {
	return d.Action == SoftDeleteActionNoOp
}

// IsCascade reports whether d.Action is [SoftDeleteActionCascade].
func (d SoftDeleteDecision) IsCascade() bool {
	return d.Action == SoftDeleteActionCascade
}

// SoftDeleteTarget describes the current server-side state of a resource evaluated by [CheckSoftDelete].
type SoftDeleteTarget struct {
	// ResourceName is the canonical name of the target resource, attached to structured error details.
	ResourceName string
	// Exists reports whether the resource record exists in storage (whether live or soft-deleted).
	Exists bool
	// SoftDelete is the resource's current soft-delete timestamps.
	SoftDelete SoftDeleteState
	// HasChildren reports whether non-singleton child resources exist under the target.
	HasChildren bool
	// HasSingletonChildren reports whether singleton child resources exist under the target;
	// singleton children do not block soft deletion when Force is false.
	HasSingletonChildren bool
	// ETag is the current server-computed entity tag of the resource.
	ETag etag.ETag
}

// CheckSoftDelete decides the soft-delete action for req against target using
// the default [SoftDeletePolicy].
func CheckSoftDelete(req DeleteRequest, target SoftDeleteTarget) (SoftDeleteDecision, error) {
	return (SoftDeletePolicy{}).Check(req, target)
}

// Check decides the soft-delete action for req against target and returns a
// [SoftDeleteDecision] carrying the action and parsed client [etag.ETag].
//
// Absent resources return [SoftDeleteActionNoOp] with a zero ETag when req.AllowMissing is
// true (ignoring req.ETag), or [aipstatus.CodeNotFound] wrapping [ErrResourceNotFound]
// otherwise. Already soft-deleted resources return [SoftDeleteActionNoOp] with a zero ETag
// when req.AllowMissing or [SoftDeletePolicy.AllowAlreadyDeletedNoOp] is true, or
// [aipstatus.CodeNotFound] otherwise.
//
// For live resources, req.ETag is parsed once via [etag.ParseOptional] and checked via
// [etag.Matcher], and non-singleton children require req.Force (failing with
// [aipstatus.CodeFailedPrecondition] wrapping [ErrHasChildResources] when false).
func (p SoftDeletePolicy) Check(req DeleteRequest, target SoftDeleteTarget) (SoftDeleteDecision, error) {
	if !target.Exists {
		if req.AllowMissing {
			return SoftDeleteDecision{Action: SoftDeleteActionNoOp}, nil
		}
		return SoftDeleteDecision{}, notFoundError(target.ResourceName)
	}

	if target.SoftDelete.IsDeleted() {
		if req.AllowMissing || p.AllowAlreadyDeletedNoOp {
			return SoftDeleteDecision{Action: SoftDeleteActionNoOp}, nil
		}
		return SoftDeleteDecision{}, notFoundError(target.ResourceName)
	}

	parsedETag, err := parseAndCheckETag(req.ETag, target.ETag, freshnessConfig{
		requireETag: p.RequireETag,
		weakETag:    p.WeakETag,
	})
	if err != nil {
		return SoftDeleteDecision{}, err
	}

	if target.HasChildren && !req.Force {
		return SoftDeleteDecision{}, hasChildrenError(target.ResourceName)
	}

	if target.HasChildren {
		return SoftDeleteDecision{Action: SoftDeleteActionCascade, ETag: parsedETag}, nil
	}
	return SoftDeleteDecision{Action: SoftDeleteActionSoftDelete, ETag: parsedETag}, nil
}

// UndeleteRequest captures the optional ETag supplied with an undelete request.
type UndeleteRequest struct {
	// ETag is the optional client-supplied entity tag validated against the soft-deleted resource.
	ETag string
}

// UndeleteTarget describes the current server-side state of a resource evaluated by [CheckUndelete].
type UndeleteTarget struct {
	// ResourceName is the canonical name of the target resource, attached to structured error details.
	ResourceName string
	// Exists reports whether the resource record exists in storage.
	Exists bool
	// SoftDelete is the resource's current soft-delete timestamps.
	SoftDelete SoftDeleteState
	// ETag is the current server-computed entity tag of the resource.
	ETag etag.ETag
}

// CheckUndelete validates whether target may be undeleted under req using the
// default [SoftDeletePolicy].
func CheckUndelete(req UndeleteRequest, target UndeleteTarget) error {
	return (SoftDeletePolicy{}).CheckUndelete(req, target)
}

// CheckUndelete validates whether target may be undeleted under req.
//
// Absent resources fail with [aipstatus.CodeNotFound] wrapping [ErrResourceNotFound].
// Live (non-deleted) resources fail with [aipstatus.CodeAlreadyExists] wrapping
// [ErrResourceNotDeleted]. When [SoftDeletePolicy.RejectPastPurgeAt] is non-zero and the
// resource's purge time is due, CheckUndelete fails with [aipstatus.CodeFailedPrecondition]
// wrapping [ErrPastPurgeTime]. Finally, req.ETag is validated via [etag.ParseOptional]
// and [etag.Matcher].
func (p SoftDeletePolicy) CheckUndelete(req UndeleteRequest, target UndeleteTarget) error {
	if !target.Exists {
		return notFoundError(target.ResourceName)
	}

	if !target.SoftDelete.IsDeleted() {
		ri := aipstatus.ResourceInfo{
			Description: "Resource is not soft-deleted.",
		}
		if utf8.ValidString(target.ResourceName) && strings.TrimSpace(target.ResourceName) != "" {
			ri.ResourceName = target.ResourceName
		}
		return newError(
			aipstatus.CodeAlreadyExists,
			ReasonResourceNotDeleted,
			ErrResourceNotDeleted,
			"Resource is not soft-deleted and cannot be undeleted.",
			nil,
			ri,
		)
	}

	if !p.RejectPastPurgeAt.IsZero() && target.SoftDelete.IsPurgeDue(p.RejectPastPurgeAt) {
		return preconditionError(
			ReasonPastPurgeTime,
			ErrPastPurgeTime,
			target.ResourceName,
			"Resource is past its purge time and can no longer be undeleted.",
			nil,
		)
	}

	return checkETag(req.ETag, target.ETag, freshnessConfig{
		requireETag: p.RequireETag,
		weakETag:    p.WeakETag,
	})
}

// ExpungeState classifies the current lifecycle state of a resource for [CheckExpunge].
type ExpungeState uint8

const (
	// ExpungeStateUnspecified indicates an uninitialized or unknown state that cannot be expunged.
	ExpungeStateUnspecified ExpungeState = iota
	// ExpungeStateSoftDeleted indicates the resource is soft-deleted and eligible for expunge.
	ExpungeStateSoftDeleted
	// ExpungeStateReady indicates the resource is active/ready and eligible for expunge unless RequireSoftDeleted is true.
	ExpungeStateReady
	// ExpungeStateCreating indicates the resource is being created and eligible for expunge only when AllowCreating is true.
	ExpungeStateCreating
	// ExpungeStateOther indicates any other resource state that cannot be expunged.
	ExpungeStateOther
)

// Valid reports whether s is a defined non-unspecified [ExpungeState].
func (s ExpungeState) Valid() bool {
	return s >= ExpungeStateSoftDeleted && s <= ExpungeStateOther
}

// String returns the canonical uppercase name of s, or "EXPUNGE_STATE(n)" for undefined values.
func (s ExpungeState) String() string {
	switch s {
	case ExpungeStateUnspecified:
		return "UNSPECIFIED"
	case ExpungeStateSoftDeleted:
		return "SOFT_DELETED"
	case ExpungeStateReady:
		return "READY"
	case ExpungeStateCreating:
		return "CREATING"
	case ExpungeStateOther:
		return "OTHER"
	default:
		return "EXPUNGE_STATE(" + strconv.FormatUint(uint64(s), 10) + ")"
	}
}

// ExpungeRequest captures authorization details, requested resource name, and optional ETag
// for an immediate permanent deletion (expunge) request.
type ExpungeRequest struct {
	// ResourceName is the requested resource name used in existence-hiding permission-denied errors.
	ResourceName string
	// HasExpungePermission reports whether the caller holds the dedicated expunge permission.
	HasExpungePermission bool
	// ExpungePermission is the optional permission identifier included in permission-denied error metadata; defaults to "expunge".
	ExpungePermission string
	// ETag is the optional client-supplied entity tag checked against the current resource state.
	ETag string
}

// ExpungeTarget describes the current server-side state of a resource evaluated by [CheckExpunge].
type ExpungeTarget struct {
	// ResourceName is the canonical name of the target resource, falling back to ExpungeRequest.ResourceName when empty.
	ResourceName string
	// Exists reports whether the resource currently exists in storage.
	Exists bool
	// State is the resource's current expunge-eligibility state.
	State ExpungeState
	// ETag is the current server-computed entity tag of the resource.
	ETag etag.ETag
}

// CheckExpunge validates whether target may be permanently expunged under req
// using the default [SoftDeletePolicy].
func CheckExpunge(req ExpungeRequest, target ExpungeTarget) error {
	return (SoftDeletePolicy{}).CheckExpunge(req, target)
}

// CheckExpunge validates whether target may be permanently expunged under req.
//
// Authorization is always checked before existence: when req.HasExpungePermission is false,
// CheckExpunge returns an existence-hiding [aipstatus.CodePermissionDenied] error regardless
// of whether target exists. Otherwise, absent targets fail with [aipstatus.CodeNotFound],
// disallowed states fail with [aipstatus.CodeFailedPrecondition] wrapping
// [ErrInvalidExpungeState], and req.ETag is validated via [etag.ParseOptional] and
// [etag.Matcher]. Combining AllowCreating and RequireSoftDeleted returns [ErrInvalidOption].
func (p SoftDeletePolicy) CheckExpunge(req ExpungeRequest, target ExpungeTarget) error {
	if p.AllowCreating && p.RequireSoftDeleted {
		return fmt.Errorf("%w: AllowCreating and RequireSoftDeleted are mutually exclusive", ErrInvalidOption)
	}

	if !req.HasExpungePermission {
		return expungePermissionDeniedError(req)
	}

	resourceName := target.ResourceName
	if resourceName == "" {
		resourceName = req.ResourceName
	}

	if !target.Exists {
		return notFoundError(resourceName)
	}

	var allowed bool
	switch target.State {
	case ExpungeStateSoftDeleted:
		allowed = true
	case ExpungeStateReady:
		allowed = !p.RequireSoftDeleted
	case ExpungeStateCreating:
		allowed = p.AllowCreating
	case ExpungeStateUnspecified, ExpungeStateOther:
		allowed = false
	default:
		allowed = false
	}

	if !allowed {
		return preconditionError(
			ReasonInvalidExpungeState,
			ErrInvalidExpungeState,
			resourceName,
			fmt.Sprintf("Resource in state %s cannot be expunged.", target.State),
			map[string]string{"state": target.State.String()},
		)
	}

	return checkETag(req.ETag, target.ETag, freshnessConfig{
		requireETag: p.RequireETag,
		weakETag:    p.WeakETag,
	})
}

func expungePermissionDeniedError(req ExpungeRequest) error {
	perm := req.ExpungePermission
	if !utf8.ValidString(perm) || strings.TrimSpace(perm) == "" {
		perm = "expunge"
	}
	resource := req.ResourceName
	if !utf8.ValidString(resource) || strings.TrimSpace(resource) == "" {
		resource = "resource"
	}
	err, buildErr := aipstatus.PermissionDenied(DefaultErrorDomain, perm, resource, nil)
	if buildErr != nil {
		return buildErr
	}
	return err
}

// Visibility controls whether soft-deleted resources are included in list results.
type Visibility uint8

const (
	// VisibilityActiveOnly excludes soft-deleted resources from list results.
	VisibilityActiveOnly Visibility = iota
	// VisibilityIncludeDeleted includes both active and soft-deleted resources in list results.
	VisibilityIncludeDeleted
)

// Valid reports whether v is [VisibilityActiveOnly] or [VisibilityIncludeDeleted].
func (v Visibility) Valid() bool {
	return v == VisibilityActiveOnly || v == VisibilityIncludeDeleted
}

// String returns the canonical uppercase name of v, or "VISIBILITY(n)" for undefined values.
func (v Visibility) String() string {
	switch v {
	case VisibilityActiveOnly:
		return "ACTIVE_ONLY"
	case VisibilityIncludeDeleted:
		return "INCLUDE_DELETED"
	default:
		return "VISIBILITY(" + strconv.FormatUint(uint64(v), 10) + ")"
	}
}

// ListVisibility maps a list request's show_deleted flag to a [Visibility] value.
func ListVisibility(showDeleted bool) Visibility {
	if showDeleted {
		return VisibilityIncludeDeleted
	}
	return VisibilityActiveOnly
}

// ShouldIncludeInList reports whether a resource with state should be included in a
// list response under vis. Unknown visibility values return false.
func ShouldIncludeInList(state SoftDeleteState, vis Visibility) bool {
	switch vis {
	case VisibilityActiveOnly:
		return !state.IsDeleted()
	case VisibilityIncludeDeleted:
		return true
	default:
		return false
	}
}
