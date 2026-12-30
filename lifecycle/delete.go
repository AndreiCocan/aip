package lifecycle

import (
	"strconv"

	"github.com/AndreiCocan/aip/etag"
)

// DeleteAction describes the outcome decided by [CheckDelete] or [DeletePolicy.Check]
// for a hard delete request.
type DeleteAction uint8

const (
	// DeleteActionUnspecified indicates an uninitialized or rejected delete decision.
	DeleteActionUnspecified DeleteAction = iota
	// DeleteActionDelete indicates the resource should be deleted directly (along with any lifecycle-tied singleton children).
	DeleteActionDelete
	// DeleteActionNoOp indicates the resource does not exist and the request succeeded as a no-op because AllowMissing is true.
	DeleteActionNoOp
	// DeleteActionCascade indicates the resource and its non-singleton child resources should be deleted because Force is true.
	DeleteActionCascade
)

// Valid reports whether a is a concrete delete decision ([DeleteActionDelete],
// [DeleteActionNoOp], or [DeleteActionCascade]).
func (a DeleteAction) Valid() bool {
	return a >= DeleteActionDelete && a <= DeleteActionCascade
}

// String returns the canonical uppercase name of a, or "DELETE_ACTION(n)" for undefined values.
func (a DeleteAction) String() string {
	switch a {
	case DeleteActionUnspecified:
		return "UNSPECIFIED"
	case DeleteActionDelete:
		return "DELETE"
	case DeleteActionNoOp:
		return "NO_OP"
	case DeleteActionCascade:
		return "CASCADE"
	default:
		return "DELETE_ACTION(" + strconv.FormatUint(uint64(a), 10) + ")"
	}
}

// DeletePolicy evaluates hard-delete requests against resource targets.
// The zero value performs optional RFC 7232 strong ETag matching and is safe for
// concurrent use.
type DeletePolicy struct {
	// RequireETag rejects absent ETags on existing resources with [etag.ErrMissingETag].
	RequireETag bool
	// WeakETag switches ETag validation from strong comparison to weak comparison.
	WeakETag bool
}

// DeleteDecision holds the action decided by [CheckDelete] or [DeletePolicy.Check]
// and the parsed client [etag.ETag] (zero when omitted or when Action is [DeleteActionNoOp]).
type DeleteDecision struct {
	Action DeleteAction
	ETag   etag.ETag
}

// IsNoOp reports whether d.Action is [DeleteActionNoOp].
func (d DeleteDecision) IsNoOp() bool {
	return d.Action == DeleteActionNoOp
}

// IsCascade reports whether d.Action is [DeleteActionCascade].
func (d DeleteDecision) IsCascade() bool {
	return d.Action == DeleteActionCascade
}

// DeleteRequest captures the client-supplied flags and optional ETag of a delete or soft-delete request.
type DeleteRequest struct {
	// Force opts in to cascading deletion when non-singleton child resources exist.
	Force bool
	// AllowMissing causes deletion of an absent (or already soft-deleted) resource to succeed as a no-op.
	AllowMissing bool
	// ETag is the optional client-supplied entity tag checked against the current resource state.
	ETag string
}

// DeleteTarget describes the current server-side state of a resource evaluated by [CheckDelete].
type DeleteTarget struct {
	// ResourceName is the canonical name of the target resource, attached to structured error details.
	ResourceName string
	// Exists reports whether the resource currently exists.
	Exists bool
	// HasChildren reports whether non-singleton child resources currently exist under the target.
	HasChildren bool
	// HasSingletonChildren reports whether singleton child resources exist under the target;
	// singleton children share their parent's lifecycle and do not block deletion when Force is false.
	HasSingletonChildren bool
	// ETag is the current server-computed entity tag of the resource.
	ETag etag.ETag
}

// CheckDelete decides the hard-delete action for req against target using the
// default [DeletePolicy] (optional strong ETag matching).
func CheckDelete(req DeleteRequest, target DeleteTarget) (DeleteDecision, error) {
	return (DeletePolicy{}).Check(req, target)
}

// Check decides the hard-delete action for req against target and returns a
// [DeleteDecision] carrying the action and parsed client [etag.ETag].
//
// When target does not exist, Check returns [DeleteActionNoOp] with a zero ETag if
// req.AllowMissing is true (ignoring req.ETag even when RequireETag is true), or an
// [*aipstatus.Error] with [aipstatus.CodeNotFound] wrapping [ErrResourceNotFound] otherwise.
//
// For existing resources, req.ETag is parsed once via [etag.ParseOptional] and matched via
// [etag.Matcher]. If target.HasChildren is true and req.Force is false, Check returns
// [aipstatus.CodeFailedPrecondition] wrapping [ErrHasChildResources]; singleton children
// alone do not require Force.
func (p DeletePolicy) Check(req DeleteRequest, target DeleteTarget) (DeleteDecision, error) {
	if !target.Exists {
		if req.AllowMissing {
			return DeleteDecision{Action: DeleteActionNoOp}, nil
		}
		return DeleteDecision{}, notFoundError(target.ResourceName)
	}

	parsedETag, err := parseAndCheckETag(req.ETag, target.ETag, freshnessConfig{
		requireETag: p.RequireETag,
		weakETag:    p.WeakETag,
	})
	if err != nil {
		return DeleteDecision{}, err
	}

	if target.HasChildren && !req.Force {
		return DeleteDecision{}, hasChildrenError(target.ResourceName)
	}

	if target.HasChildren {
		return DeleteDecision{Action: DeleteActionCascade, ETag: parsedETag}, nil
	}
	return DeleteDecision{Action: DeleteActionDelete, ETag: parsedETag}, nil
}
