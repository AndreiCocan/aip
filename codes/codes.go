// Package codes provides validated value types, parsers, context helpers, and
// negotiation helpers for standardized external registry codes: CLDR region codes,
// ISO-4217 currency codes, BCP-47 language tags, RFC 9110 Accept-Language
// preferences, IANA media types, IANA time zones, and ISO-8601 UTC offsets.
//
// All parsed value types enforce invariants at construction time, have useful
// zero values where applicable, and are safe for concurrent read access.
// Package-level functions enforce strict default rules; for allowlists or custom
// normalization rules, construct a zero-value-useful parser struct (such as
// [RegionParser] or [AcceptLanguageParser]). Runtime validation failures return
// structured [*aipstatus.Error] values whose cause can be matched with [errors.Is]
// against the exported Err* sentinels; invalid parser configurations return plain
// errors wrapping [ErrInvalidOption].
package codes

import (
	"errors"
	"fmt"
	"slices"

	"github.com/AndreiCocan/aip/aipstatus"
)

const (
	// DefaultErrorDomain is the default [aipstatus.ErrorInfo] domain attached to validation errors.
	DefaultErrorDomain = "github.com/AndreiCocan/aip/codes"

	// DefaultMaxAcceptLanguageLength is the default maximum byte length accepted by [ParseAcceptLanguage].
	DefaultMaxAcceptLanguageLength = 1024
	// DefaultMaxAcceptLanguageItems is the default maximum number of entries accepted by [ParseAcceptLanguage].
	DefaultMaxAcceptLanguageItems = 32

	// ReasonInvalidUTF8 is the [aipstatus.ErrorInfo] reason used when input contains invalid UTF-8 bytes.
	ReasonInvalidUTF8 = "INVALID_UTF8"
	// ReasonNotAllowed is the [aipstatus.ErrorInfo] reason used when a valid parsed value is absent from a configured allowlist.
	ReasonNotAllowed = "VALUE_NOT_ALLOWED"
	// ReasonInvalidRegion is the [aipstatus.ErrorInfo] reason used when a CLDR region code fails validation.
	ReasonInvalidRegion = "INVALID_REGION_CODE"
	// ReasonInvalidCurrency is the [aipstatus.ErrorInfo] reason used when an ISO-4217 currency code fails validation.
	ReasonInvalidCurrency = "INVALID_CURRENCY_CODE"
	// ReasonInvalidLanguage is the [aipstatus.ErrorInfo] reason used when a BCP-47 language tag fails validation.
	ReasonInvalidLanguage = "INVALID_LANGUAGE_CODE"
	// ReasonInvalidAcceptLanguage is the [aipstatus.ErrorInfo] reason used when an Accept-Language entry is malformed.
	ReasonInvalidAcceptLanguage = "INVALID_ACCEPT_LANGUAGE"
	// ReasonAcceptLanguageTooLong is the [aipstatus.ErrorInfo] reason used when an Accept-Language header exceeds the maximum byte length.
	ReasonAcceptLanguageTooLong = "ACCEPT_LANGUAGE_TOO_LONG"
	// ReasonTooManyLanguages is the [aipstatus.ErrorInfo] reason used when an Accept-Language header exceeds the maximum entry count.
	ReasonTooManyLanguages = "TOO_MANY_LANGUAGES"
	// ReasonInvalidMediaType is the [aipstatus.ErrorInfo] reason used when an IANA media type fails validation.
	ReasonInvalidMediaType = "INVALID_MEDIA_TYPE"
	// ReasonInvalidTimeZone is the [aipstatus.ErrorInfo] reason used when an IANA time zone fails validation.
	ReasonInvalidTimeZone = "INVALID_TIME_ZONE"
	// ReasonInvalidUTCOffset is the [aipstatus.ErrorInfo] reason used when an ISO-8601 UTC offset fails validation.
	ReasonInvalidUTCOffset = "INVALID_UTC_OFFSET"
)

var (
	// ErrInvalidOption reports that a parser configuration field is invalid or conflicting.
	ErrInvalidOption = errors.New("codes: invalid option")

	// ErrInvalidUTF8 reports that input text contains invalid UTF-8 byte sequences.
	ErrInvalidUTF8 = errors.New("codes: invalid UTF-8")
	// ErrNotAllowed reports that a valid parsed value is not in the configured allowlist.
	ErrNotAllowed = errors.New("codes: value not in allowlist")
	// ErrInvalidRegion reports that a string is not a valid CLDR region code under the active rules.
	ErrInvalidRegion = errors.New("codes: invalid region code")
	// ErrInvalidCurrency reports that a string is not a valid ISO-4217 currency code under the active rules.
	ErrInvalidCurrency = errors.New("codes: invalid currency code")
	// ErrInvalidLanguage reports that a string is not a valid BCP-47 language tag under the active rules.
	ErrInvalidLanguage = errors.New("codes: invalid language code")
	// ErrInvalidAcceptLanguage reports that an Accept-Language entry has an invalid language tag, weight, or parameter syntax.
	ErrInvalidAcceptLanguage = errors.New("codes: invalid Accept-Language header")
	// ErrAcceptLanguageTooLong reports that an Accept-Language header exceeds the configured maximum byte length.
	ErrAcceptLanguageTooLong = errors.New("codes: Accept-Language header exceeds maximum length")
	// ErrTooManyLanguages reports that an Accept-Language header contains more entries than the configured item limit.
	ErrTooManyLanguages = errors.New("codes: too many Accept-Language entries")
	// ErrInvalidMediaType reports that a string is not a valid IANA media type under the active rules.
	ErrInvalidMediaType = errors.New("codes: invalid media type")
	// ErrInvalidTimeZone reports that a string is not a valid IANA time zone name.
	ErrInvalidTimeZone = errors.New("codes: invalid time zone")
	// ErrInvalidUTCOffset reports that a string is not a valid ISO-8601 UTC offset under the active rules.
	ErrInvalidUTCOffset = errors.New("codes: invalid UTC offset")
)

func newError(reason string, cause error, message string, metadata map[string]string) error {
	info := aipstatus.ErrorInfo{
		Reason:   reason,
		Domain:   DefaultErrorDomain,
		Metadata: metadata,
	}
	return aipstatus.MustNew(aipstatus.CodeInvalidArgument, message, info).WithCause(cause)
}

func invalidUTF8Error() error {
	return newError(ReasonInvalidUTF8, ErrInvalidUTF8, "Input string must be valid UTF-8.", nil)
}

func notAllowedError(value string) error {
	return newError(
		ReasonNotAllowed,
		ErrNotAllowed,
		fmt.Sprintf("Value %q is not in the configured allowlist.", value),
		map[string]string{"value": value},
	)
}

func containsString(items []string, target string) bool {
	return slices.Contains(items, target)
}
