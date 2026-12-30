package aipstatus

import "fmt"

// Domain is an immutable error factory bound to a validated service error domain.
//
// Domain values constructed via [NewDomain] or [MustNewDomain] are safe for
// concurrent use. Calling any builder method on a nil or zero-value [*Domain]
// panics with an error wrapping [ErrInvalidErrorInfo].
type Domain struct {
	name string
}

// NewDomain validates domain as non-empty printable non-whitespace ASCII and
// returns a reusable [*Domain] error factory.
// It returns an error wrapping [ErrInvalidErrorInfo] if domain is invalid.
func NewDomain(domain string) (*Domain, error) {
	if !isValidDomain(domain) {
		return nil, fmt.Errorf("%w: domain %q must be non-empty printable non-whitespace ASCII", ErrInvalidErrorInfo, domain)
	}
	return &Domain{name: domain}, nil
}

// MustNewDomain calls [NewDomain] and panics with the returned validation error
// if domain is invalid.
func MustNewDomain(domain string) *Domain {
	d, err := NewDomain(domain)
	if err != nil {
		panic(err)
	}
	return d
}

// String returns the validated domain string, or an empty string if d is nil or zero.
func (d *Domain) String() string {
	if d == nil {
		return ""
	}
	return d.name
}

func (d *Domain) mustName() string {
	if d == nil || d.name == "" {
		panic(fmt.Errorf("%w: domain must not be empty", ErrInvalidErrorInfo))
	}
	return d.name
}

// New constructs an [*Error] with code, reason, and message bound to d.
// Chain [Error.WithCause], [Error.WithDetails], or [Error.WithMetadata] to attach optional fields.
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) New(code Code, reason, message string) *Error {
	return MustNew(code, message, ErrorInfo{Reason: reason, Domain: d.mustName()})
}

// NotFound constructs a [CodeNotFound] error bound to d.
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) NotFound(reason, message string) *Error {
	return d.New(CodeNotFound, reason, message)
}

// InvalidArgument constructs a [CodeInvalidArgument] error bound to d.
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) InvalidArgument(reason, message string) *Error {
	return d.New(CodeInvalidArgument, reason, message)
}

// AlreadyExists constructs a [CodeAlreadyExists] error bound to d.
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) AlreadyExists(reason, message string) *Error {
	return d.New(CodeAlreadyExists, reason, message)
}

// FailedPrecondition constructs a [CodeFailedPrecondition] error bound to d.
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) FailedPrecondition(reason, message string) *Error {
	return d.New(CodeFailedPrecondition, reason, message)
}

// Aborted constructs a [CodeAborted] error bound to d.
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) Aborted(reason, message string) *Error {
	return d.New(CodeAborted, reason, message)
}

// PermissionDenied constructs a [CodePermissionDenied] error bound to d via [PermissionDenied].
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) PermissionDenied(permission, resource string) *Error {
	statusErr, err := PermissionDenied(d.mustName(), permission, resource, nil)
	if err != nil {
		panic(err)
	}
	return statusErr
}

// ResourceExhausted constructs a [CodeResourceExhausted] error bound to d.
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) ResourceExhausted(reason, message string) *Error {
	return d.New(CodeResourceExhausted, reason, message)
}

// Unauthenticated constructs a [CodeUnauthenticated] error bound to d.
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) Unauthenticated(reason, message string) *Error {
	return d.New(CodeUnauthenticated, reason, message)
}

// Internal constructs a [CodeInternal] error bound to d.
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) Internal(reason, message string) *Error {
	return d.New(CodeInternal, reason, message)
}

// Unavailable constructs a [CodeUnavailable] error bound to d.
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) Unavailable(reason, message string) *Error {
	return d.New(CodeUnavailable, reason, message)
}

// FieldError constructs a [CodeInvalidArgument] error bound to d with a
// [BadRequest] detail containing a single [FieldViolation] for field, message,
// and reason.
//
// It panics with the underlying validation error if d is nil or zero or any argument is invalid.
func (d *Domain) FieldError(reason, field, message string) *Error {
	domain := d.mustName()
	badReq := BadRequest{
		FieldViolations: []FieldViolation{
			{
				Field:       field,
				Description: message,
				Reason:      reason,
			},
		},
	}
	statusErr, err := New(
		CodeInvalidArgument,
		message,
		ErrorInfo{Reason: reason, Domain: domain},
		&Options{Details: []Detail{badReq}},
	)
	if err != nil {
		panic(err)
	}
	return statusErr
}
