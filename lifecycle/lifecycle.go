// Package lifecycle provides transport- and storage-agnostic helpers for
// resource lifecycle operations: hard delete checks, soft delete, undelete,
// and expunge checks, resource expiration and TTL resolution, criteria-based
// purge planning and execution, resource revision naming and aliasing, and
// lifecycle state machine primitives.
//
// Invalid policy or configuration fields return plain errors wrapping
// [ErrInvalidOption] (or [filtering.ErrInvalidSchema] when a nil schema is
// passed to [PlanPurge] or [PurgePolicy.Plan]). Domain validation and
// precondition failures return structured [*aipstatus.Error] values carrying
// [aipstatus.ErrorInfo] and, where applicable, [aipstatus.PreconditionFailure]
// or [aipstatus.ResourceInfo] details, with internal causes matching the
// exported sentinel errors (or sentinel errors from [etag], [values],
// [resourcename], and [filtering] when delegated).
//
// All policy structs, immutable values, and compiled [StateMachine] instances
// are safe for concurrent read access.
package lifecycle

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/etag"
)

const (
	// DefaultErrorDomain is the default [aipstatus.ErrorInfo] domain attached to structured errors.
	DefaultErrorDomain = "github.com/AndreiCocan/aip/lifecycle"
	// DefaultPurgeGracePeriod is the default retention window between soft deletion and scheduled purge (30 days).
	DefaultPurgeGracePeriod = 30 * 24 * time.Hour
	// DefaultMaxPurgeSample is the default maximum number of resource names returned in [PurgeResult.PurgeSample].
	DefaultMaxPurgeSample = 100
	// RevisionsCollection is the canonical subcollection name for resource revisions.
	RevisionsCollection = "revisions"
	// LatestAlias is the default server-reserved alias referring to the most recently created revision.
	LatestAlias = "latest"
	// DefaultRevisionOrder is the default ordering expression for listing revisions in reverse chronological order.
	DefaultRevisionOrder = "create_time desc"
	// DefaultRevisionIDLength is the character length of hex revision IDs produced by [GenerateRevisionID].
	DefaultRevisionIDLength = 8

	// ReasonResourceNotFound is the [aipstatus.ErrorInfo] reason used when a target resource does not exist.
	ReasonResourceNotFound = "RESOURCE_NOT_FOUND"
	// ReasonHasChildResources is the [aipstatus.ErrorInfo] reason used when deletion is blocked by non-singleton child resources.
	ReasonHasChildResources = "HAS_CHILD_RESOURCES"
	// ReasonResourceNotDeleted is the [aipstatus.ErrorInfo] reason used when undelete targets a live resource.
	ReasonResourceNotDeleted = "RESOURCE_NOT_DELETED"
	// ReasonInvalidSoftDeleteState is the [aipstatus.ErrorInfo] reason used when a [SoftDeleteState] violates timestamp invariants.
	ReasonInvalidSoftDeleteState = "INVALID_SOFT_DELETE_STATE"
	// ReasonInvalidExpungeState is the [aipstatus.ErrorInfo] reason used when a resource state does not permit expunge.
	ReasonInvalidExpungeState = "INVALID_EXPUNGE_STATE"
	// ReasonPastPurgeTime is the [aipstatus.ErrorInfo] reason used when a purge time precedes delete time or has already elapsed.
	ReasonPastPurgeTime = "PAST_PURGE_TIME"
	// ReasonExpirationConflict is the [aipstatus.ErrorInfo] reason used when both expire_time and ttl are provided.
	ReasonExpirationConflict = "EXPIRATION_CONFLICT"
	// ReasonExpirationRequired is the [aipstatus.ErrorInfo] reason used when expiration is required and neither expire_time nor ttl is provided.
	ReasonExpirationRequired = "EXPIRATION_REQUIRED"
	// ReasonInvalidTTL is the [aipstatus.ErrorInfo] reason used when a TTL value is negative, zero (when disallowed), overflows, or violates bounds.
	ReasonInvalidTTL = "INVALID_TTL"
	// ReasonInvalidExpireTime is the [aipstatus.ErrorInfo] reason used when an expiration timestamp is in the past, out of range, or violates bounds.
	ReasonInvalidExpireTime = "INVALID_EXPIRE_TIME"
	// ReasonPurgeFilterEmpty is the [aipstatus.ErrorInfo] reason used when a purge request omits a filter.
	ReasonPurgeFilterEmpty = "PURGE_FILTER_EMPTY"
	// ReasonPurgeAllNotAllowed is the [aipstatus.ErrorInfo] reason used when a wildcard "*" purge filter is rejected.
	ReasonPurgeAllNotAllowed = "PURGE_ALL_NOT_ALLOWED"
	// ReasonInvalidRevisionName is the [aipstatus.ErrorInfo] reason used when a revision resource name violates structural or pattern rules.
	ReasonInvalidRevisionName = "INVALID_REVISION_NAME"
	// ReasonInvalidRevisionID is the [aipstatus.ErrorInfo] reason used when a revision ID or alias ID fails format validation.
	ReasonInvalidRevisionID = "INVALID_REVISION_ID"
	// ReasonNestedRevisions is the [aipstatus.ErrorInfo] reason used when a revision name nests multiple revisions collections.
	ReasonNestedRevisions = "NESTED_REVISIONS"
	// ReasonReservedRevisionAlias is the [aipstatus.ErrorInfo] reason used when a caller attempts to assign or delete a server-reserved revision alias.
	ReasonReservedRevisionAlias = "RESERVED_REVISION_ALIAS"
	// ReasonInvalidStateTransition is the [aipstatus.ErrorInfo] reason used when a requested state transition is not permitted by a [StateMachine].
	ReasonInvalidStateTransition = "INVALID_STATE_TRANSITION"
	// ReasonStateNotWritable is the [aipstatus.ErrorInfo] reason used when a caller directly sets an output-only state field.
	ReasonStateNotWritable = "STATE_NOT_WRITABLE"
	// ReasonInvalidStateName is the [aipstatus.ErrorInfo] reason used when a state name is unrecognized or violates naming rules.
	ReasonInvalidStateName = "INVALID_STATE_NAME"
	// ReasonUnspecifiedState is the [aipstatus.ErrorInfo] reason used when an unspecified state value or name is disallowed.
	ReasonUnspecifiedState = "UNSPECIFIED_STATE"
	// ReasonInvalidEffectiveField is the [aipstatus.ErrorInfo] reason used when a field name cannot be mapped to an effective field name.
	ReasonInvalidEffectiveField = "INVALID_EFFECTIVE_FIELD"
)

var (
	// ErrInvalidOption reports that a configuration option or call invariant is invalid, nil, or mutually exclusive.
	ErrInvalidOption = errors.New("lifecycle: invalid option")
	// ErrInvalidPurgeResult reports that a purge callback returned an invalid result such as a negative purge count.
	ErrInvalidPurgeResult = errors.New("lifecycle: invalid purge result")

	// ErrResourceNotFound is the internal cause attached to [aipstatus.CodeNotFound] errors when a resource is absent.
	ErrResourceNotFound = errors.New("lifecycle: resource not found")
	// ErrHasChildResources is the internal cause attached to [aipstatus.CodeFailedPrecondition] errors when non-singleton children block deletion.
	ErrHasChildResources = errors.New("lifecycle: resource has child resources")
	// ErrResourceNotDeleted is the internal cause attached to [aipstatus.CodeAlreadyExists] errors when undelete targets a non-deleted resource.
	ErrResourceNotDeleted = errors.New("lifecycle: resource is not soft-deleted")
	// ErrInvalidSoftDeleteState is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for invalid [SoftDeleteState] timestamps.
	ErrInvalidSoftDeleteState = errors.New("lifecycle: invalid soft-delete state")
	// ErrInvalidExpungeState is the internal cause attached to [aipstatus.CodeFailedPrecondition] errors when expunge is disallowed in the resource's current state.
	ErrInvalidExpungeState = errors.New("lifecycle: resource state cannot be expunged")
	// ErrPastPurgeTime is the internal cause attached when a purge time precedes delete time or has elapsed prior to undelete.
	ErrPastPurgeTime = errors.New("lifecycle: past purge time")
	// ErrExpirationConflict is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when both expire_time and ttl are specified.
	ErrExpirationConflict = errors.New("lifecycle: expire_time and ttl cannot both be set")
	// ErrExpirationRequired is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when expiration is required but omitted.
	ErrExpirationRequired = errors.New("lifecycle: expiration is required")
	// ErrInvalidTTL is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for invalid TTL durations or second counts.
	ErrInvalidTTL = errors.New("lifecycle: invalid TTL")
	// ErrInvalidExpireTime is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for invalid expiration timestamps.
	ErrInvalidExpireTime = errors.New("lifecycle: invalid expire_time")
	// ErrPurgeFilterEmpty is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when a purge filter is empty or whitespace-only.
	ErrPurgeFilterEmpty = errors.New("lifecycle: purge filter must not be empty")
	// ErrPurgeAllNotAllowed is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when a "*" purge filter is not enabled.
	ErrPurgeAllNotAllowed = errors.New("lifecycle: wildcard purge filter is not allowed")
	// ErrInvalidRevisionName is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for malformed revision resource names.
	ErrInvalidRevisionName = errors.New("lifecycle: invalid revision name")
	// ErrInvalidRevisionID is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for malformed revision or alias IDs.
	ErrInvalidRevisionID = errors.New("lifecycle: invalid revision ID")
	// ErrNestedRevisions is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when nested revisions collections are rejected.
	ErrNestedRevisions = errors.New("lifecycle: nested revisions are not allowed")
	// ErrReservedRevisionAlias is the internal cause attached when a server-reserved revision alias is targeted for aliasing or deletion.
	ErrReservedRevisionAlias = errors.New("lifecycle: revision alias is server-reserved")
	// ErrInvalidStateTransition is the internal cause attached to [aipstatus.CodeFailedPrecondition] errors for disallowed state transitions.
	ErrInvalidStateTransition = errors.New("lifecycle: invalid state transition")
	// ErrStateNotWritable is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when an output-only state field is written directly.
	ErrStateNotWritable = errors.New("lifecycle: state cannot be written directly")
	// ErrInvalidStateName is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for malformed or unrecognized state names.
	ErrInvalidStateName = errors.New("lifecycle: invalid state name")
	// ErrUnspecifiedState is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when an unspecified state value or name is rejected.
	ErrUnspecifiedState = errors.New("lifecycle: unspecified state is not allowed")
	// ErrInvalidEffectiveField is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for invalid effective field base names.
	ErrInvalidEffectiveField = errors.New("lifecycle: invalid effective field name")
)

type freshnessConfig struct {
	requireETag bool
	weakETag    bool
}

func newError(code aipstatus.Code, reason string, cause error, message string, metadata map[string]string, extraDetails ...aipstatus.Detail) error {
	info := aipstatus.ErrorInfo{
		Reason:   reason,
		Domain:   DefaultErrorDomain,
		Metadata: metadata,
	}
	return aipstatus.MustNew(code, message, info).WithCause(cause).WithDetails(extraDetails...)
}

func invalidArgError(reason string, cause error, message string, metadata map[string]string) error {
	return newError(aipstatus.CodeInvalidArgument, reason, cause, message, metadata)
}

func preconditionError(reason string, cause error, subject, message string, metadata map[string]string) error {
	if !utf8.ValidString(subject) {
		subject = ""
	}
	pf := aipstatus.PreconditionFailure{
		Violations: []aipstatus.PreconditionViolation{
			{
				Type:        reason,
				Subject:     subject,
				Description: message,
			},
		},
	}
	return newError(aipstatus.CodeFailedPrecondition, reason, cause, message, metadata, pf)
}

func notFoundError(resourceName string) error {
	ri := aipstatus.ResourceInfo{
		Description: "Resource not found.",
	}
	if utf8.ValidString(resourceName) && strings.TrimSpace(resourceName) != "" {
		ri.ResourceName = resourceName
	}
	return newError(aipstatus.CodeNotFound, ReasonResourceNotFound, ErrResourceNotFound, "Resource not found.", nil, ri)
}

func hasChildrenError(resourceName string) error {
	return preconditionError(
		ReasonHasChildResources,
		ErrHasChildResources,
		resourceName,
		"Resource has child resources and cannot be deleted without force.",
		nil,
	)
}

func checkETag(provided string, current etag.ETag, f freshnessConfig) error {
	_, err := parseAndCheckETag(provided, current, f)
	return err
}

func parseAndCheckETag(provided string, current etag.ETag, f freshnessConfig) (etag.ETag, error) {
	parsed, err := etag.ParseOptional(provided)
	if err != nil {
		return etag.ETag{}, aipstatus.WithDomain(err, DefaultErrorDomain)
	}
	if err := (etag.Matcher{Required: f.requireETag, Weak: f.weakETag}).Match(parsed, current); err != nil {
		return etag.ETag{}, aipstatus.WithDomain(err, DefaultErrorDomain)
	}
	return parsed, nil
}
