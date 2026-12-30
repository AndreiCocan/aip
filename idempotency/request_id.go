// Package idempotency provides request-ID parsing, payload fingerprinting,
// lease-fenced idempotent execution via [Runner], [Run], and [Store], an
// in-memory [MemoryStore], and validate-only dry-run helpers.
//
// [RequestID] and [RecordKey] are comparable, immutable value types safe for
// concurrent read access. [Runner] and [MemoryStore] are safe for concurrent
// use by multiple goroutines.
//
// Invalid configuration options, lease-fencing failures, and codec errors
// return plain errors wrapping [ErrInvalidOption], [ErrLeaseLost], or
// [ErrCodec]. Client validation errors return structured [*aipstatus.Error]
// values with [aipstatus.CodeInvalidArgument], and duplicate in-flight
// rejections return [*aipstatus.Error] values with [aipstatus.CodeAborted]
// matching [ErrRequestInFlight].
package idempotency

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/values"
)

const (
	// DefaultErrorDomain is the default [aipstatus.ErrorInfo] domain attached to structured errors.
	DefaultErrorDomain = "github.com/AndreiCocan/aip/idempotency"
	// DefaultTTL is the default retention lifetime of completed or persisted-failure idempotency records.
	DefaultTTL = 24 * time.Hour
	// DefaultLeaseTTL is the default lease duration granted to an in-flight execution before takeover is allowed.
	DefaultLeaseTTL = 30 * time.Second
	// DefaultMaxRequestIDLength is the default maximum byte length accepted by [RequestIDParser.Parse].
	DefaultMaxRequestIDLength = 128

	// ReasonInvalidUTF8 is the [aipstatus.ErrorInfo] reason used when a request ID contains invalid UTF-8 bytes.
	ReasonInvalidUTF8 = "INVALID_UTF8"
	// ReasonInvalidRequestID is the [aipstatus.ErrorInfo] reason used when a request ID violates format or length rules.
	ReasonInvalidRequestID = "INVALID_REQUEST_ID"
	// ReasonMissingRequestID is the [aipstatus.ErrorInfo] reason used when a required request ID is absent.
	ReasonMissingRequestID = "MISSING_REQUEST_ID"
	// ReasonFingerprintMismatch is the [aipstatus.ErrorInfo] reason used when a retried request ID carries a different payload fingerprint.
	ReasonFingerprintMismatch = "IDEMPOTENCY_FINGERPRINT_MISMATCH"
	// ReasonRequestInFlight is the [aipstatus.ErrorInfo] reason used when an identical request ID is currently executing.
	ReasonRequestInFlight = "REQUEST_IN_FLIGHT"
)

var (
	// ErrInvalidOption reports that a configuration option, store, context, or callback argument is invalid.
	ErrInvalidOption = errors.New("idempotency: invalid option")
	// ErrLeaseLost reports that an in-flight lease token is no longer active when attempting to complete a record.
	ErrLeaseLost = errors.New("idempotency: lease lost")
	// ErrDryRunRollback is a sentinel callers may return from transactional validate callbacks so [DryRun] treats the rolled-back preview as a success.
	ErrDryRunRollback = errors.New("idempotency: dry-run rollback")
	// ErrCodec reports that a [Codec] failed to marshal or unmarshal a typed response value in [Run].
	ErrCodec = errors.New("idempotency: codec error")

	// ErrInvalidUTF8 is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for invalid UTF-8 input.
	ErrInvalidUTF8 = errors.New("idempotency: invalid UTF-8")
	// ErrInvalidRequestID is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for malformed request IDs.
	ErrInvalidRequestID = errors.New("idempotency: invalid request ID")
	// ErrMissingRequestID is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when a required request ID is missing.
	ErrMissingRequestID = errors.New("idempotency: request ID is required")
	// ErrFingerprintMismatch is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when request payload fingerprints differ.
	ErrFingerprintMismatch = errors.New("idempotency: request payload does not match original request")
	// ErrRequestInFlight is the internal cause attached to [aipstatus.CodeAborted] errors when a matching request is already in flight.
	ErrRequestInFlight = errors.New("idempotency: request with the same request ID is already in flight")

	fingerprintHashDomain = []byte("aip/idempotency/fingerprint/v1\x00")
)

// RequestIDParser parses and validates client request IDs.
// The zero value enforces optional case-insensitive UUIDv4 parsing with
// [DefaultMaxRequestIDLength] and is safe for concurrent use.
type RequestIDParser struct {
	// MaxLength overrides [DefaultMaxRequestIDLength] when positive. Negative values fail with [ErrInvalidOption].
	MaxLength int
	// Required rejects empty strings with [ErrMissingRequestID].
	Required bool
	// CaseSensitive disables case-insensitive UUIDv4 parsing, rejecting uppercase hex digits.
	// Combining CaseSensitive with a non-nil CustomFormat fails with [ErrInvalidOption].
	CaseSensitive bool
	// CustomFormat replaces default UUIDv4 parsing with a custom predicate when non-nil.
	CustomFormat func(string) bool
}

func newError(reason string, cause error, message string) error {
	return newCodeError(aipstatus.CodeInvalidArgument, reason, cause, message)
}

func newCodeError(code aipstatus.Code, reason string, cause error, message string) error {
	info := aipstatus.ErrorInfo{
		Reason: reason,
		Domain: DefaultErrorDomain,
	}
	return aipstatus.MustNew(code, message, info).WithCause(cause)
}

// RequestID is a validated, comparable client request identifier used to deduplicate retries.
//
// By default, RequestID wraps a non-nil RFC 4122 version 4 [values.UUID] normalized to
// canonical lowercase hyphenated form. Custom formats may be constructed via
// [RequestIDParser.Parse] with [RequestIDParser.CustomFormat]. The zero value represents
// an absent request ID.
type RequestID struct {
	raw    string
	uuid   values.UUID
	isUUID bool
}

// Parse validates and parses raw as a [RequestID].
//
// An empty raw string returns the zero [RequestID] and a nil error unless
// [RequestIDParser.Required] is true, in which case it fails with [ErrMissingRequestID].
// Non-empty inputs default to non-nil RFC 4122 version 4 UUIDs parsed case-insensitively
// and normalized to lowercase. Invalid parser fields return [ErrInvalidOption];
// validation failures return an [*aipstatus.Error] wrapping [ErrInvalidUTF8],
// [ErrMissingRequestID], or [ErrInvalidRequestID].
func (p RequestIDParser) Parse(raw string) (RequestID, error) {
	if p.MaxLength < 0 {
		return RequestID{}, fmt.Errorf("%w: max request ID length must not be negative", ErrInvalidOption)
	}
	if p.CustomFormat != nil && p.CaseSensitive {
		return RequestID{}, fmt.Errorf("%w: CustomFormat cannot be combined with CaseSensitive", ErrInvalidOption)
	}
	maxLen := DefaultMaxRequestIDLength
	if p.MaxLength > 0 {
		maxLen = p.MaxLength
	}

	if raw == "" {
		if p.Required {
			return RequestID{}, newError(ReasonMissingRequestID, ErrMissingRequestID, "Request ID is required.")
		}
		return RequestID{}, nil
	}

	if len(raw) > maxLen {
		return RequestID{}, newError(
			ReasonInvalidRequestID,
			ErrInvalidRequestID,
			fmt.Sprintf("Request ID exceeds maximum length of %d bytes.", maxLen),
		)
	}

	if !utf8.ValidString(raw) {
		return RequestID{}, newError(ReasonInvalidUTF8, ErrInvalidUTF8, "Request ID must be valid UTF-8.")
	}

	if p.CustomFormat != nil {
		if !p.CustomFormat(raw) {
			return RequestID{}, newError(ReasonInvalidRequestID, ErrInvalidRequestID, "Request ID does not match required format.")
		}
		return RequestID{raw: raw}, nil
	}

	u, err := (values.UUIDParser{CaseSensitive: p.CaseSensitive}).Parse(raw)
	if err != nil || u.IsZero() {
		return RequestID{}, newError(ReasonInvalidRequestID, ErrInvalidRequestID, "Request ID must be a valid non-nil RFC 4122 version 4 UUID.")
	}
	return RequestID{
		raw:    u.String(),
		uuid:   u,
		isUUID: true,
	}, nil
}

// MustParse calls [RequestIDParser.Parse] and panics if validation fails.
func (p RequestIDParser) MustParse(raw string) RequestID {
	id, err := p.Parse(raw)
	if err != nil {
		panic(err)
	}
	return id
}

// ParseRequestID validates and parses raw as a [RequestID] using the default
// [RequestIDParser] settings (optional case-insensitive UUIDv4).
func ParseRequestID(raw string) (RequestID, error) {
	return (RequestIDParser{}).Parse(raw)
}

// MustParseRequestID calls [ParseRequestID] and panics if validation fails.
func MustParseRequestID(raw string) RequestID {
	id, err := ParseRequestID(raw)
	if err != nil {
		panic(err)
	}
	return id
}

// NewRequestID generates a new random RFC 4122 version 4 UUID [RequestID].
func NewRequestID() RequestID {
	u := values.NewUUIDv4()
	return RequestID{
		raw:    u.String(),
		uuid:   u,
		isUUID: true,
	}
}

// RequestIDFromUUID wraps a validated non-nil RFC 4122 version 4 [values.UUID] as a [RequestID].
// Zero or non-v4 UUID values fail with an [*aipstatus.Error] wrapping [ErrInvalidRequestID].
func RequestIDFromUUID(u values.UUID) (RequestID, error) {
	if u.IsZero() || (u[6]>>4) != 4 || (u[8]&0xc0) != 0x80 {
		return RequestID{}, newError(ReasonInvalidRequestID, ErrInvalidRequestID, "UUID must be a valid non-nil RFC 4122 version 4 UUID.")
	}
	return RequestID{
		raw:    u.String(),
		uuid:   u,
		isUUID: true,
	}, nil
}

// HashFingerprint computes a domain-separated, length-prefixed SHA-256 digest over parts
// suitable for [Key.Fingerprint].
func HashFingerprint(parts ...[]byte) []byte {
	h := sha256.New()
	_, _ = h.Write(fingerprintHashDomain)
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(parts)))
	_, _ = h.Write(lenBuf[:])
	for _, part := range parts {
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(part)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write(part)
	}
	out := make([]byte, 0, sha256.Size)
	return h.Sum(out)
}

// IsZero reports whether id is the zero (absent) [RequestID].
func (id RequestID) IsZero() bool {
	return id.raw == ""
}

// String returns the canonical string representation of id, or "" for the zero value.
func (id RequestID) String() string {
	return id.raw
}

// UUID returns the underlying [values.UUID] and true if id was constructed as a UUIDv4
// request ID, or the zero UUID and false for zero or custom-format request IDs.
func (id RequestID) UUID() (values.UUID, bool) {
	if !id.isUUID {
		return values.UUID{}, false
	}
	return id.uuid, true
}

// Equal reports whether id and other represent the same [RequestID].
func (id RequestID) Equal(other RequestID) bool {
	return id == other
}

// MarshalText implements [encoding.TextMarshaler], encoding id in canonical form or
// empty bytes for the zero [RequestID].
func (id RequestID) MarshalText() ([]byte, error) {
	if id.IsZero() {
		return []byte(""), nil
	}
	return []byte(id.raw), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler], decoding a UUIDv4 request ID
// using default [ParseRequestID] rules or empty bytes into the zero [RequestID].
func (id *RequestID) UnmarshalText(text []byte) error {
	if id == nil {
		return newError(ReasonInvalidRequestID, ErrInvalidRequestID, "Cannot unmarshal into nil RequestID.")
	}
	if len(text) == 0 {
		*id = RequestID{}
		return nil
	}
	parsed, err := ParseRequestID(string(text))
	if err != nil {
		return err
	}
	*id = parsed
	return nil
}
