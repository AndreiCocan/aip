package aipconnect

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect/v2"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/codes"
	"github.com/AndreiCocan/aip/fields"
)

// FieldMaskOptions configures [ExtractFieldMask] and [InterceptorConfig.FieldMask].
// A nil pointer or zero value reads [HeaderFieldMask] and enforces
// [DefaultMaxFieldMaskLength].
type FieldMaskOptions struct {
	// Header overrides [HeaderFieldMask] when non-empty. Must be a valid HTTP token name.
	Header string
	// MaxLength overrides [DefaultMaxFieldMaskLength] when positive.
	// Negative values fail with [ErrInvalidOption].
	MaxLength int
	// Parser forwards [fields.Parser] settings when parsing field masks.
	Parser fields.Parser
}

// SetFieldMaskOptions configures [SetFieldMask].
// A nil pointer or zero value writes under [HeaderFieldMask].
type SetFieldMaskOptions struct {
	// Header overrides [HeaderFieldMask] when non-empty. Must be a valid HTTP token name.
	Header string
}

// LocaleOptions configures [AcceptLanguages], [RequestLocale], and
// [InterceptorConfig.Locale].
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

type fieldMaskConfig struct {
	headerName string
	maxLen     int
	maskParser fields.Parser
}

func validateFieldMaskParser(p fields.Parser) error {
	if p == (fields.Parser{}) {
		return nil
	}
	if _, err := p.Parse(""); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidOption, err)
	}
	return nil
}

func buildFieldMaskConfig(opts *FieldMaskOptions) (fieldMaskConfig, error) {
	if opts == nil {
		return buildFieldMaskConfigFromOption(FieldMaskOptions{})
	}
	return buildFieldMaskConfigFromOption(*opts)
}

func buildFieldMaskConfigFromOption(opt FieldMaskOptions) (fieldMaskConfig, error) {
	cfg := fieldMaskConfig{
		headerName: HeaderFieldMask,
		maxLen:     DefaultMaxFieldMaskLength,
	}
	if opt.Header != "" {
		if !isValidHeaderName(opt.Header) {
			return fieldMaskConfig{}, fmt.Errorf("%w: invalid HTTP header name %q", ErrInvalidOption, opt.Header)
		}
		cfg.headerName = opt.Header
	}
	if opt.MaxLength < 0 {
		return fieldMaskConfig{}, fmt.Errorf("%w: max field mask length must not be negative", ErrInvalidOption)
	}
	if opt.MaxLength > 0 {
		cfg.maxLen = opt.MaxLength
	}
	if err := validateFieldMaskParser(opt.Parser); err != nil {
		return fieldMaskConfig{}, err
	}
	cfg.maskParser = opt.Parser
	return cfg, nil
}

// ExtractFieldMask extracts and parses a side-channel partial-response [fields.Mask]
// from hdr (default header [HeaderFieldMask]).
//
// When hdr is nil or the header is absent, ExtractFieldMask returns ([fields.Omitted], nil).
// An explicitly present empty or whitespace-only header value returns ([fields.Empty], nil).
// Multiple header values are joined with commas after checking raw byte length bounds
// and trimming optional whitespace before allocation. Invalid options return
// [ErrInvalidOption]; validation failures return an [*aipstatus.Error] wrapping
// [ErrFieldMaskTooLong], [ErrInvalidUTF8], or a [fields] parse error.
func ExtractFieldMask(hdr *connect.Header, opts *FieldMaskOptions) (fields.Mask, error) {
	cfg, err := buildFieldMaskConfig(opts)
	if err != nil {
		return fields.Omitted(), err
	}
	return extractFieldMaskWithConfig(hdr, &cfg)
}

func extractFieldMaskWithConfig(hdr *connect.Header, cfg *fieldMaskConfig) (fields.Mask, error) {
	if hdr == nil {
		return fields.Omitted(), nil
	}
	vals := hdr.Values(cfg.headerName)
	if len(vals) == 0 {
		return fields.Omitted(), nil
	}

	raw, err := joinFieldMaskValues(vals, cfg)
	if err != nil {
		return fields.Omitted(), err
	}

	if !utf8.ValidString(raw) {
		return fields.Omitted(), newFieldError(
			cfg.headerName,
			ReasonInvalidUTF8,
			ErrInvalidUTF8,
			"Field mask must be valid UTF-8.",
			nil,
		)
	}

	mask, err := cfg.maskParser.Parse(raw)
	if err != nil {
		return fields.Omitted(), aipstatus.WithField(aipstatus.WithDomain(err, DefaultErrorDomain), cfg.headerName)
	}
	return mask, nil
}

func joinFieldMaskValues(vals []string, cfg *fieldMaskConfig) (string, error) {
	if len(vals) == 1 {
		if len(vals[0]) > cfg.maxLen {
			return "", fieldMaskTooLongError(cfg)
		}
		return trimOWS(vals[0]), nil
	}
	rawLen := 0
	trimmedLen := 0
	for i, v := range vals {
		partLen := len(v)
		sepLen := 0
		if i > 0 {
			sepLen = 1
		}
		if sepLen > cfg.maxLen-rawLen || partLen > cfg.maxLen-rawLen-sepLen {
			return "", fieldMaskTooLongError(cfg)
		}
		rawLen += sepLen + partLen
		trimmedLen += sepLen + len(trimOWS(v))
	}
	var sb strings.Builder
	sb.Grow(trimmedLen)
	for i, v := range vals {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(trimOWS(v))
	}
	return sb.String(), nil
}

func fieldMaskTooLongError(cfg *fieldMaskConfig) error {
	return newFieldError(
		cfg.headerName,
		ReasonFieldMaskTooLong,
		ErrFieldMaskTooLong,
		fmt.Sprintf("Field mask exceeds maximum length of %d bytes.", cfg.maxLen),
		map[string]string{"max_length": strconv.Itoa(cfg.maxLen)},
	)
}

// SetFieldMask writes mask into hdr under the configured header name (default
// [HeaderFieldMask]).
//
// When mask is omitted ([fields.Mask.IsOmitted]), SetFieldMask deletes the header
// from hdr. An explicitly empty mask sets the header to "". It returns an error
// wrapping [ErrInvalidOption] if hdr is nil or any option is invalid.
func SetFieldMask(hdr *connect.Header, mask fields.Mask, opts *SetFieldMaskOptions) error {
	if hdr == nil {
		return fmt.Errorf("%w: header must not be nil", ErrInvalidOption)
	}
	headerName := HeaderFieldMask
	if opts != nil && opts.Header != "" {
		if !isValidHeaderName(opts.Header) {
			return fmt.Errorf("%w: invalid HTTP header name %q", ErrInvalidOption, opts.Header)
		}
		headerName = opts.Header
	}
	if mask.IsOmitted() {
		hdr.Delete(headerName)
		return nil
	}
	hdr.Set(headerName, mask.String())
	return nil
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

// AcceptLanguages extracts and parses the Accept-Language header value(s) from
// hdr via [codes.AcceptLanguageParser.Parse].
//
// Multiple header fields are joined with ", " after enforcing overflow-safe
// length bounds. It returns (nil, nil) when hdr is nil or no Accept-Language
// header is present, or [ErrInvalidOption] if any option is invalid.
// Validation failures return structured [*aipstatus.Error] values whose causes
// wrap [codes.ErrAcceptLanguageTooLong], [codes.ErrInvalidUTF8],
// [codes.ErrTooManyLanguages], or [codes.ErrInvalidAcceptLanguage].
func AcceptLanguages(hdr *connect.Header, opts *LocaleOptions) ([]codes.LanguagePreference, error) {
	cfg, err := buildLocaleConfig(opts)
	if err != nil {
		return nil, err
	}
	return acceptLanguagesWithConfig(hdr, cfg)
}

func acceptLanguagesWithConfig(hdr *connect.Header, cfg localeConfig) ([]codes.LanguagePreference, error) {
	if hdr == nil {
		return nil, nil
	}
	vals := hdr.Values(HeaderAcceptLanguage)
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
			partLen := len(v)
			sepLen := 0
			if i > 0 {
				sepLen = 2
			}
			if sepLen > cfg.maxLen-totalLen || partLen > cfg.maxLen-totalLen-sepLen {
				return nil, acceptLanguageTooLongError(cfg)
			}
			totalLen += sepLen + partLen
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

// RequestLocale parses the Accept-Language header(s) from hdr and negotiates
// the best supported language via [codes.NegotiateLanguage], returning
// (fallback, false, nil) when no supported language matches.
//
// Invalid options return [ErrInvalidOption].
func RequestLocale(hdr *connect.Header, supported []codes.Language, fallback codes.Language, opts *LocaleOptions) (codes.Language, bool, error) {
	prefs, err := AcceptLanguages(hdr, opts)
	if err != nil {
		return codes.Language{}, false, err
	}
	lang, matched := codes.NegotiateLanguage(prefs, supported, fallback)
	return lang, matched, nil
}

// SetAcceptLanguage formats langs as a comma-separated Accept-Language header on hdr.
//
// When no languages are provided, SetAcceptLanguage deletes the Accept-Language header
// from hdr. It returns an error wrapping [ErrInvalidOption] if hdr is nil or any
// language is the zero [codes.Language].
func SetAcceptLanguage(hdr *connect.Header, langs ...codes.Language) error {
	if hdr == nil {
		return fmt.Errorf("%w: header must not be nil", ErrInvalidOption)
	}
	if len(langs) == 0 {
		hdr.Delete(HeaderAcceptLanguage)
		return nil
	}
	totalLen := 0
	for i, lang := range langs {
		if lang.IsZero() {
			return fmt.Errorf("%w: language at index %d must not be zero", ErrInvalidOption, i)
		}
		if i > 0 {
			totalLen += 2
		}
		totalLen += len(lang.String())
	}
	if len(langs) == 1 {
		hdr.Set(HeaderAcceptLanguage, langs[0].String())
		return nil
	}
	var sb strings.Builder
	sb.Grow(totalLen)
	for i, lang := range langs {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(lang.String())
	}
	hdr.Set(HeaderAcceptLanguage, sb.String())
	return nil
}

func trimOWS(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}

func isValidHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := range len(name) {
		if !isHTTPTokenChar(name[i]) {
			return false
		}
	}
	return true
}

func isHTTPTokenChar(b byte) bool {
	if isASCIIAlpha(b) || isASCIIDigit(b) {
		return true
	}
	switch b {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}
