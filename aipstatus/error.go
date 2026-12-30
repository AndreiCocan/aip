// Package aipstatus provides immutable, validated structured API status errors
// with canonical RPC status codes, mandatory [ErrorInfo], typed standard error
// details, domain-scoped constructors, and error matching helpers.
package aipstatus

import (
	"errors"
	"fmt"
	"iter"
	"maps"
	"strings"
	"unicode/utf8"
)

const defaultDomainPrefix = "github.com/AndreiCocan/aip"

var (
	// ErrInvalidCode reports that a status code is [CodeOK] or outside the defined canonical range.
	ErrInvalidCode = errors.New("aipstatus: invalid status code")
	// ErrInvalidMessage reports that a status message is empty (when required) or contains invalid UTF-8.
	ErrInvalidMessage = errors.New("aipstatus: invalid message")
	// ErrInvalidErrorInfo reports that an [ErrorInfo] payload, domain, metadata entry, or permission-denied parameter failed validation.
	ErrInvalidErrorInfo = errors.New("aipstatus: invalid error info")
	// ErrInvalidDetail reports that an optional [Detail] payload is nil, not a supported value type, or failed validation.
	ErrInvalidDetail = errors.New("aipstatus: invalid detail")
	// ErrDuplicateDetail reports that more than one [Detail] of the same concrete type was attached to an [Error].
	ErrDuplicateDetail = errors.New("aipstatus: duplicate detail type")
)

// Options configures optional fields when constructing an [Error] via [New] or
// [PermissionDenied]. A nil [*Options] enforces all default validation rules.
type Options struct {
	// Details attaches optional structured detail payloads in insertion order after [ErrorInfo].
	Details []Detail
	// Cause attaches an internal underlying error returned by [Error.Unwrap] without appearing in [Error.Error].
	Cause error
	// Metadata supplies additional validated key-value pairs merged into [ErrorInfo.Metadata].
	Metadata map[string]string
	// AllowEmptyMessage permits constructing an [Error] with an empty or whitespace-only message.
	AllowEmptyMessage bool
	// DisableFieldViolationReasonCheck disables canonical format checks on [FieldViolation.Reason].
	DisableFieldViolationReasonCheck bool
}

// Error is an immutable structured API error consisting of a canonical error [Code],
// a developer-facing message, a mandatory [ErrorInfo], optional typed [Detail] payloads,
// and an optional internal cause error.
//
// Error values constructed via [New], [MustNew], [PermissionDenied], or [Domain]
// are safe for concurrent read access.
type Error struct {
	code    Code
	message string
	info    ErrorInfo
	details []Detail
	cause   error
}

// New validates code, message, info, and optional opts, returning an immutable [*Error].
// Passing a nil opts applies all default validation rules.
//
// New clones all mutable inputs so subsequent caller mutations cannot affect the
// returned error. It returns an error wrapping [ErrInvalidCode], [ErrInvalidMessage],
// [ErrInvalidErrorInfo], [ErrInvalidDetail], or [ErrDuplicateDetail] on validation failure.
func New(code Code, message string, info ErrorInfo, opts *Options) (*Error, error) {
	if !code.IsError() {
		return nil, fmt.Errorf("%w: %s", ErrInvalidCode, code)
	}

	var opt Options
	if opts != nil {
		opt = *opts
	}

	if !utf8.ValidString(message) {
		return nil, fmt.Errorf("%w: message must be valid UTF-8", ErrInvalidMessage)
	}
	if !opt.AllowEmptyMessage && strings.TrimSpace(message) == "" {
		return nil, fmt.Errorf("%w: message must not be empty", ErrInvalidMessage)
	}

	if err := validateErrorInfo(info); err != nil {
		return nil, err
	}

	clonedInfo, err := mergeInfoMetadata(info, opt.Metadata)
	if err != nil {
		return nil, err
	}

	clonedDetails, err := collectValidatedDetails(detailBitErrorInfo, opt.Details, opt.DisableFieldViolationReasonCheck)
	if err != nil {
		return nil, err
	}

	return &Error{
		code:    code,
		message: message,
		info:    clonedInfo,
		details: clonedDetails,
		cause:   opt.Cause,
	}, nil
}

func mergeInfoMetadata(info ErrorInfo, extra map[string]string) (ErrorInfo, error) {
	if len(extra) == 0 {
		return cloneErrorInfo(info), nil
	}
	merged := make(map[string]string, len(info.Metadata)+len(extra))
	maps.Copy(merged, info.Metadata)
	for k, v := range extra {
		if err := validateMetadataEntry(k, v); err != nil {
			return ErrorInfo{}, err
		}
		merged[k] = v
	}
	return ErrorInfo{
		Reason:   info.Reason,
		Domain:   info.Domain,
		Metadata: merged,
	}, nil
}

func collectValidatedDetails(seen uint16, details []Detail, disableFieldViolationReasonCheck bool) ([]Detail, error) {
	if len(details) == 0 {
		return nil, nil
	}
	clonedDetails := make([]Detail, 0, len(details))
	for _, d := range details {
		if d == nil {
			return nil, fmt.Errorf("%w: nil detail", ErrInvalidDetail)
		}
		bit, ok := detailBit(d)
		if !ok {
			return nil, fmt.Errorf("%w: unsupported detail type %T", ErrInvalidDetail, d)
		}
		if seen&bit != 0 {
			return nil, fmt.Errorf("%w: %T", ErrDuplicateDetail, d)
		}
		if err := validateDetail(d, disableFieldViolationReasonCheck); err != nil {
			return nil, err
		}
		seen |= bit
		clonedDetails = append(clonedDetails, cloneDetail(d))
	}
	return clonedDetails, nil
}

// MustNew calls [New] with default options and panics with the returned validation
// error if construction fails. Chain [Error.WithCause], [Error.WithDetails], or
// [Error.WithMetadata] to attach optional fields.
func MustNew(code Code, message string, info ErrorInfo) *Error {
	errVal, err := New(code, message, info, nil)
	if err != nil {
		panic(err)
	}
	return errVal
}

// PermissionDenied constructs a [CodePermissionDenied] error using the canonical
// existence-hiding message format and [ErrorInfo] reason "PERMISSION_DENIED".
//
// Metadata entries from opts (when non-nil) are validated and merged, with the
// canonical "permission" and "resource" keys always taking precedence. Permission
// and resource must be non-empty valid UTF-8, or PermissionDenied returns an error
// wrapping [ErrInvalidErrorInfo].
func PermissionDenied(domain, permission, resource string, opts *Options) (*Error, error) {
	if !isNonEmptyValidUTF8(permission) {
		return nil, fmt.Errorf("%w: permission must be non-empty valid UTF-8", ErrInvalidErrorInfo)
	}
	if !isNonEmptyValidUTF8(resource) {
		return nil, fmt.Errorf("%w: resource must be non-empty valid UTF-8", ErrInvalidErrorInfo)
	}
	message := fmt.Sprintf("Permission '%s' denied on resource '%s' (or it might not exist).", permission, resource)
	canonical := map[string]string{
		"permission": permission,
		"resource":   resource,
	}

	if opts == nil || len(opts.Metadata) == 0 {
		info := ErrorInfo{
			Reason:   "PERMISSION_DENIED",
			Domain:   domain,
			Metadata: canonical,
		}
		return New(CodePermissionDenied, message, info, opts)
	}

	merged := make(map[string]string, len(opts.Metadata)+2)
	for k, v := range opts.Metadata {
		if err := validateMetadataEntry(k, v); err != nil {
			return nil, err
		}
		merged[k] = v
	}
	merged["permission"] = permission
	merged["resource"] = resource

	optCopy := *opts
	optCopy.Metadata = nil
	info := ErrorInfo{
		Reason:   "PERMISSION_DENIED",
		Domain:   domain,
		Metadata: merged,
	}
	return New(CodePermissionDenied, message, info, &optCopy)
}

func (e *Error) mustInitialized() {
	if e == nil || !e.code.IsError() {
		panic(fmt.Errorf("%w: error must be initialized", ErrInvalidCode))
	}
}

// WithCause returns an immutable copy of e carrying cause as its internal
// unwrapped error without exposing cause in [Error.Error].
// It panics with [ErrInvalidCode] if e is nil or uninitialized.
func (e *Error) WithCause(cause error) *Error {
	e.mustInitialized()
	cloned := *e
	cloned.cause = cause
	return &cloned
}

// WithDetails returns an immutable copy of e with details validated, cloned, and
// appended in insertion order.
// It panics with [ErrInvalidCode], [ErrInvalidDetail], or [ErrDuplicateDetail]
// if e is nil or uninitialized or any detail is invalid or duplicates an existing type.
func (e *Error) WithDetails(details ...Detail) *Error {
	e.mustInitialized()
	if len(details) == 0 {
		return e
	}
	seen := detailBitErrorInfo
	for _, existing := range e.details {
		if bit, ok := detailBit(existing); ok {
			seen |= bit
		}
	}
	extra, err := collectValidatedDetails(seen, details, false)
	if err != nil {
		panic(err)
	}
	combined := make([]Detail, len(e.details)+len(extra))
	copy(combined, e.details)
	copy(combined[len(e.details):], extra)
	cloned := *e
	cloned.details = combined
	return &cloned
}

// WithMetadata returns an immutable copy of e with metadata validated and merged
// on top of [ErrorInfo.Metadata], overriding existing keys without mutating e or metadata.
// It panics with [ErrInvalidCode] or [ErrInvalidErrorInfo] if e is nil or uninitialized
// or any metadata entry is invalid.
func (e *Error) WithMetadata(metadata map[string]string) *Error {
	e.mustInitialized()
	if len(metadata) == 0 {
		return e
	}
	mergedInfo, err := mergeInfoMetadata(e.info, metadata)
	if err != nil {
		panic(err)
	}
	cloned := *e
	cloned.info = mergedInfo
	return &cloned
}

// Error returns a concise string representation of e without exposing any
// internal cause error attached via [Options.Cause].
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if !e.code.IsError() {
		return e.code.String()
	}
	header := e.code.String() + " [" + e.info.Domain + "/" + e.info.Reason + "]"
	if e.message == "" {
		return header
	}
	return header + ": " + e.message
}

// Unwrap returns the internal cause error attached via [Options.Cause], or nil.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// Is reports whether e matches target for [errors.Is].
//
// It matches another initialized [*Error] when code, domain, and reason are equal.
// Nil and uninitialized errors never match any target.
func (e *Error) Is(target error) bool {
	if e == nil || !e.code.IsError() {
		return false
	}
	switch t := target.(type) {
	case codeMatchError:
		return e.code == t.code
	case reasonMatchError:
		return e.info.Domain == t.domain && e.info.Reason == t.reason
	case *Error:
		return t != nil && t.code.IsError() &&
			e.code == t.code &&
			e.info.Domain == t.info.Domain &&
			e.info.Reason == t.info.Reason
	default:
		return false
	}
}

// Code returns the canonical status code of e, or [CodeOK] if e is nil.
func (e *Error) Code() Code {
	if e == nil {
		return CodeOK
	}
	return e.code
}

// Message returns the developer-facing message of e, or an empty string if e is nil.
func (e *Error) Message() string {
	if e == nil {
		return ""
	}
	return e.message
}

// ErrorInfo returns a defensive copy of the mandatory [ErrorInfo] attached to e.
// It returns the zero value if e is nil or uninitialized.
func (e *Error) ErrorInfo() ErrorInfo {
	if e == nil || !e.code.IsError() {
		return ErrorInfo{}
	}
	return cloneErrorInfo(e.info)
}

// Details returns an iterator yielding defensive copies of every [Detail] attached to e,
// starting with [ErrorInfo] followed by optional details in insertion order.
// It yields no elements if e is nil or uninitialized.
func (e *Error) Details() iter.Seq[Detail] {
	return func(yield func(Detail) bool) {
		if e == nil || !e.code.IsError() {
			return
		}
		if !yield(cloneErrorInfo(e.info)) {
			return
		}
		for _, d := range e.details {
			if !yield(cloneDetail(d)) {
				return
			}
		}
	}
}

type codeMatchError struct {
	code Code
}

func (m codeMatchError) Error() string {
	return "aipstatus: code " + m.code.String()
}

var codeMatchers = [17]error{
	CodeOK:                 codeMatchError{code: CodeOK},
	CodeCancelled:          codeMatchError{code: CodeCancelled},
	CodeUnknown:            codeMatchError{code: CodeUnknown},
	CodeInvalidArgument:    codeMatchError{code: CodeInvalidArgument},
	CodeDeadlineExceeded:   codeMatchError{code: CodeDeadlineExceeded},
	CodeNotFound:           codeMatchError{code: CodeNotFound},
	CodeAlreadyExists:      codeMatchError{code: CodeAlreadyExists},
	CodePermissionDenied:   codeMatchError{code: CodePermissionDenied},
	CodeResourceExhausted:  codeMatchError{code: CodeResourceExhausted},
	CodeFailedPrecondition: codeMatchError{code: CodeFailedPrecondition},
	CodeAborted:            codeMatchError{code: CodeAborted},
	CodeOutOfRange:         codeMatchError{code: CodeOutOfRange},
	CodeUnimplemented:      codeMatchError{code: CodeUnimplemented},
	CodeInternal:           codeMatchError{code: CodeInternal},
	CodeUnavailable:        codeMatchError{code: CodeUnavailable},
	CodeDataLoss:           codeMatchError{code: CodeDataLoss},
	CodeUnauthenticated:    codeMatchError{code: CodeUnauthenticated},
}

type reasonMatchError struct {
	domain string
	reason string
}

func (m reasonMatchError) Error() string {
	return "aipstatus: reason " + m.domain + "/" + m.reason
}

func matchCode(code Code) error {
	if code.Valid() {
		return codeMatchers[code]
	}
	return codeMatchError{code: code}
}

func matchReason(domain, reason string) error {
	return reasonMatchError{domain: domain, reason: reason}
}

// IsCode reports whether err or any error in its unwrap chain is an initialized
// [*Error] carrying code. It returns false when err is nil or code is not an error code.
func IsCode(err error, code Code) bool {
	if err == nil || !code.IsError() {
		return false
	}
	if statusErr, ok := any(err).(*Error); ok {
		if statusErr == nil {
			return false
		}
		if statusErr.code == code {
			return true
		}
		if statusErr.cause == nil {
			return false
		}
		return errors.Is(statusErr.cause, matchCode(code))
	}
	return errors.Is(err, matchCode(code))
}

// IsReason reports whether err or any error in its unwrap chain is an initialized
// [*Error] carrying the exact domain and reason pair. It returns false when err
// is nil or either domain or reason is empty.
func IsReason(err error, domain, reason string) bool {
	if err == nil || domain == "" || reason == "" {
		return false
	}
	if statusErr, ok := any(err).(*Error); ok {
		if statusErr == nil {
			return false
		}
		if statusErr.code.IsError() && statusErr.info.Domain == domain && statusErr.info.Reason == reason {
			return true
		}
		if statusErr.cause == nil {
			return false
		}
		return errors.Is(statusErr.cause, matchReason(domain, reason))
	}
	return errors.Is(err, matchReason(domain, reason))
}

// WithField returns an immutable copy of the initialized [*Error] inside err with a
// [BadRequest] detail targeting field appended when no [BadRequest] detail is present.
//
// If err is nil, field is blank or invalid UTF-8, err contains no initialized [*Error],
// or the error already carries a [BadRequest] detail, WithField returns err unchanged.
func WithField(err error, field string) error {
	if err == nil || !isNonEmptyValidUTF8(field) {
		return err
	}
	statusErr, ok := FromError(err)
	if !ok {
		return err
	}
	for _, d := range statusErr.details {
		if _, has := d.(BadRequest); has {
			return err
		}
	}
	desc := statusErr.message
	if strings.TrimSpace(desc) == "" {
		desc = statusErr.info.Reason
	}
	badReq := BadRequest{
		FieldViolations: []FieldViolation{
			{
				Field:       field,
				Description: desc,
				Reason:      statusErr.info.Reason,
			},
		},
	}
	details := make([]Detail, len(statusErr.details)+1)
	copy(details, statusErr.details)
	details[len(statusErr.details)] = badReq
	cloned := *statusErr
	cloned.details = details
	return &cloned
}

// WithDomain returns a shallow-cloned immutable [*Error] whose [ErrorInfo.Domain]
// is set to domain, preserving code, message, reason, metadata, details, and cause.
//
// If err is nil, domain is not valid printable non-whitespace ASCII, err does not
// contain an initialized [*Error], or the domain already equals domain, WithDomain
// returns err unchanged.
func WithDomain(err error, domain string) error {
	if err == nil || !isValidDomain(domain) {
		return err
	}
	statusErr, ok := FromError(err)
	if !ok || statusErr.info.Domain == domain {
		return err
	}
	cloned := *statusErr
	cloned.info.Domain = domain
	return &cloned
}

// RewriteDefaultDomain rewrites [ErrorInfo.Domain] to domain only when err
// contains an initialized [*Error] carrying a default library domain
// ("github.com/AndreiCocan/aip" or a subpackage under that prefix).
//
// Errors with explicit non-default domains, invalid replacement domains, nil
// errors, and non-status errors are returned unchanged.
func RewriteDefaultDomain(err error, domain string) error {
	if err == nil || !isValidDomain(domain) {
		return err
	}
	statusErr, ok := FromError(err)
	if !ok || !isDefaultDomain(statusErr.info.Domain) || statusErr.info.Domain == domain {
		return err
	}
	cloned := *statusErr
	cloned.info.Domain = domain
	return &cloned
}

func isDefaultDomain(domain string) bool {
	return domain == defaultDomainPrefix || strings.HasPrefix(domain, defaultDomainPrefix+"/")
}

// FromError extracts the first initialized [*Error] from err using [errors.As].
// It skips nil and uninitialized zero-value [*Error] nodes and returns (nil, false)
// when err contains no initialized [*Error].
func FromError(err error) (*Error, bool) {
	if err == nil {
		return nil, false
	}
	if statusErr, ok := any(err).(*Error); ok {
		if statusErr != nil && statusErr.code.IsError() {
			return statusErr, true
		}
		return nil, false
	}
	var statusErr *Error
	if !errors.As(err, &statusErr) {
		return nil, false
	}
	if statusErr != nil && statusErr.code.IsError() {
		return statusErr, true
	}
	return findInitializedError(err)
}

func findInitializedError(err error) (*Error, bool) {
	for err != nil {
		if statusErr, ok := matchInitializedNode(err); ok {
			return statusErr, true
		}
		if multi, ok := any(err).(interface{ Unwrap() []error }); ok {
			for _, child := range multi.Unwrap() {
				if statusErr, ok := findInitializedError(child); ok {
					return statusErr, true
				}
			}
			return nil, false
		}
		err = errors.Unwrap(err)
	}
	return nil, false
}

func matchInitializedNode(err error) (*Error, bool) {
	if statusErr, ok := any(err).(*Error); ok {
		if statusErr != nil && statusErr.code.IsError() {
			return statusErr, true
		}
		return nil, false
	}
	if x, ok := err.(interface{ As(any) bool }); ok {
		var statusErr *Error
		if x.As(&statusErr) && statusErr != nil && statusErr.code.IsError() {
			return statusErr, true
		}
	}
	return nil, false
}

// CodeOf returns the canonical status code for err.
// It returns [CodeOK] for nil, the error code when err contains an initialized [*Error],
// and [CodeUnknown] for all other errors.
func CodeOf(err error) Code {
	if err == nil {
		return CodeOK
	}
	if statusErr, ok := FromError(err); ok {
		return statusErr.code
	}
	return CodeUnknown
}

// DetailAs extracts a defensive copy of the first attached detail of concrete type T
// from err. T must be a concrete detail value struct type (not a pointer).
// It returns the zero value of T and false if err contains no initialized [*Error]
// or no detail of type T.
func DetailAs[T Detail](err error) (T, bool) {
	var zero T
	statusErr, ok := FromError(err)
	if !ok {
		return zero, false
	}
	if _, ok := any(statusErr.info).(T); ok {
		cloned, ok := any(cloneErrorInfo(statusErr.info)).(T)
		return cloned, ok
	}
	for _, d := range statusErr.details {
		if _, ok := d.(T); ok {
			cloned, ok := cloneDetail(d).(T)
			return cloned, ok
		}
	}
	return zero, false
}
