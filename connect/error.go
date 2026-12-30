package aipconnect

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/AndreiCocan/aip/aipstatus"
	aipproto "github.com/AndreiCocan/aip/proto"
)

const (
	// DefaultErrorDomain is the default [aipstatus.ErrorInfo] domain attached to structured errors produced by this package.
	DefaultErrorDomain = "github.com/AndreiCocan/aip/connect"

	// HeaderFieldMask is the default header name used for side-channel partial-response field masks.
	HeaderFieldMask = "X-Goog-FieldMask"
	// HeaderAcceptLanguage is the canonical Accept-Language header name.
	HeaderAcceptLanguage = "Accept-Language"

	// DefaultMaxFieldMaskLength is the default maximum byte length accepted for an extracted side-channel field mask.
	DefaultMaxFieldMaskLength = 8192

	// ReasonInvalidUTF8 is the [aipstatus.ErrorInfo] reason used when header input contains invalid UTF-8 bytes.
	ReasonInvalidUTF8 = "INVALID_UTF8"
	// ReasonFieldMaskTooLong is the [aipstatus.ErrorInfo] reason used when a field mask exceeds the maximum byte length.
	ReasonFieldMaskTooLong = "FIELD_MASK_TOO_LONG"
	// ReasonInternal is the [aipstatus.ErrorInfo] reason used for fallback internal server errors.
	ReasonInternal = "INTERNAL_ERROR"
	// ReasonCancelled is the [aipstatus.ErrorInfo] reason used for fallback cancelled request errors.
	ReasonCancelled = "REQUEST_CANCELLED"
	// ReasonDeadlineExceeded is the [aipstatus.ErrorInfo] reason used for fallback deadline-exceeded errors.
	ReasonDeadlineExceeded = "DEADLINE_EXCEEDED"

	typeNameDebugInfo = "google.rpc.DebugInfo"
)

var (
	// ErrInvalidOption reports that a configuration option or required argument is invalid or nil.
	ErrInvalidOption = errors.New("aipconnect: invalid option")
	// ErrInvalidStatus reports that an error, Connect error code, or detail payload is nil, malformed, or out of range.
	ErrInvalidStatus = errors.New("aipconnect: invalid status")
	// ErrMissingErrorInfo reports that a [*connect.Error] does not contain a google.rpc.ErrorInfo detail.
	ErrMissingErrorInfo = errors.New("aipconnect: missing error info")
	// ErrUnsupportedDetail reports that a detail payload is not one of the ten standard google.rpc error detail types.
	ErrUnsupportedDetail = errors.New("aipconnect: unsupported detail")
	// ErrDuplicateDetail reports that a [*connect.Error] contains more than one detail of the same message type.
	ErrDuplicateDetail = errors.New("aipconnect: duplicate detail")
	// ErrInvalidUTF8 reports that header input contains invalid UTF-8 bytes.
	ErrInvalidUTF8 = errors.New("aipconnect: invalid UTF-8")
	// ErrFieldMaskTooLong reports that an extracted field mask exceeds the configured maximum byte length.
	ErrFieldMaskTooLong = errors.New("aipconnect: field mask exceeds maximum length")
)

// ErrorOptions configures [ToError] and [InterceptorConfig.Errors].
// A nil pointer or zero value uses [DefaultErrorDomain] for fallback errors,
// preserves locally authored [*connect.Error] values, blocks remote
// [*connect.Error] pass-through, preserves [aipstatus.DebugInfo], and maps
// unknown errors safely without exposing raw error text.
type ErrorOptions struct {
	// Domain rewrites default aip library error domains to this value via
	// [aipstatus.RewriteDefaultDomain] (leaving explicit caller domains and
	// preserved local [*connect.Error] values unchanged) and sets the error
	// domain for fallback cancelled, deadline-exceeded, and internal errors.
	// In [NewServerInterceptor], a non-nil zero-value [*aipstatus.Domain] fails
	// validation with [ErrInvalidOption].
	Domain *aipstatus.Domain
	// StripDebugInfo omits any [aipstatus.DebugInfo] or google.rpc.DebugInfo detail
	// from converted or preserved errors.
	StripDebugInfo bool
	// FallbackMapper maps errors that do not carry an outer initialized
	// [*aipstatus.Error] and are not preserved local [*connect.Error] values.
	// If nil or if it returns nil or an uninitialized error, safe default mapping applies.
	FallbackMapper func(error) *aipstatus.Error
	// NormalizeForeignErrors routes locally authored [*connect.Error] values
	// through FallbackMapper or safe default mapping instead of passing them through.
	NormalizeForeignErrors bool
}

// DecodeErrorOptions configures [FromError].
// A nil pointer or zero value rejects unrecognized detail types and applies
// default [aipstatus.New] validation rules.
type DecodeErrorOptions struct {
	// IgnoreUnknownDetails skips unrecognized detail message types instead of
	// returning [ErrUnsupportedDetail]. Duplicate unknown detail types still fail
	// with [ErrDuplicateDetail].
	IgnoreUnknownDetails bool
	// StatusOptions forwards additional [aipstatus.Options] to [aipstatus.New]
	// when constructing the decoded [*aipstatus.Error].
	StatusOptions aipstatus.Options
}

func hasStatusErrorOptions(o aipstatus.Options) bool {
	return len(o.Details) > 0 ||
		o.Cause != nil ||
		len(o.Metadata) > 0 ||
		o.AllowEmptyMessage ||
		o.DisableFieldViolationReasonCheck
}

func newFieldError(field, reason string, cause error, message string, metadata map[string]string) error {
	info := aipstatus.ErrorInfo{
		Reason:   reason,
		Domain:   DefaultErrorDomain,
		Metadata: metadata,
	}
	err := aipstatus.MustNew(aipstatus.CodeInvalidArgument, message, info).WithCause(cause)
	if field == "" {
		return err
	}
	return err.WithDetails(aipstatus.BadRequest{
		FieldViolations: []aipstatus.FieldViolation{
			{Field: field, Description: message, Reason: reason},
		},
	})
}

type toErrorConfig struct {
	domain                 string
	stripDebugInfo         bool
	fallbackMapper         func(error) *aipstatus.Error
	normalizeForeignErrors bool
}

func (c toErrorConfig) effectiveFallbackDomain() string {
	return cmp.Or(c.domain, DefaultErrorDomain)
}

func buildToErrorConfigFromOption(opt ErrorOptions) (toErrorConfig, error) {
	var cfg toErrorConfig
	if opt.Domain != nil {
		if opt.Domain.String() == "" {
			return toErrorConfig{}, fmt.Errorf("%w: error domain must not be empty", ErrInvalidOption)
		}
		cfg.domain = opt.Domain.String()
	}
	cfg.stripDebugInfo = opt.StripDebugInfo
	cfg.fallbackMapper = opt.FallbackMapper
	cfg.normalizeForeignErrors = opt.NormalizeForeignErrors
	return cfg, nil
}

// ToCode converts a canonical non-OK [aipstatus.Code] to its corresponding
// [connect.Code]. [aipstatus.CodeOK] and values outside the defined canonical
// error range map to [connect.CodeUnknown].
func ToCode(c aipstatus.Code) connect.Code {
	switch c {
	case aipstatus.CodeCancelled:
		return connect.CodeCanceled
	case aipstatus.CodeUnknown:
		return connect.CodeUnknown
	case aipstatus.CodeInvalidArgument:
		return connect.CodeInvalidArgument
	case aipstatus.CodeDeadlineExceeded:
		return connect.CodeDeadlineExceeded
	case aipstatus.CodeNotFound:
		return connect.CodeNotFound
	case aipstatus.CodeAlreadyExists:
		return connect.CodeAlreadyExists
	case aipstatus.CodePermissionDenied:
		return connect.CodePermissionDenied
	case aipstatus.CodeResourceExhausted:
		return connect.CodeResourceExhausted
	case aipstatus.CodeFailedPrecondition:
		return connect.CodeFailedPrecondition
	case aipstatus.CodeAborted:
		return connect.CodeAborted
	case aipstatus.CodeOutOfRange:
		return connect.CodeOutOfRange
	case aipstatus.CodeUnimplemented:
		return connect.CodeUnimplemented
	case aipstatus.CodeInternal:
		return connect.CodeInternal
	case aipstatus.CodeUnavailable:
		return connect.CodeUnavailable
	case aipstatus.CodeDataLoss:
		return connect.CodeDataLoss
	case aipstatus.CodeUnauthenticated:
		return connect.CodeUnauthenticated
	default:
		return connect.CodeUnknown
	}
}

// FromCode converts a canonical [connect.Code] to its corresponding
// [aipstatus.Code]. Zero and out-of-range codes map to [aipstatus.CodeUnknown].
func FromCode(c connect.Code) aipstatus.Code {
	switch c {
	case connect.CodeCanceled:
		return aipstatus.CodeCancelled
	case connect.CodeUnknown:
		return aipstatus.CodeUnknown
	case connect.CodeInvalidArgument:
		return aipstatus.CodeInvalidArgument
	case connect.CodeDeadlineExceeded:
		return aipstatus.CodeDeadlineExceeded
	case connect.CodeNotFound:
		return aipstatus.CodeNotFound
	case connect.CodeAlreadyExists:
		return aipstatus.CodeAlreadyExists
	case connect.CodePermissionDenied:
		return aipstatus.CodePermissionDenied
	case connect.CodeResourceExhausted:
		return aipstatus.CodeResourceExhausted
	case connect.CodeFailedPrecondition:
		return aipstatus.CodeFailedPrecondition
	case connect.CodeAborted:
		return aipstatus.CodeAborted
	case connect.CodeOutOfRange:
		return aipstatus.CodeOutOfRange
	case connect.CodeUnimplemented:
		return aipstatus.CodeUnimplemented
	case connect.CodeInternal:
		return aipstatus.CodeInternal
	case connect.CodeUnavailable:
		return aipstatus.CodeUnavailable
	case connect.CodeDataLoss:
		return aipstatus.CodeDataLoss
	case connect.CodeUnauthenticated:
		return aipstatus.CodeUnauthenticated
	default:
		return aipstatus.CodeUnknown
	}
}

func isValidConnectCode(c connect.Code) bool {
	return c >= connect.CodeCanceled && c <= connect.CodeUnauthenticated
}

// ToError converts err into a locally authored [*connect.Error] carrying standard
// protobuf error details suitable for Connect, gRPC, gRPC-Web, and Vanguard.
//
// A nil err returns nil. If err contains an outer initialized [*aipstatus.Error],
// its code, message, and standard details are packed into the returned
// [*connect.Error] with unprefixed protobuf full type names (rewriting
// library-default domains when [ErrorOptions.Domain] is set). Locally authored
// [*connect.Error] values are preserved by default (stripping
// google.rpc.DebugInfo when [ErrorOptions.StripDebugInfo] is true) unless
// [ErrorOptions.NormalizeForeignErrors] is true. Remote [*connect.Error]
// values are never passed through as client-facing errors (even when their local
// cause wraps [context.Canceled] or [context.DeadlineExceeded]), and instead run
// through [ErrorOptions.FallbackMapper] before falling back to a generic internal
// error with err attached as the local cause.
func ToError(err error, opts *ErrorOptions) *connect.Error {
	if err == nil {
		return nil
	}
	var cfg toErrorConfig
	if opts != nil {
		if opts.Domain != nil {
			cfg.domain = opts.Domain.String()
		}
		cfg.stripDebugInfo = opts.StripDebugInfo
		cfg.fallbackMapper = opts.FallbackMapper
		cfg.normalizeForeignErrors = opts.NormalizeForeignErrors
	}
	return toErrorOrFallback(err, &cfg)
}

func toErrorOrFallback(err error, cfg *toErrorConfig) *connect.Error {
	cerr, convErr := toErrorWithConfig(err, cfg)
	if convErr == nil {
		return cerr
	}
	statusErr := aipstatus.MustNew(
		aipstatus.CodeInternal,
		"Internal server error.",
		aipstatus.ErrorInfo{
			Reason: ReasonInternal,
			Domain: cfg.effectiveFallbackDomain(),
		},
	).WithCause(err)
	fallback, _ := statusToConnectError(statusErr, statusErr, cfg.stripDebugInfo)
	return fallback
}

func applyDefaultErrorDomain(statusErr *aipstatus.Error, domain string) *aipstatus.Error {
	if domain == "" {
		return statusErr
	}
	if rewritten, ok := aipstatus.FromError(aipstatus.RewriteDefaultDomain(statusErr, domain)); ok {
		return rewritten
	}
	return statusErr
}

func toErrorWithConfig(err error, cfg *toErrorConfig) (*connect.Error, error) {
	if statusErr, ok := findOuterStatusError(err); ok {
		rewritten := applyDefaultErrorDomain(statusErr, cfg.domain)
		cause := err
		if rewritten != statusErr {
			if any(err) == any(statusErr) {
				cause = rewritten
			} else {
				cause = errors.Join(rewritten, err)
			}
		}
		return statusToConnectError(rewritten, cause, cfg.stripDebugInfo)
	}

	cerr, hasRemote := findOuterConnectError(err)
	if hasRemote {
		return mapFallbackConnectError(err, true, cfg)
	}
	if cerr != nil && !cfg.normalizeForeignErrors {
		return preserveLocalConnectError(cerr, cfg.stripDebugInfo), nil
	}

	return mapFallbackConnectError(err, false, cfg)
}

func mapFallbackConnectError(err error, isRemote bool, cfg *toErrorConfig) (*connect.Error, error) {
	if cerr, ok, convErr := mapWithFallbackMapper(err, cfg); ok || convErr != nil {
		return cerr, convErr
	}

	domain := cfg.effectiveFallbackDomain()
	var statusErr *aipstatus.Error
	switch {
	case !isRemote && errors.Is(err, context.Canceled):
		statusErr = aipstatus.MustNew(
			aipstatus.CodeCancelled,
			"Request was cancelled.",
			aipstatus.ErrorInfo{Reason: ReasonCancelled, Domain: domain},
		).WithCause(err)
	case !isRemote && errors.Is(err, context.DeadlineExceeded):
		statusErr = aipstatus.MustNew(
			aipstatus.CodeDeadlineExceeded,
			"Request deadline exceeded.",
			aipstatus.ErrorInfo{Reason: ReasonDeadlineExceeded, Domain: domain},
		).WithCause(err)
	default:
		statusErr = aipstatus.MustNew(
			aipstatus.CodeInternal,
			"Internal server error.",
			aipstatus.ErrorInfo{Reason: ReasonInternal, Domain: domain},
		).WithCause(err)
	}
	return statusToConnectError(statusErr, statusErr, cfg.stripDebugInfo)
}

func mapWithFallbackMapper(err error, cfg *toErrorConfig) (*connect.Error, bool, error) {
	if cfg.fallbackMapper == nil {
		return nil, false, nil
	}
	mapped := cfg.fallbackMapper(err)
	if mapped == nil || !mapped.Code().IsError() {
		return nil, false, nil
	}
	mapped = applyDefaultErrorDomain(mapped, cfg.domain)
	cause := error(mapped)
	if mapped.Unwrap() == nil {
		cause = err
	}
	cerr, convErr := statusToConnectError(mapped, cause, cfg.stripDebugInfo)
	if convErr != nil {
		return nil, false, convErr
	}
	return cerr, true, nil
}

func statusToConnectError(statusErr *aipstatus.Error, cause error, stripDebugInfo bool) (*connect.Error, error) {
	if statusErr == nil || !statusErr.Code().IsError() {
		return nil, fmt.Errorf("%w: error must be a non-nil initialized status error", ErrInvalidStatus)
	}
	cerr := connect.NewError(ToCode(statusErr.Code()), statusErr.Message())
	for d := range statusErr.Details() {
		if stripDebugInfo {
			if _, isDebug := d.(aipstatus.DebugInfo); isDebug {
				continue
			}
		}
		msg, err := aipproto.ToDetailProto(d)
		if err != nil {
			return nil, wrapProtoError(err)
		}
		detail, err := connectproto.NewErrorDetail(msg)
		if err != nil {
			return nil, fmt.Errorf("%w: pack detail %T: %w", ErrInvalidStatus, d, err)
		}
		cerr = cerr.WithDetail(detail)
	}
	if cause != nil {
		cerr = cerr.WithCause(cause)
	}
	return cerr, nil
}

func preserveLocalConnectError(cerr *connect.Error, stripDebugInfo bool) *connect.Error {
	if !stripDebugInfo {
		return cerr
	}
	details := cerr.Details()
	if !slices.ContainsFunc(details, isDebugInfoDetail) {
		return cerr
	}
	filtered := connect.NewError(cerr.Code(), cerr.Message())
	for _, d := range details {
		if d == nil || isDebugInfoDetail(d) {
			continue
		}
		filtered = filtered.WithDetail(d)
	}
	if cause := cerr.Unwrap(); cause != nil {
		filtered = filtered.WithCause(cause)
	}
	return filtered
}

func isDebugInfoDetail(d *connect.ErrorDetail) bool {
	if d == nil {
		return false
	}
	return d.Type == typeNameDebugInfo || strings.HasSuffix(d.Type, "/"+typeNameDebugInfo)
}

func findOuterStatusError(err error) (*aipstatus.Error, bool) {
	for err != nil {
		if hasNonNilConnectNode(err) {
			return nil, false
		}
		if se, ok := matchStatusNode(err); ok {
			return se, true
		}
		if multi, ok := any(err).(interface{ Unwrap() []error }); ok {
			for _, child := range multi.Unwrap() {
				if se, ok := findOuterStatusError(child); ok {
					return se, true
				}
			}
			return nil, false
		}
		err = errors.Unwrap(err)
	}
	return nil, false
}

func hasNonNilConnectNode(err error) bool {
	ce, ok := matchConnectNode(err)
	return ok && ce != nil
}

func findOuterConnectError(err error) (local *connect.Error, hasRemote bool) {
	for err != nil {
		if ce, ok := matchConnectNode(err); ok {
			if ce != nil {
				if ce.IsRemote() {
					return nil, true
				}
				return ce, false
			}
			return nil, false
		}
		if multi, ok := any(err).(interface{ Unwrap() []error }); ok {
			var firstLocal *connect.Error
			for _, child := range multi.Unwrap() {
				c, remote := findOuterConnectError(child)
				if remote {
					return nil, true
				}
				if c != nil && firstLocal == nil {
					firstLocal = c
				}
			}
			return firstLocal, false
		}
		err = errors.Unwrap(err)
	}
	return nil, false
}

func matchStatusNode(err error) (*aipstatus.Error, bool) {
	if se, ok := any(err).(*aipstatus.Error); ok {
		if se != nil && se.Code().IsError() {
			return se, true
		}
		return nil, false
	}
	if x, ok := any(err).(interface{ As(any) bool }); ok {
		var se *aipstatus.Error
		if x.As(&se) && se != nil && se.Code().IsError() {
			return se, true
		}
	}
	return nil, false
}

func matchConnectNode(err error) (*connect.Error, bool) {
	if ce, ok := any(err).(*connect.Error); ok {
		return ce, true
	}
	if x, ok := any(err).(interface{ As(any) bool }); ok {
		var ce *connect.Error
		if x.As(&ce) {
			return ce, true
		}
	}
	return nil, false
}

// FromError validates and decodes a [*connect.Error] into an immutable
// [*aipstatus.Error].
//
// It rejects nil, non-[*connect.Error], typed-nil, out-of-range codes,
// nil or empty detail types, and malformed protobuf payloads ([ErrInvalidStatus]),
// duplicate detail message types including unknown types ([ErrDuplicateDetail]),
// unrecognized detail types unless [DecodeErrorOptions.IgnoreUnknownDetails] is
// true ([ErrUnsupportedDetail]), and errors lacking google.rpc.ErrorInfo
// ([ErrMissingErrorInfo]). Errors originating from protobuf status decoding wrap
// both the matching aipconnect sentinel and the underlying aipproto sentinel.
func FromError(err error, opts *DecodeErrorOptions) (*aipstatus.Error, error) {
	if err == nil {
		return nil, fmt.Errorf("%w: error must not be nil", ErrInvalidStatus)
	}
	var opt DecodeErrorOptions
	if opts != nil {
		opt = *opts
	}
	var cerr *connect.Error
	if !errors.As(err, &cerr) || cerr == nil {
		return nil, fmt.Errorf("%w: error must wrap a non-nil *connect.Error", ErrInvalidStatus)
	}

	if !isValidConnectCode(cerr.Code()) {
		return nil, fmt.Errorf("%w: invalid connect error code %s", ErrInvalidStatus, cerr.Code())
	}
	code := FromCode(cerr.Code())

	rawDetails := cerr.Details()
	details := make([]*anypb.Any, len(rawDetails))
	for i, d := range rawDetails {
		if d == nil {
			return nil, fmt.Errorf("%w: detail at index %d must not be nil", ErrInvalidStatus, i)
		}
		if d.Type == "" {
			return nil, fmt.Errorf("%w: detail at index %d must have a non-empty type", ErrInvalidStatus, i)
		}
		details[i] = connectproto.ErrorDetailToAny(d)
	}

	st := &statuspb.Status{
		Code:    int32(code),
		Message: cerr.Message(),
		Details: details,
	}

	var (
		statusErr *aipstatus.Error
		convErr   error
	)
	if !opt.IgnoreUnknownDetails && !hasStatusErrorOptions(opt.StatusOptions) {
		statusErr, convErr = aipproto.FromStatus(st, nil)
	} else {
		statusErr, convErr = aipproto.FromStatus(st, &aipproto.StatusOptions{
			IgnoreUnknownDetails: opt.IgnoreUnknownDetails,
			ErrorOptions:         opt.StatusOptions,
		})
	}
	if convErr != nil {
		return nil, wrapProtoError(convErr)
	}
	return statusErr, nil
}

func wrapProtoError(err error) error {
	switch {
	case errors.Is(err, aipproto.ErrInvalidStatus):
		return fmt.Errorf("%w: %w", ErrInvalidStatus, err)
	case errors.Is(err, aipproto.ErrMissingErrorInfo):
		return fmt.Errorf("%w: %w", ErrMissingErrorInfo, err)
	case errors.Is(err, aipproto.ErrUnsupportedDetail):
		return fmt.Errorf("%w: %w", ErrUnsupportedDetail, err)
	case errors.Is(err, aipproto.ErrDuplicateDetail):
		return fmt.Errorf("%w: %w", ErrDuplicateDetail, err)
	default:
		return err
	}
}
