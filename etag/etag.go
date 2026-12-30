// Package etag provides RFC 7232 entity tag ([ETag]) construction, parsing,
// SHA-256 content-hash computation, optimistic-concurrency matching, and
// comma-separated [EntityTagList] parsing and evaluation.
//
// [ETag] values are comparable, immutable value types safe for concurrent read
// access. The zero [ETag] represents an absent tag and never matches any ETag,
// including itself or a wildcard. Empty opaque tags ("" and W/"") are valid
// non-zero values distinct from the zero [ETag].
//
// Package-level functions enforce strict default rules. For custom limits,
// unquoted tags, required checks, or weak comparison, construct a zero-value-useful
// [Parser] or [Matcher]. Invalid parser or matcher fields return plain errors
// wrapping [ErrInvalidOption]. Input syntax, length, UTF-8, and missing-required-tag
// failures return structured [*aipstatus.Error] values with [aipstatus.CodeInvalidArgument],
// while mismatches return [*aipstatus.Error] values with [aipstatus.CodeAborted]
// whose cause matches [ErrETagMismatch].
package etag

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/AndreiCocan/aip/aipstatus"
)

const (
	// DefaultErrorDomain is the default [aipstatus.ErrorInfo] domain attached to structured errors.
	DefaultErrorDomain = "github.com/AndreiCocan/aip/etag"
	// DefaultMaxLength is the default maximum canonical byte length accepted for a single [ETag].
	DefaultMaxLength = 1024
	// DefaultMaxListLength is the default maximum byte length accepted for an [EntityTagList] header.
	DefaultMaxListLength = 4096
	// DefaultMaxListTags is the default maximum number of tags accepted in an [EntityTagList].
	DefaultMaxListTags = 64

	// ReasonInvalidUTF8 is the [aipstatus.ErrorInfo] reason used when input contains invalid UTF-8 bytes.
	ReasonInvalidUTF8 = "INVALID_UTF8"
	// ReasonInvalidETag is the [aipstatus.ErrorInfo] reason used when an ETag or list violates syntax rules.
	ReasonInvalidETag = "INVALID_ETAG"
	// ReasonTooLong is the [aipstatus.ErrorInfo] reason used when an ETag or list exceeds the maximum byte length.
	ReasonTooLong = "ETAG_TOO_LONG"
	// ReasonTooManyTags is the [aipstatus.ErrorInfo] reason used when an ETag list exceeds the maximum tag count.
	ReasonTooManyTags = "ETAG_TOO_MANY_TAGS"
	// ReasonMissingETag is the [aipstatus.ErrorInfo] reason used when a required ETag is absent.
	ReasonMissingETag = "MISSING_ETAG"
	// ReasonETagMismatch is the [aipstatus.ErrorInfo] reason used when a provided ETag does not match the current ETag.
	ReasonETagMismatch = "ETAG_MISMATCH"
)

var (
	// ErrInvalidOption reports that a [Parser] or [Matcher] configuration field is out of bounds.
	ErrInvalidOption = errors.New("etag: invalid option")

	// ErrInvalidUTF8 is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for invalid UTF-8 input.
	ErrInvalidUTF8 = errors.New("etag: invalid UTF-8")
	// ErrInvalidETag is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for malformed ETag or list input.
	ErrInvalidETag = errors.New("etag: invalid ETag")
	// ErrTooLong is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when input exceeds the configured length limit.
	ErrTooLong = errors.New("etag: ETag exceeds maximum length")
	// ErrTooManyTags is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when an ETag list exceeds the tag limit.
	ErrTooManyTags = errors.New("etag: ETag list exceeds maximum tag count")
	// ErrMissingETag is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when a required ETag is missing.
	ErrMissingETag = errors.New("etag: ETag is required")
	// ErrETagMismatch is the internal cause attached to [aipstatus.CodeAborted] errors when ETag comparison fails.
	ErrETagMismatch = errors.New("etag: ETag mismatch")

	etagHashDomain = []byte("aip/etag/v1\x00")
)

// Parser configures RFC 7232 entity tag construction and parsing.
//
// The zero value enforces quoted RFC 7232 syntax, [DefaultMaxLength] for single tags,
// [DefaultMaxListLength] and [DefaultMaxListTags] for tag lists.
type Parser struct {
	// MaxLength overrides [DefaultMaxLength] (and [DefaultMaxListLength] in [Parser.ParseList])
	// when positive. Negative values fail with [ErrInvalidOption].
	MaxLength int
	// MaxTags overrides [DefaultMaxListTags] in [Parser.ParseList] when positive.
	// Negative values fail with [ErrInvalidOption].
	MaxTags int
	// AllowUnquoted permits unquoted opaque tag values and canonicalizes them as strong quoted tags.
	AllowUnquoted bool
}

func newError(reason string, cause error, message string, metadata map[string]string) error {
	return newCodeError(aipstatus.CodeInvalidArgument, reason, cause, message, metadata)
}

func newCodeError(code aipstatus.Code, reason string, cause error, message string, metadata map[string]string) error {
	info := aipstatus.ErrorInfo{
		Reason:   reason,
		Domain:   DefaultErrorDomain,
		Metadata: metadata,
	}
	return aipstatus.MustNew(code, message, info).WithCause(cause)
}

func invalidUTF8Error() error {
	return newError(ReasonInvalidUTF8, ErrInvalidUTF8, "ETag input must be valid UTF-8.", nil)
}

func tooLongError(maxLen int) error {
	return newError(
		ReasonTooLong,
		ErrTooLong,
		fmt.Sprintf("ETag exceeds maximum length of %d bytes.", maxLen),
		map[string]string{"max_length": strconv.Itoa(maxLen)},
	)
}

// ETag is an immutable, validated RFC 7232 entity tag representing either a strong
// ("opaque") or weak (W/"opaque") resource validator.
//
// ETag values are comparable and safe for concurrent read access. The zero value
// represents an absent tag ([ETag.IsZero] returns true) and is distinct from empty
// opaque tags ("" and W/"").
type ETag struct {
	raw string
}

func (p Parser) effectiveMaxLength() (int, error) {
	if p.MaxLength < 0 {
		return 0, fmt.Errorf("%w: max length must not be negative", ErrInvalidOption)
	}
	if p.MaxLength > 0 {
		return p.MaxLength, nil
	}
	return DefaultMaxLength, nil
}

// Parse validates and parses raw as an RFC 7232 entity tag using p's rules.
func (p Parser) Parse(raw string) (ETag, error) {
	maxLen, err := p.effectiveMaxLength()
	if err != nil {
		return ETag{}, err
	}
	return parseETag(raw, maxLen, p.AllowUnquoted)
}

// MustParse calls [Parser.Parse] and panics with the returned error on failure.
func (p Parser) MustParse(raw string) ETag {
	tag, err := p.Parse(raw)
	if err != nil {
		panic(err)
	}
	return tag
}

// ParseOptional validates p's configuration and parses raw as an optional RFC 7232 entity tag.
// When raw is empty, ParseOptional returns the zero [ETag] and a nil error.
func (p Parser) ParseOptional(raw string) (ETag, error) {
	maxLen, err := p.effectiveMaxLength()
	if err != nil {
		return ETag{}, err
	}
	if raw == "" {
		return ETag{}, nil
	}
	return parseETag(raw, maxLen, p.AllowUnquoted)
}

// NewStrong validates value as an RFC 7232 opaque tag and wraps it as a strong [ETag] ("value").
// An empty value produces the valid non-zero strong tag "".
func (p Parser) NewStrong(value string) (ETag, error) {
	maxLen, err := p.effectiveMaxLength()
	if err != nil {
		return ETag{}, err
	}
	return newETag(value, false, maxLen)
}

// MustNewStrong calls [Parser.NewStrong] and panics with the returned error on failure.
func (p Parser) MustNewStrong(value string) ETag {
	tag, err := p.NewStrong(value)
	if err != nil {
		panic(err)
	}
	return tag
}

// NewWeak validates value as an RFC 7232 opaque tag and wraps it as a weak [ETag] (W/"value").
// An empty value produces the valid non-zero weak tag W/"".
func (p Parser) NewWeak(value string) (ETag, error) {
	maxLen, err := p.effectiveMaxLength()
	if err != nil {
		return ETag{}, err
	}
	return newETag(value, true, maxLen)
}

// MustNewWeak calls [Parser.NewWeak] and panics with the returned error on failure.
func (p Parser) MustNewWeak(value string) ETag {
	tag, err := p.NewWeak(value)
	if err != nil {
		panic(err)
	}
	return tag
}

// Parse validates and parses raw as a quoted RFC 7232 entity tag ("opaque" or W/"opaque")
// with default limits. Use [Parser] for custom limits or unquoted tags.
func Parse(raw string) (ETag, error) {
	return parseETag(raw, DefaultMaxLength, false)
}

// MustParse calls [Parse] and panics with the returned error on failure.
func MustParse(raw string) ETag {
	tag, err := Parse(raw)
	if err != nil {
		panic(err)
	}
	return tag
}

// ParseOptional parses raw as an optional quoted RFC 7232 entity tag with default limits.
// When raw is empty, ParseOptional returns the zero [ETag] and a nil error.
func ParseOptional(raw string) (ETag, error) {
	if raw == "" {
		return ETag{}, nil
	}
	return parseETag(raw, DefaultMaxLength, false)
}

// NewStrong validates value as an RFC 7232 opaque tag and wraps it as a strong [ETag] ("value").
// An empty value produces the valid non-zero strong tag "".
func NewStrong(value string) (ETag, error) {
	return newETag(value, false, DefaultMaxLength)
}

// MustNewStrong calls [NewStrong] and panics with the returned error on failure.
func MustNewStrong(value string) ETag {
	tag, err := NewStrong(value)
	if err != nil {
		panic(err)
	}
	return tag
}

// NewWeak validates value as an RFC 7232 opaque tag and wraps it as a weak [ETag] (W/"value").
// An empty value produces the valid non-zero weak tag W/"".
func NewWeak(value string) (ETag, error) {
	return newETag(value, true, DefaultMaxLength)
}

// MustNewWeak calls [NewWeak] and panics with the returned error on failure.
func MustNewWeak(value string) ETag {
	tag, err := NewWeak(value)
	if err != nil {
		panic(err)
	}
	return tag
}

func newETag(value string, weak bool, maxLen int) (ETag, error) {
	overhead := 2
	if weak {
		overhead = 4
	}
	if len(value) > maxLen || len(value)+overhead > maxLen {
		return ETag{}, tooLongError(maxLen)
	}
	if !utf8.ValidString(value) {
		return ETag{}, invalidUTF8Error()
	}
	if !isValidOpaqueTag(value) {
		return ETag{}, newError(ReasonInvalidETag, ErrInvalidETag, "ETag value contains invalid characters.", nil)
	}
	if weak {
		return ETag{raw: `W/"` + value + `"`}, nil
	}
	return ETag{raw: `"` + value + `"`}, nil
}

func parseETag(raw string, maxLen int, allowUnquoted bool) (ETag, error) {
	if len(raw) > maxLen {
		return ETag{}, tooLongError(maxLen)
	}
	if !utf8.ValidString(raw) {
		return ETag{}, invalidUTF8Error()
	}
	if raw == "" {
		return ETag{}, newError(ReasonInvalidETag, ErrInvalidETag, "ETag must not be empty.", nil)
	}

	if len(raw) >= 4 && raw[0] == 'W' && raw[1] == '/' && raw[2] == '"' && raw[len(raw)-1] == '"' {
		opaque := raw[3 : len(raw)-1]
		if !isValidOpaqueTag(opaque) {
			return ETag{}, newError(ReasonInvalidETag, ErrInvalidETag, "ETag contains invalid characters.", nil)
		}
		return ETag{raw: raw}, nil
	}

	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		opaque := raw[1 : len(raw)-1]
		if !isValidOpaqueTag(opaque) {
			return ETag{}, newError(ReasonInvalidETag, ErrInvalidETag, "ETag contains invalid characters.", nil)
		}
		return ETag{raw: raw}, nil
	}

	if !allowUnquoted {
		return ETag{}, newError(ReasonInvalidETag, ErrInvalidETag, "ETag must be enclosed in double quotes.", nil)
	}
	if !isValidOpaqueTag(raw) {
		return ETag{}, newError(ReasonInvalidETag, ErrInvalidETag, "ETag contains invalid characters.", nil)
	}
	if len(raw)+2 > maxLen {
		return ETag{}, tooLongError(maxLen)
	}
	return ETag{raw: `"` + raw + `"`}, nil
}

func isValidOpaqueTag(s string) bool {
	for i := range len(s) {
		b := s[i]
		if b < 0x21 || b == '"' || b == 0x7f {
			return false
		}
	}
	return true
}

// ComputeStrong deterministically computes a strong [ETag] by hashing the count and
// length-prefixed byte slices of parts with SHA-256 and encoding the digest with
// unpadded URL-safe base64.
func ComputeStrong(parts ...[]byte) ETag {
	var buf [45]byte
	buf[0] = '"'
	encodeDigest(buf[1:44], parts)
	buf[44] = '"'
	return ETag{raw: string(buf[:])}
}

// ComputeWeak deterministically computes a weak [ETag] with the same SHA-256 opaque
// tag digest as [ComputeStrong] prefixed with W/.
func ComputeWeak(parts ...[]byte) ETag {
	var buf [47]byte
	buf[0] = 'W'
	buf[1] = '/'
	buf[2] = '"'
	encodeDigest(buf[3:46], parts)
	buf[46] = '"'
	return ETag{raw: string(buf[:])}
}

func encodeDigest(dst []byte, parts [][]byte) {
	h := sha256.New()
	_, _ = h.Write(etagHashDomain)
	var lenBuf [8]byte
	binary.BigEndian.PutUint64(lenBuf[:], uint64(len(parts)))
	_, _ = h.Write(lenBuf[:])
	for _, part := range parts {
		binary.BigEndian.PutUint64(lenBuf[:], uint64(len(part)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write(part)
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	base64.RawURLEncoding.Encode(dst, sum[:])
}

// IsZero reports whether e is the zero (absent) [ETag].
func (e ETag) IsZero() bool {
	return e.raw == ""
}

// IsWeak reports whether e is a valid weak [ETag] bearing the W/ prefix.
func (e ETag) IsWeak() bool {
	return len(e.raw) >= 4 && e.raw[0] == 'W' && e.raw[1] == '/'
}

// IsStrong reports whether e is a valid strong [ETag].
func (e ETag) IsStrong() bool {
	return e.raw != "" && !e.IsWeak()
}

// Value returns the unquoted opaque-tag value of e, or "" for a zero or empty-opaque [ETag].
func (e ETag) Value() string {
	if e.IsZero() {
		return ""
	}
	if e.IsWeak() {
		return e.raw[3 : len(e.raw)-1]
	}
	return e.raw[1 : len(e.raw)-1]
}

// String returns the canonical RFC 7232 wire representation of e, or "" for the zero [ETag].
func (e ETag) String() string {
	return e.raw
}

// StrongEqual reports whether e and other match under RFC 7232 strong comparison:
// both must be non-zero, both must be strong, and their opaque tags must match exactly.
func (e ETag) StrongEqual(other ETag) bool {
	if e.IsZero() || other.IsZero() || e.IsWeak() || other.IsWeak() {
		return false
	}
	return e.raw == other.raw
}

// WeakEqual reports whether e and other match under RFC 7232 weak comparison:
// both must be non-zero and have identical opaque tags, regardless of weakness.
func (e ETag) WeakEqual(other ETag) bool {
	if e.IsZero() || other.IsZero() {
		return false
	}
	return e.Value() == other.Value()
}

// MarshalText implements [encoding.TextMarshaler], encoding e in canonical RFC 7232
// form or empty bytes for the zero [ETag].
func (e ETag) MarshalText() ([]byte, error) {
	if e.IsZero() {
		return []byte(""), nil
	}
	return []byte(e.raw), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler], decoding a quoted RFC 7232 entity
// tag with default [Parse] rules or empty bytes into the zero [ETag].
func (e *ETag) UnmarshalText(text []byte) error {
	if e == nil {
		return newError(ReasonInvalidETag, ErrInvalidETag, "Cannot unmarshal into nil ETag.", nil)
	}
	if len(text) == 0 {
		*e = ETag{}
		return nil
	}
	parsed, err := Parse(string(text))
	if err != nil {
		return err
	}
	*e = parsed
	return nil
}
