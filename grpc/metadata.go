package aipgrpc

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/metadata"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/codes"
	"github.com/AndreiCocan/aip/fields"
)

// FieldMaskOptions configures [ExtractFieldMask] and [InterceptorConfig.FieldMask].
// A nil pointer or zero value reads [MetadataKeyFieldMask] and enforces
// [DefaultMaxFieldMaskLength].
type FieldMaskOptions struct {
	// MetadataKey overrides [MetadataKeyFieldMask] when non-empty.
	// Valid keys consist of ASCII letters, digits, '_', '-', or '.', do not end in
	// "-bin", and are normalized to lowercase.
	MetadataKey string
	// MaxLength overrides [DefaultMaxFieldMaskLength] when positive.
	// Negative values fail with [ErrInvalidOption].
	MaxLength int
	// Parser forwards [fields.Parser] settings when parsing field masks.
	Parser fields.Parser
}

// SetFieldMaskOptions configures [SetFieldMask].
// A nil pointer or zero value writes under [MetadataKeyFieldMask].
type SetFieldMaskOptions struct {
	// MetadataKey overrides [MetadataKeyFieldMask] when non-empty.
	// Valid keys consist of ASCII letters, digits, '_', '-', or '.', do not end in
	// "-bin", and are normalized to lowercase.
	MetadataKey string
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
	metadataKey string
	maxLen      int
	maskParser  fields.Parser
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
		metadataKey: MetadataKeyFieldMask,
		maxLen:      DefaultMaxFieldMaskLength,
	}
	if opt.MetadataKey != "" {
		normalized, ok := normalizeFieldMaskMetadataKey(opt.MetadataKey)
		if !ok {
			return fieldMaskConfig{}, fmt.Errorf("%w: invalid field mask metadata key %q", ErrInvalidOption, opt.MetadataKey)
		}
		cfg.metadataKey = normalized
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

func normalizeFieldMaskMetadataKey(key string) (string, bool) {
	if key == "" {
		return "", false
	}
	for i := range len(key) {
		b := key[i]
		isValid := (b >= '0' && b <= '9') ||
			(b >= 'a' && b <= 'z') ||
			(b >= 'A' && b <= 'Z') ||
			b == '_' || b == '-' || b == '.'
		if !isValid {
			return "", false
		}
	}
	lower := strings.ToLower(key)
	if strings.HasSuffix(lower, "-bin") {
		return "", false
	}
	return lower, true
}

// ExtractFieldMask extracts and parses a side-channel partial-response [fields.Mask]
// from incoming gRPC metadata on ctx (default key [MetadataKeyFieldMask]).
//
// Multiple metadata values for the key are trimmed of optional ASCII whitespace and
// joined with commas after verifying the combined byte length. When the metadata key
// is absent, ExtractFieldMask returns ([fields.Omitted], nil); an explicitly present
// empty value returns ([fields.Empty], nil). Passing a nil ctx or invalid options
// returns [ErrInvalidOption]; validation failures return [*aipstatus.Error] wrapping
// [ErrFieldMaskTooLong], [ErrInvalidUTF8], or a [fields.Parse] validation error.
func ExtractFieldMask(ctx context.Context, opts *FieldMaskOptions) (fields.Mask, error) {
	if ctx == nil {
		return fields.Omitted(), fmt.Errorf("%w: context must not be nil", ErrInvalidOption)
	}
	cfg, err := buildFieldMaskConfig(opts)
	if err != nil {
		return fields.Omitted(), err
	}
	return extractFieldMaskWithConfig(ctx, cfg)
}

func extractFieldMaskWithConfig(ctx context.Context, cfg fieldMaskConfig) (fields.Mask, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return fields.Omitted(), nil
	}
	vals := md.Get(cfg.metadataKey)
	if len(vals) == 0 {
		return fields.Omitted(), nil
	}

	raw, err := joinFieldMaskValues(vals, cfg)
	if err != nil {
		return fields.Omitted(), err
	}
	if !utf8.ValidString(raw) {
		return fields.Omitted(), newFieldError(
			cfg.metadataKey,
			ReasonInvalidUTF8,
			ErrInvalidUTF8,
			"Field mask must be valid UTF-8.",
			nil,
		)
	}

	mask, err := cfg.maskParser.Parse(raw)
	if err != nil {
		return fields.Omitted(), aipstatus.WithField(aipstatus.WithDomain(err, DefaultErrorDomain), cfg.metadataKey)
	}
	return mask, nil
}

func joinFieldMaskValues(vals []string, cfg fieldMaskConfig) (string, error) {
	if len(vals) == 1 {
		trimmed := trimOWS(vals[0])
		if len(trimmed) > cfg.maxLen {
			return "", fieldMaskTooLongError(cfg)
		}
		return trimmed, nil
	}
	totalLen := 0
	for i, v := range vals {
		trimmedLen := len(trimOWS(v))
		sepLen := 0
		if i > 0 {
			sepLen = 1
		}
		if sepLen > cfg.maxLen-totalLen || trimmedLen > cfg.maxLen-totalLen-sepLen {
			return "", fieldMaskTooLongError(cfg)
		}
		totalLen += sepLen + trimmedLen
	}
	var sb strings.Builder
	sb.Grow(totalLen)
	for i, v := range vals {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(trimOWS(v))
	}
	return sb.String(), nil
}

func fieldMaskTooLongError(cfg fieldMaskConfig) error {
	return newFieldError(
		cfg.metadataKey,
		ReasonFieldMaskTooLong,
		ErrFieldMaskTooLong,
		fmt.Sprintf("Field mask exceeds maximum length of %d bytes.", cfg.maxLen),
		map[string]string{"max_length": strconv.Itoa(cfg.maxLen)},
	)
}

// SetFieldMask writes mask into outgoing gRPC metadata on ctx under the
// configured metadata key (default [MetadataKeyFieldMask]) without mutating any
// existing metadata map attached to ctx.
//
// When mask is omitted ([fields.Mask.IsOmitted]), SetFieldMask deletes the key
// from a copy of outgoing metadata, or returns ctx unchanged without allocating
// when the key is absent. An explicitly empty mask sets the key to "". It
// returns an error wrapping [ErrInvalidOption] if ctx is nil or any option is
// invalid.
func SetFieldMask(ctx context.Context, mask fields.Mask, opts *SetFieldMaskOptions) (context.Context, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: context must not be nil", ErrInvalidOption)
	}
	key := MetadataKeyFieldMask
	if opts != nil && opts.MetadataKey != "" {
		normalized, valid := normalizeFieldMaskMetadataKey(opts.MetadataKey)
		if !valid {
			return nil, fmt.Errorf("%w: invalid field mask metadata key %q", ErrInvalidOption, opts.MetadataKey)
		}
		key = normalized
	}

	if mask.IsOmitted() {
		if len(metadata.ValueFromOutgoingContext(ctx, key)) == 0 {
			return ctx, nil
		}
		md, ok := metadata.FromOutgoingContext(ctx)
		if !ok {
			return ctx, nil
		}
		copied := md.Copy()
		delete(copied, key)
		return metadata.NewOutgoingContext(ctx, copied), nil
	}

	md, ok := metadata.FromOutgoingContext(ctx)
	var copied metadata.MD
	if ok {
		copied = md.Copy()
	} else {
		copied = make(metadata.MD, 1)
	}
	copied[key] = []string{mask.String()}
	return metadata.NewOutgoingContext(ctx, copied), nil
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
		return localeConfig{}, fmt.Errorf("%w: max accept-language length must not be negative", ErrInvalidOption)
	}
	if opt.MaxLength > 0 {
		cfg.maxLen = opt.MaxLength
	}
	if opt.MaxItems < 0 {
		return localeConfig{}, fmt.Errorf("%w: max accept-language items must not be negative", ErrInvalidOption)
	}
	if opt.MaxItems > 0 {
		cfg.maxItems = opt.MaxItems
	}
	return cfg, nil
}

// AcceptLanguages extracts and parses the incoming accept-language metadata
// value(s) on ctx via [codes.AcceptLanguageParser.Parse].
//
// Multiple metadata values are joined with ", " after verifying the combined
// byte length without overflowing. It returns (nil, nil) when no accept-language
// metadata is present, or [ErrInvalidOption] if ctx is nil or any option is
// invalid. Validation failures return structured [*aipstatus.Error] values whose
// causes wrap [codes.ErrAcceptLanguageTooLong], [codes.ErrInvalidUTF8],
// [codes.ErrTooManyLanguages], or [codes.ErrInvalidAcceptLanguage].
func AcceptLanguages(ctx context.Context, opts *LocaleOptions) ([]codes.LanguagePreference, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: context must not be nil", ErrInvalidOption)
	}
	cfg, err := buildLocaleConfig(opts)
	if err != nil {
		return nil, err
	}
	return acceptLanguagesWithConfig(ctx, cfg)
}

func acceptLanguagesWithConfig(ctx context.Context, cfg localeConfig) ([]codes.LanguagePreference, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, nil
	}
	vals := md.Get(MetadataKeyAcceptLanguage)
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
		return nil, aipstatus.WithField(aipstatus.WithDomain(err, DefaultErrorDomain), MetadataKeyAcceptLanguage)
	}
	return prefs, nil
}

func acceptLanguageTooLongError(cfg localeConfig) error {
	return newFieldError(
		MetadataKeyAcceptLanguage,
		codes.ReasonAcceptLanguageTooLong,
		codes.ErrAcceptLanguageTooLong,
		fmt.Sprintf("Accept-Language metadata exceeds maximum length of %d bytes.", cfg.maxLen),
		map[string]string{"max_length": strconv.Itoa(cfg.maxLen)},
	)
}

// RequestLocale parses the incoming accept-language metadata on ctx and
// negotiates the best supported language via [codes.NegotiateLanguage],
// returning (fallback, false, nil) when no supported language matches.
//
// Passing a nil ctx or invalid options returns [ErrInvalidOption].
func RequestLocale(ctx context.Context, supported []codes.Language, fallback codes.Language, opts *LocaleOptions) (codes.Language, bool, error) {
	prefs, err := AcceptLanguages(ctx, opts)
	if err != nil {
		return codes.Language{}, false, err
	}
	lang, matched := codes.NegotiateLanguage(prefs, supported, fallback)
	return lang, matched, nil
}

// SetAcceptLanguage writes langs as a comma-separated [MetadataKeyAcceptLanguage]
// value into outgoing gRPC metadata on ctx without mutating any existing
// metadata map attached to ctx.
//
// When no languages are provided, SetAcceptLanguage deletes the key from a copy
// of outgoing metadata, or returns ctx unchanged without allocating when the key
// is absent. It returns an error wrapping [ErrInvalidOption] if ctx is nil or
// any language is the zero [codes.Language].
func SetAcceptLanguage(ctx context.Context, langs ...codes.Language) (context.Context, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: context must not be nil", ErrInvalidOption)
	}
	if len(langs) == 0 {
		if len(metadata.ValueFromOutgoingContext(ctx, MetadataKeyAcceptLanguage)) == 0 {
			return ctx, nil
		}
		md, ok := metadata.FromOutgoingContext(ctx)
		if !ok {
			return ctx, nil
		}
		copied := md.Copy()
		delete(copied, MetadataKeyAcceptLanguage)
		return metadata.NewOutgoingContext(ctx, copied), nil
	}

	totalLen := 0
	for i, lang := range langs {
		if lang.IsZero() {
			return nil, fmt.Errorf("%w: language at index %d must not be zero", ErrInvalidOption, i)
		}
		if i > 0 {
			totalLen += 2
		}
		totalLen += len(lang.String())
	}

	var val string
	if len(langs) == 1 {
		val = langs[0].String()
	} else {
		var sb strings.Builder
		sb.Grow(totalLen)
		for i, lang := range langs {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(lang.String())
		}
		val = sb.String()
	}

	md, ok := metadata.FromOutgoingContext(ctx)
	var copied metadata.MD
	if ok {
		copied = md.Copy()
	} else {
		copied = make(metadata.MD, 1)
	}
	copied[MetadataKeyAcceptLanguage] = []string{val}
	return metadata.NewOutgoingContext(ctx, copied), nil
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
