package aiphttp

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/fields"
)

// FieldMaskPrecedence controls how [ExtractFieldMask] resolves requests that
// supply a field mask in both URL query parameters and HTTP headers.
type FieldMaskPrecedence uint8

const (
	// FieldMaskPrecedenceRejectConflict rejects requests specifying both query and header
	// field masks with [ErrConflictingFieldMask]. This is the default.
	FieldMaskPrecedenceRejectConflict FieldMaskPrecedence = iota
	// FieldMaskPrecedenceQuery selects the URL query parameter when both sources are present.
	FieldMaskPrecedenceQuery
	// FieldMaskPrecedenceHeader selects the HTTP header when both sources are present.
	FieldMaskPrecedenceHeader
)

// FieldMaskOptions configures [ExtractFieldMask] and [MiddlewareConfig.FieldMask].
// A nil pointer or zero value reads [QueryParamFieldMask] and [HeaderFieldMask],
// rejects conflicts, and enforces [DefaultMaxFieldMaskLength].
type FieldMaskOptions struct {
	// QueryParam overrides [QueryParamFieldMask] when non-empty.
	// Must be valid UTF-8 without control characters, whitespace, '&', '=', or ';'.
	QueryParam string
	// Header overrides [HeaderFieldMask] when non-empty. Must be a valid HTTP token name.
	Header string
	// DisableQuery disables reading field masks from URL query parameters.
	DisableQuery bool
	// DisableHeader disables reading field masks from HTTP headers.
	DisableHeader bool
	// Precedence selects conflict resolution when both query and header masks are present.
	// Values outside the defined constants fail with [ErrInvalidOption].
	Precedence FieldMaskPrecedence
	// MaxLength overrides [DefaultMaxFieldMaskLength] when positive.
	// Negative values fail with [ErrInvalidOption].
	MaxLength int
	// Parser forwards [fields.Parser] settings when parsing field masks.
	Parser fields.Parser
}

type fieldMaskConfig struct {
	queryParam    string
	headerName    string
	disableQuery  bool
	disableHeader bool
	precedence    FieldMaskPrecedence
	maxLen        int
	parser        fields.Parser
}

func validateFieldMaskParseOptions(p fields.Parser) error {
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
		queryParam:    QueryParamFieldMask,
		headerName:    HeaderFieldMask,
		disableQuery:  opt.DisableQuery,
		disableHeader: opt.DisableHeader,
		maxLen:        DefaultMaxFieldMaskLength,
	}
	if opt.QueryParam != "" {
		if !isValidQueryParamName(opt.QueryParam) {
			return fieldMaskConfig{}, fmt.Errorf("%w: field mask query parameter name must be non-empty valid UTF-8 without whitespace", ErrInvalidOption)
		}
		cfg.queryParam = opt.QueryParam
	}
	if opt.Header != "" {
		if !isValidHeaderName(opt.Header) {
			return fieldMaskConfig{}, fmt.Errorf("%w: invalid HTTP header name %q", ErrInvalidOption, opt.Header)
		}
		cfg.headerName = opt.Header
	}
	switch opt.Precedence {
	case FieldMaskPrecedenceRejectConflict, FieldMaskPrecedenceQuery, FieldMaskPrecedenceHeader:
		cfg.precedence = opt.Precedence
	default:
		return fieldMaskConfig{}, fmt.Errorf("%w: invalid field mask precedence %d", ErrInvalidOption, opt.Precedence)
	}
	if opt.MaxLength < 0 {
		return fieldMaskConfig{}, fmt.Errorf("%w: max field mask length must not be negative", ErrInvalidOption)
	}
	if opt.MaxLength > 0 {
		cfg.maxLen = opt.MaxLength
	}
	if err := validateFieldMaskParseOptions(opt.Parser); err != nil {
		return fieldMaskConfig{}, err
	}
	cfg.parser = opt.Parser
	return cfg, nil
}

// ExtractFieldMask extracts and parses a side-channel partial-response [fields.Mask]
// from r's URL query parameter (default [QueryParamFieldMask]) and/or HTTP header
// (default [HeaderFieldMask]).
//
// When neither source is present, ExtractFieldMask returns ([fields.Omitted], nil).
// An explicitly present empty value returns ([fields.Empty], nil). When both sources
// are present, ExtractFieldMask returns an [*aipstatus.Error] wrapping
// [ErrConflictingFieldMask] unless [FieldMaskOptions.Precedence] selects query or
// header precedence. Passing a nil r or invalid options returns [ErrInvalidOption].
func ExtractFieldMask(r *http.Request, opts *FieldMaskOptions) (fields.Mask, error) {
	if r == nil {
		return fields.Omitted(), fmt.Errorf("%w: request must not be nil", ErrInvalidOption)
	}
	cfg, err := buildFieldMaskConfig(opts)
	if err != nil {
		return fields.Omitted(), err
	}
	return extractFieldMaskWithConfig(r, cfg)
}

func extractFieldMaskWithConfig(r *http.Request, cfg fieldMaskConfig) (fields.Mask, error) {
	var queryVal string
	var hasQuery bool
	if !cfg.disableQuery && r.URL != nil && r.URL.RawQuery != "" {
		var err error
		queryVal, hasQuery, err = extractSingleQueryParam(r.URL.RawQuery, cfg.queryParam)
		if err != nil {
			return fields.Omitted(), err
		}
	}

	var headerVal string
	var hasHeader bool
	if !hasQuery || cfg.precedence != FieldMaskPrecedenceQuery {
		var err error
		headerVal, hasHeader, err = extractFieldMaskHeader(r, cfg)
		if err != nil {
			return fields.Omitted(), err
		}
	}
	if !hasQuery && !hasHeader {
		return fields.Omitted(), nil
	}

	raw, sourceField, err := resolveFieldMaskSource(queryVal, hasQuery, headerVal, hasHeader, cfg)
	if err != nil {
		return fields.Omitted(), err
	}
	if len(raw) > cfg.maxLen {
		return fields.Omitted(), fieldMaskTooLongError(sourceField, cfg)
	}
	if !utf8.ValidString(raw) {
		return fields.Omitted(), newFieldError(
			sourceField,
			ReasonInvalidUTF8,
			ErrInvalidUTF8,
			"Field mask must be valid UTF-8.",
			nil,
		)
	}

	mask, err := cfg.parser.Parse(raw)
	if err != nil {
		return fields.Omitted(), aipstatus.WithField(aipstatus.WithDomain(err, DefaultErrorDomain), sourceField)
	}
	return mask, nil
}

func extractFieldMaskHeader(r *http.Request, cfg fieldMaskConfig) (string, bool, error) {
	if cfg.disableHeader || r.Header == nil {
		return "", false, nil
	}
	vals := r.Header.Values(cfg.headerName)
	if len(vals) == 0 {
		return "", false, nil
	}
	if len(vals) == 1 {
		trimmed := trimOWS(vals[0])
		if len(trimmed) > cfg.maxLen {
			return "", false, fieldMaskTooLongError(cfg.headerName, cfg)
		}
		return trimmed, true, nil
	}
	totalLen := 0
	for i, v := range vals {
		trimmedLen := len(trimOWS(v))
		sepLen := 0
		if i > 0 {
			sepLen = 1
		}
		if sepLen > cfg.maxLen-totalLen || trimmedLen > cfg.maxLen-totalLen-sepLen {
			return "", false, fieldMaskTooLongError(cfg.headerName, cfg)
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
	return sb.String(), true, nil
}

func fieldMaskTooLongError(sourceField string, cfg fieldMaskConfig) error {
	return newFieldError(
		sourceField,
		ReasonFieldMaskTooLong,
		ErrFieldMaskTooLong,
		fmt.Sprintf("Field mask exceeds maximum length of %d bytes.", cfg.maxLen),
		map[string]string{"max_length": strconv.Itoa(cfg.maxLen)},
	)
}

func resolveFieldMaskSource(queryVal string, hasQuery bool, headerVal string, hasHeader bool, cfg fieldMaskConfig) (string, string, error) {
	if hasQuery && hasHeader {
		switch cfg.precedence {
		case FieldMaskPrecedenceQuery:
			return queryVal, cfg.queryParam, nil
		case FieldMaskPrecedenceHeader:
			return headerVal, cfg.headerName, nil
		default:
			return "", "", newFieldError(
				cfg.headerName,
				ReasonConflictingFieldMask,
				ErrConflictingFieldMask,
				fmt.Sprintf("Field mask cannot be specified in both query parameter %q and header %q.", cfg.queryParam, cfg.headerName),
				map[string]string{"query_param": cfg.queryParam, "header": cfg.headerName},
			)
		}
	}
	if hasHeader {
		return headerVal, cfg.headerName, nil
	}
	return queryVal, cfg.queryParam, nil
}

func extractSingleQueryParam(rawQuery, target string) (string, bool, error) {
	var found bool
	var value string
	rem := rawQuery

	for rem != "" {
		var part string
		part, rem, _ = strings.Cut(rem, "&")
		if part == "" {
			continue
		}
		if strings.ContainsRune(part, ';') {
			return "", false, newFieldError(
				"",
				ReasonInvalidQuery,
				ErrInvalidQuery,
				"Query string must not contain semicolons.",
				nil,
			)
		}

		rawKey, rawVal, _ := strings.Cut(part, "=")
		key, err := fastQueryUnescape(rawKey)
		if err != nil {
			return "", false, newFieldError(
				"",
				ReasonInvalidQuery,
				ErrInvalidQuery,
				"Query string contains invalid percent-encoding.",
				nil,
			)
		}
		if key != target {
			continue
		}
		if found {
			return "", false, newFieldError(
				target,
				ReasonDuplicateQueryParam,
				ErrDuplicateQueryParam,
				fmt.Sprintf("Duplicate query parameter %q.", target),
				map[string]string{"param": target},
			)
		}
		val, err := fastQueryUnescape(rawVal)
		if err != nil {
			return "", false, newFieldError(
				target,
				ReasonInvalidQuery,
				ErrInvalidQuery,
				fmt.Sprintf("Query parameter %q contains invalid percent-encoding.", target),
				map[string]string{"param": target},
			)
		}
		if !utf8.ValidString(val) {
			return "", false, newFieldError(
				target,
				ReasonInvalidUTF8,
				ErrInvalidUTF8,
				fmt.Sprintf("Query parameter %q must be valid UTF-8.", target),
				map[string]string{"param": target},
			)
		}
		found = true
		value = val
	}
	return value, found, nil
}

func fastQueryUnescape(s string) (string, error) {
	if !strings.ContainsAny(s, "%+") {
		return s, nil
	}
	return url.QueryUnescape(s)
}

func isValidQueryParamName(name string) bool {
	if name == "" || !utf8.ValidString(name) {
		return false
	}
	for i := range len(name) {
		b := name[i]
		if b <= 0x20 || b == 0x7f || b == '&' || b == '=' || b == ';' {
			return false
		}
	}
	return true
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
