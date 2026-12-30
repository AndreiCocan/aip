package aiphttp

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/codes"
)

// LocaleOptions configures [AcceptLanguages], [RequestLocale], and
// [MiddlewareConfig.Locale].
// A nil pointer or zero value enforces [codes.DefaultMaxAcceptLanguageLength],
// [codes.DefaultMaxAcceptLanguageItems], and strict entry validation.
type LocaleOptions struct {
	// MaxLength overrides [codes.DefaultMaxAcceptLanguageLength] when positive.
	// Negative values fail with [ErrInvalidOption].
	MaxLength int
	// MaxItems overrides [codes.DefaultMaxAcceptLanguageItems] when positive.
	// Negative values fail with [ErrInvalidOption].
	MaxItems int
	// IgnoreInvalid skips malformed language entries and quality values instead of
	// returning [codes.ErrInvalidAcceptLanguage]. UTF-8, length, and item-count limits
	// are still enforced.
	IgnoreInvalid bool
}

type localeConfig struct {
	maxLen        int
	maxItems      int
	ignoreInvalid bool
}

func buildLocaleConfig(opts *LocaleOptions) (localeConfig, error) {
	if opts == nil {
		return buildLocaleConfigFromOption(LocaleOptions{})
	}
	return buildLocaleConfigFromOption(*opts)
}

func buildLocaleConfigFromOption(opt LocaleOptions) (localeConfig, error) {
	cfg := localeConfig{
		maxLen:        codes.DefaultMaxAcceptLanguageLength,
		maxItems:      codes.DefaultMaxAcceptLanguageItems,
		ignoreInvalid: opt.IgnoreInvalid,
	}
	if opt.MaxLength < 0 {
		return localeConfig{}, fmt.Errorf("%w: max Accept-Language length must not be negative", ErrInvalidOption)
	}
	if opt.MaxLength > 0 {
		cfg.maxLen = opt.MaxLength
	}
	if opt.MaxItems < 0 {
		return localeConfig{}, fmt.Errorf("%w: max Accept-Language items must not be negative", ErrInvalidOption)
	}
	if opt.MaxItems > 0 {
		cfg.maxItems = opt.MaxItems
	}
	return cfg, nil
}

// AcceptLanguages extracts and parses the HTTP Accept-Language header(s) on r
// via [codes.AcceptLanguageParser.Parse].
//
// Multiple Accept-Language header fields are joined with ", " after enforcing
// overflow-safe length bounds. It returns (nil, nil) when no Accept-Language
// header is present, or [ErrInvalidOption] if r is nil or any option is invalid.
// Header validation failures return structured [*aipstatus.Error] values whose
// causes wrap [codes.ErrAcceptLanguageTooLong], [codes.ErrInvalidUTF8],
// [codes.ErrTooManyLanguages], or [codes.ErrInvalidAcceptLanguage].
func AcceptLanguages(r *http.Request, opts *LocaleOptions) ([]codes.LanguagePreference, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: request must not be nil", ErrInvalidOption)
	}
	cfg, err := buildLocaleConfig(opts)
	if err != nil {
		return nil, err
	}
	return acceptLanguagesWithConfig(r, cfg)
}

func acceptLanguagesWithConfig(r *http.Request, cfg localeConfig) ([]codes.LanguagePreference, error) {
	if r.Header == nil {
		return nil, nil
	}
	vals := r.Header.Values(HeaderAcceptLanguage)
	if len(vals) == 0 {
		return nil, nil
	}
	parser := codes.AcceptLanguageParser{
		MaxLength:     cfg.maxLen,
		MaxItems:      cfg.maxItems,
		IgnoreInvalid: cfg.ignoreInvalid,
	}
	var (
		prefs []codes.LanguagePreference
		err   error
	)
	if len(vals) == 1 {
		prefs, err = parser.Parse(vals[0])
	} else {
		totalLen := 0
		for i, v := range vals {
			sepLen := 0
			if i > 0 {
				sepLen = 2
			}
			if sepLen > cfg.maxLen-totalLen || len(v) > cfg.maxLen-totalLen-sepLen {
				return nil, acceptLanguageTooLongError(cfg)
			}
			totalLen += sepLen + len(v)
		}
		var sb strings.Builder
		sb.Grow(totalLen)
		for i, v := range vals {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(v)
		}
		prefs, err = parser.Parse(sb.String())
	}
	if err != nil {
		return nil, aipstatus.WithField(aipstatus.WithDomain(err, DefaultErrorDomain), HeaderAcceptLanguage)
	}
	return prefs, nil
}

func acceptLanguageTooLongError(cfg localeConfig) error {
	return newFieldError(
		HeaderAcceptLanguage,
		codes.ReasonAcceptLanguageTooLong,
		codes.ErrAcceptLanguageTooLong,
		fmt.Sprintf("Accept-Language header exceeds maximum length of %d bytes.", cfg.maxLen),
		map[string]string{"max_length": strconv.Itoa(cfg.maxLen)},
	)
}

// RequestLocale parses the Accept-Language header(s) on r and negotiates the
// best supported language via [codes.NegotiateLanguage], returning
// (fallback, false, nil) when no supported language matches.
//
// Passing a nil r or invalid options returns [ErrInvalidOption].
func RequestLocale(r *http.Request, supported []codes.Language, fallback codes.Language, opts *LocaleOptions) (codes.Language, bool, error) {
	prefs, err := AcceptLanguages(r, opts)
	if err != nil {
		return codes.Language{}, false, err
	}
	lang, matched := codes.NegotiateLanguage(prefs, supported, fallback)
	return lang, matched, nil
}
