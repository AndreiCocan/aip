package pagination

import (
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiCocan/aip/aipstatus"
)

const (
	// DefaultErrorDomain is the default [aipstatus.ErrorInfo] domain attached to client validation errors.
	DefaultErrorDomain = "github.com/AndreiCocan/aip/pagination"
	// DefaultPageSize is the default page size selected when a request specifies page_size 0.
	DefaultPageSize int32 = 50
	// DefaultMaxPageSize is the default maximum permitted page size.
	DefaultMaxPageSize int32 = 1000
	// DefaultMaxTokenLength is the default maximum byte length accepted for encoded page tokens.
	DefaultMaxTokenLength = 4096
	// DefaultMaxCursorKeys is the default maximum number of [KeyValue] entries allowed in a [Cursor].
	DefaultMaxCursorKeys = 64
	// DefaultTokenTTL is the default page token lifetime (72 hours).
	DefaultTokenTTL = 72 * time.Hour

	// ReasonNegativePageSize is the [aipstatus.ErrorInfo] reason used when page_size is negative.
	ReasonNegativePageSize = "PAGINATION_NEGATIVE_PAGE_SIZE"
	// ReasonPageSizeTooLarge is the [aipstatus.ErrorInfo] reason used when page_size exceeds the maximum without clamping.
	ReasonPageSizeTooLarge = "PAGINATION_PAGE_SIZE_TOO_LARGE"
	// ReasonNegativeSkip is the [aipstatus.ErrorInfo] reason used when skip is negative.
	ReasonNegativeSkip = "PAGINATION_NEGATIVE_SKIP"
	// ReasonSkipNotAllowed is the [aipstatus.ErrorInfo] reason used when skip is supplied without [PagerConfig.AllowSkip].
	ReasonSkipNotAllowed = "PAGINATION_SKIP_NOT_ALLOWED"
	// ReasonSkipTooLarge is the [aipstatus.ErrorInfo] reason used when effective skip overflows or exceeds [PagerConfig.MaxSkip].
	ReasonSkipTooLarge = "PAGINATION_SKIP_TOO_LARGE"
	// ReasonInvalidToken is the [aipstatus.ErrorInfo] reason used when a page token cannot be decoded or authenticated.
	ReasonInvalidToken = "PAGINATION_INVALID_TOKEN" //nolint:gosec // ErrorInfo reason constant, not a credential.
	// ReasonTokenTooLong is the [aipstatus.ErrorInfo] reason used when a page token exceeds the configured maximum length.
	ReasonTokenTooLong = "PAGINATION_TOKEN_TOO_LONG"
	// ReasonTokenExpired is the [aipstatus.ErrorInfo] reason used when a page token has expired or lacks a required expiration.
	ReasonTokenExpired = "PAGINATION_TOKEN_EXPIRED"
	// ReasonFingerprintMismatch is the [aipstatus.ErrorInfo] reason used when a page token's fingerprint does not match the request.
	ReasonFingerprintMismatch = "PAGINATION_FINGERPRINT_MISMATCH"
)

var (
	// ErrInvalidOption reports that a configuration option, cipher, or receiver is invalid.
	ErrInvalidOption = errors.New("pagination: invalid option")
	// ErrInvalidKey reports that a cipher key is missing, malformed, or does not meet length requirements.
	ErrInvalidKey = errors.New("pagination: invalid cipher key")
	// ErrInvalidCursor reports that a [Cursor] cannot be encoded because of negative counts, too many keys, NaN floats, or invalid UTF-8.
	ErrInvalidCursor = errors.New("pagination: invalid cursor")
	// ErrTokenTooLarge reports that an encoded page token exceeds the codec's maximum token length.
	ErrTokenTooLarge = errors.New("pagination: encoded token exceeds maximum length")

	// ErrNegativePageSize is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for negative page sizes.
	ErrNegativePageSize = errors.New("pagination: negative page size")
	// ErrPageSizeTooLarge is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when page size exceeds the maximum without clamping.
	ErrPageSizeTooLarge = errors.New("pagination: page size exceeds maximum")
	// ErrNegativeSkip is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for negative skip counts.
	ErrNegativeSkip = errors.New("pagination: negative skip")
	// ErrSkipNotAllowed is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when skip is disallowed.
	ErrSkipNotAllowed = errors.New("pagination: skip is not allowed")
	// ErrSkipTooLarge is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when skip exceeds the maximum or overflows int64.
	ErrSkipTooLarge = errors.New("pagination: skip exceeds maximum")
	// ErrInvalidToken is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for malformed, tampered, or undecodable tokens.
	ErrInvalidToken = errors.New("pagination: invalid page token")
	// ErrTokenTooLong is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when a token exceeds the maximum length.
	ErrTokenTooLong = errors.New("pagination: page token exceeds maximum length")
	// ErrTokenExpired is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for expired or missing-expiry tokens.
	ErrTokenExpired = errors.New("pagination: page token has expired")
	// ErrFingerprintMismatch is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when request and token fingerprints do not match.
	ErrFingerprintMismatch = errors.New("pagination: page token does not match request parameters")

	strictRawURL = base64.RawURLEncoding.Strict()
)

func newPaginationError(field, reason string, cause error, message string, metadata map[string]string) error {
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

// PagerConfig configures page-size bounds, token length and key limits,
// expiration, fingerprint verification, and skip handling for [ResolvePageSize],
// [NewCodec], [MustNewCodec], [NewPager], and [MustNewPager].
//
// A nil *PagerConfig or zero-value PagerConfig enforces all defaults:
// [DefaultPageSize] (50), [DefaultMaxPageSize] (1000) with clamping enabled,
// [DefaultMaxTokenLength] (4096), [DefaultMaxCursorKeys] (64),
// [DefaultTokenTTL] (72h) using [time.Now], constant-time fingerprint
// verification enabled, and skip disabled.
//
// Negative bounds, DefaultPageSize exceeding MaxPageSize, combining
// DisableExpiry with a positive TTL, or setting MaxSkip without AllowSkip fail
// with [ErrInvalidOption].
type PagerConfig struct {
	// DefaultPageSize sets the page size returned when a request specifies 0.
	DefaultPageSize int32
	// MaxPageSize sets the maximum permitted page size.
	MaxPageSize int32
	// DisableClamp causes page sizes above MaxPageSize to fail with
	// [ErrPageSizeTooLarge] instead of clamping to MaxPageSize.
	DisableClamp bool
	// MaxTokenLength overrides the maximum encoded token byte length when positive.
	MaxTokenLength int
	// MaxCursorKeys overrides the maximum number of [KeyValue] entries in a
	// [Cursor] when positive.
	MaxCursorKeys int
	// TTL sets the token lifetime when positive. Cannot be combined with DisableExpiry.
	TTL time.Duration
	// DisableExpiry disables issuing new token expirations (embedded expirations
	// on decoded tokens are still enforced).
	DisableExpiry bool
	// Clock overrides [time.Now] for computing and validating token expirations.
	Clock func() time.Time
	// DisableFingerprintCheck disables request [Fingerprint] verification during decode.
	DisableFingerprintCheck bool
	// AllowSkip enables request skip values and degraded skip continuation tokens.
	AllowSkip bool
	// MaxSkip caps the effective skip count when positive. Requires AllowSkip.
	MaxSkip int64
}

type resolvedPagerConfig struct {
	pageSizeCfg          pageSizeConfig
	maxTokenLength       int
	maxCursorKeys        int
	ttl                  time.Duration
	clock                func() time.Time
	skipFingerprintCheck bool
	allowSkip            bool
	hasMaxSkip           bool
	maxSkip              int64
}

func resolvePagerConfig(cfg *PagerConfig) (resolvedPagerConfig, error) {
	out := resolvedPagerConfig{
		pageSizeCfg:    defaultPageSizeConfig(),
		maxTokenLength: DefaultMaxTokenLength,
		maxCursorKeys:  DefaultMaxCursorKeys,
		ttl:            DefaultTokenTTL,
		clock:          time.Now,
	}
	if cfg == nil {
		return out, nil
	}
	c := *cfg
	if err := applyPagerPageSize(&out.pageSizeCfg, c); err != nil {
		return resolvedPagerConfig{}, err
	}
	if err := applyPagerTokenSettings(&out, c); err != nil {
		return resolvedPagerConfig{}, err
	}
	if err := applyPagerSkip(&out, c); err != nil {
		return resolvedPagerConfig{}, err
	}
	return out, nil
}

func applyPagerPageSize(cfg *pageSizeConfig, c PagerConfig) error {
	if c.DefaultPageSize < 0 {
		return fmt.Errorf("%w: default page size must not be negative", ErrInvalidOption)
	}
	if c.DefaultPageSize > 0 {
		cfg.defaultPageSize = c.DefaultPageSize
	}
	if c.MaxPageSize < 0 {
		return fmt.Errorf("%w: max page size must not be negative", ErrInvalidOption)
	}
	if c.MaxPageSize > 0 {
		cfg.maxPageSize = c.MaxPageSize
	}
	cfg.clamp = !c.DisableClamp
	return cfg.validate()
}

func applyPagerTokenSettings(out *resolvedPagerConfig, c PagerConfig) error {
	if c.MaxTokenLength < 0 {
		return fmt.Errorf("%w: max token length must not be negative", ErrInvalidOption)
	}
	if c.MaxTokenLength > 0 {
		out.maxTokenLength = c.MaxTokenLength
	}
	if c.MaxCursorKeys < 0 {
		return fmt.Errorf("%w: max cursor keys must not be negative", ErrInvalidOption)
	}
	if c.MaxCursorKeys > 0 {
		out.maxCursorKeys = c.MaxCursorKeys
	}
	if c.TTL < 0 {
		return fmt.Errorf("%w: token TTL must not be negative", ErrInvalidOption)
	}
	if c.DisableExpiry && c.TTL > 0 {
		return fmt.Errorf("%w: DisableExpiry cannot be combined with a positive TTL", ErrInvalidOption)
	}
	if c.DisableExpiry {
		out.ttl = 0
	} else if c.TTL > 0 {
		out.ttl = c.TTL
	}
	if c.Clock != nil {
		out.clock = c.Clock
	}
	out.skipFingerprintCheck = c.DisableFingerprintCheck
	return nil
}

func applyPagerSkip(out *resolvedPagerConfig, c PagerConfig) error {
	out.allowSkip = c.AllowSkip
	if c.MaxSkip < 0 {
		return fmt.Errorf("%w: max skip must not be negative", ErrInvalidOption)
	}
	if c.MaxSkip > 0 {
		if !c.AllowSkip {
			return fmt.Errorf("%w: MaxSkip requires AllowSkip", ErrInvalidOption)
		}
		out.hasMaxSkip = true
		out.maxSkip = c.MaxSkip
	}
	return nil
}

// Codec encodes and decodes opaque, URL-safe page tokens using a [Cipher],
// enforcing token length bounds, key-count bounds, fail-closed expiration,
// and constant-time request fingerprint verification.
//
// Codec values are immutable after construction and safe for concurrent use
// whenever the underlying [Cipher] and clock function are safe for concurrent use.
type Codec struct {
	cipher               Cipher
	maxTokenLength       int
	maxCursorKeys        int
	ttl                  time.Duration
	clock                func() time.Time
	skipFingerprintCheck bool
}

func newCodecFromResolved(cipher Cipher, cfg resolvedPagerConfig) (*Codec, error) {
	if cipher == nil {
		return nil, fmt.Errorf("%w: cipher must not be nil", ErrInvalidOption)
	}
	return &Codec{
		cipher:               cipher,
		maxTokenLength:       cfg.maxTokenLength,
		maxCursorKeys:        cfg.maxCursorKeys,
		ttl:                  cfg.ttl,
		clock:                cfg.clock,
		skipFingerprintCheck: cfg.skipFingerprintCheck,
	}, nil
}

// NewCodec constructs a [*Codec] backed by cipher and cfg (nil uses defaults).
// A nil cipher or invalid [PagerConfig] fails with an error wrapping [ErrInvalidOption].
func NewCodec(cipher Cipher, cfg *PagerConfig) (*Codec, error) {
	if cipher == nil {
		return nil, fmt.Errorf("%w: cipher must not be nil", ErrInvalidOption)
	}
	resolved, err := resolvePagerConfig(cfg)
	if err != nil {
		return nil, err
	}
	return newCodecFromResolved(cipher, resolved)
}

// MustNewCodec calls [NewCodec] and panics on configuration errors.
func MustNewCodec(cipher Cipher, cfg *PagerConfig) *Codec {
	c, err := NewCodec(cipher, cfg)
	if err != nil {
		panic(err)
	}
	return c
}

// Encode serializes cursor (along with any configured expiration and non-zero
// request [Fingerprint] fp), seals it with the codec's [Cipher], and returns a
// raw URL-safe base64 page token.
//
// Nil or uninitialized receivers wrap [ErrInvalidOption], invalid cursors wrap
// [ErrInvalidCursor], and tokens exceeding the configured length limit wrap
// [ErrTokenTooLarge].
func (c *Codec) Encode(cursor Cursor, fp Fingerprint) (string, error) {
	if c == nil || c.cipher == nil {
		return "", fmt.Errorf("%w: nil or uninitialized codec", ErrInvalidOption)
	}
	return c.encode(cursor, fp)
}

func (c *Codec) encode(cursor Cursor, fp Fingerprint) (string, error) {
	payload := tokenPayload{
		cursor: cursor,
	}
	if c.ttl > 0 {
		payload.hasExpiry = true
		payload.expiresAt = c.clock().UTC().Add(c.ttl)
	}
	if !fp.IsZero() {
		payload.hasFingerprint = true
		payload.fingerprint = fp
	}

	encoded, err := encodePayload(payload, c.maxCursorKeys)
	if err != nil {
		return "", err
	}
	sealed, err := c.cipher.Seal(encoded)
	if err != nil {
		return "", err
	}
	token := strictRawURL.EncodeToString(sealed)
	if len(token) > c.maxTokenLength {
		return "", fmt.Errorf("%w: token length %d exceeds limit %d", ErrTokenTooLarge, len(token), c.maxTokenLength)
	}
	return token, nil
}

// Decode validates token length before base64 decoding, strictly decodes raw
// URL-safe base64, opens the ciphertext with the codec's [Cipher], validates
// binary bounds, enforces expiration fail-closed, and verifies the request
// [Fingerprint] fp in constant time unless [PagerConfig.DisableFingerprintCheck]
// is enabled.
//
// Nil or uninitialized receivers return an error wrapping [ErrInvalidOption].
// Runtime token validation failures return an [*aipstatus.Error] with code
// [aipstatus.CodeInvalidArgument] whose cause matches [ErrInvalidToken],
// [ErrTokenTooLong], [ErrTokenExpired], or [ErrFingerprintMismatch].
func (c *Codec) Decode(token string, fp Fingerprint) (Cursor, error) {
	if c == nil || c.cipher == nil {
		return Cursor{}, fmt.Errorf("%w: nil or uninitialized codec", ErrInvalidOption)
	}
	return c.decode(token, fp, "")
}

func (c *Codec) decode(token string, fp Fingerprint, field string) (Cursor, error) {
	if token == "" {
		return Cursor{}, newPaginationError(field, ReasonInvalidToken, ErrInvalidToken, "Page token is invalid.", nil)
	}
	if len(token) > c.maxTokenLength {
		return Cursor{}, newPaginationError(field, ReasonTokenTooLong, ErrTokenTooLong, "Page token exceeds maximum length.", nil)
	}
	sealed, err := strictRawURL.DecodeString(token)
	if err != nil {
		return Cursor{}, newPaginationError(field, ReasonInvalidToken, ErrInvalidToken, "Page token is invalid.", nil)
	}
	plaintext, err := c.cipher.Open(sealed)
	if err != nil {
		return Cursor{}, newPaginationError(field, ReasonInvalidToken, ErrInvalidToken, "Page token is invalid.", nil)
	}
	payload, err := decodePayload(plaintext, c.maxCursorKeys)
	if err != nil {
		return Cursor{}, newPaginationError(field, ReasonInvalidToken, ErrInvalidToken, "Page token is invalid.", nil)
	}

	if payload.hasExpiry {
		now := c.clock().UTC()
		if !now.Before(payload.expiresAt) {
			return Cursor{}, newPaginationError(field, ReasonTokenExpired, ErrTokenExpired, "Page token has expired.", nil)
		}
	} else if c.ttl > 0 {
		return Cursor{}, newPaginationError(field, ReasonTokenExpired, ErrTokenExpired, "Page token has expired.", nil)
	}

	if !c.skipFingerprintCheck {
		expectedSet := !fp.IsZero()
		if payload.hasFingerprint != expectedSet {
			return Cursor{}, newPaginationError(field, ReasonFingerprintMismatch, ErrFingerprintMismatch, "Page token does not match the request parameters.", nil)
		}
		if payload.hasFingerprint && !payload.fingerprint.Equal(fp) {
			return Cursor{}, newPaginationError(field, ReasonFingerprintMismatch, ErrFingerprintMismatch, "Page token does not match the request parameters.", nil)
		}
	}

	return payload.cursor, nil
}
