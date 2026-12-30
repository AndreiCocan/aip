package codes

import (
	"fmt"
	"maps"
	"mime"
	"strings"
	"unicode/utf8"
)

// MediaTypeParser configures IANA media type validation and canonicalization.
//
// The zero value parses type, subtype, and parameter names case-insensitively,
// permits media type parameters, enforces the 11 IANA registered top-level types,
// and applies no allowlist. Invalid Allowed entries fail with [ErrInvalidOption].
type MediaTypeParser struct {
	// CaseSensitive requires type, subtype, and parameter names to already be lowercase.
	CaseSensitive bool
	// DisableParameters rejects media types containing semicolon-delimited parameters.
	DisableParameters bool
	// DisableRegisteredTopLevel allows unregistered top-level media types while still enforcing RFC 6838 syntax.
	DisableRegisteredTopLevel bool
	// Allowed restricts parsed [MediaType.Essence] values to the listed media types when non-empty.
	Allowed []string
}

// MediaType is an immutable, validated IANA media type consisting of a top-level type,
// a subtype, and optional parameters.
//
// MediaType values are safe for concurrent read access. Because parameters are stored
// in a map, callers should compare values with [MediaType.Equal] rather than ==.
// The zero value represents an unset media type ([MediaType.IsZero] returns true).
type MediaType struct {
	typ       string
	subtype   string
	essence   string
	formatted string
	params    map[string]string
}

// Parse validates and canonicalizes s as an IANA media type using p's rules.
func (p MediaTypeParser) Parse(s string) (MediaType, error) {
	var allowed []string
	if len(p.Allowed) > 0 {
		inner := p
		inner.Allowed = nil
		allowed = make([]string, len(p.Allowed))
		for i, raw := range p.Allowed {
			parsed, err := parseMediaTypeCore(raw, inner)
			if err != nil {
				return MediaType{}, fmt.Errorf("%w: invalid allowed media type %q", ErrInvalidOption, raw)
			}
			allowed[i] = parsed.essence
		}
	}

	mt, err := parseMediaTypeCore(s, p)
	if err != nil {
		return MediaType{}, err
	}
	if len(allowed) > 0 && !containsString(allowed, mt.essence) {
		return MediaType{}, notAllowedError(mt.essence)
	}
	return mt, nil
}

// MustParse calls [MediaTypeParser.Parse] and panics if validation fails.
func (p MediaTypeParser) MustParse(s string) MediaType {
	mt, err := p.Parse(s)
	if err != nil {
		panic(err)
	}
	return mt
}

// ParseMediaType validates and canonicalizes an IANA media type string using default rules.
// Use [MediaTypeParser] for allowlists, parameter restrictions, or unregistered top-level types.
func ParseMediaType(s string) (MediaType, error) {
	return parseMediaTypeCore(s, MediaTypeParser{})
}

// MustParseMediaType calls [ParseMediaType] and panics if validation fails.
func MustParseMediaType(s string) MediaType {
	mt, err := ParseMediaType(s)
	if err != nil {
		panic(err)
	}
	return mt
}

func parseMediaTypeCore(s string, p MediaTypeParser) (MediaType, error) {
	if !utf8.ValidString(s) {
		return MediaType{}, invalidUTF8Error()
	}
	if s == "" || strings.TrimSpace(s) != s {
		return MediaType{}, newError(ReasonInvalidMediaType, ErrInvalidMediaType, "Media type must not be empty or contain leading or trailing whitespace.", nil)
	}

	mediaPart, paramPart, hasSemi := strings.Cut(s, ";")
	if p.DisableParameters && hasSemi {
		return MediaType{}, newError(ReasonInvalidMediaType, ErrInvalidMediaType, "Media type parameters are not allowed.", nil)
	}

	mediaTrimmed := strings.TrimRight(mediaPart, " \t")
	rawType, rawSubtype, hasSlash := strings.Cut(mediaTrimmed, "/")
	if !hasSlash || !isValidRestrictedMediaName(rawType) || !isValidRestrictedMediaName(rawSubtype) {
		return MediaType{}, newError(ReasonInvalidMediaType, ErrInvalidMediaType, fmt.Sprintf("Invalid media type %q.", s), nil)
	}

	if p.CaseSensitive {
		if hasASCIIUpper(rawType) || hasASCIIUpper(rawSubtype) || (hasSemi && hasUpperParamName(paramPart)) {
			return MediaType{}, newError(ReasonInvalidMediaType, ErrInvalidMediaType, fmt.Sprintf("Media type %q must use lowercase type, subtype, and parameter names.", s), nil)
		}
	}

	essence, params, err := mime.ParseMediaType(s)
	if err != nil {
		return MediaType{}, newError(ReasonInvalidMediaType, ErrInvalidMediaType, fmt.Sprintf("Invalid media type %q.", s), nil)
	}
	if p.DisableParameters && len(params) > 0 {
		return MediaType{}, newError(ReasonInvalidMediaType, ErrInvalidMediaType, "Media type parameters are not allowed.", nil)
	}

	typ, subtype, ok := strings.Cut(essence, "/")
	if !ok {
		return MediaType{}, newError(ReasonInvalidMediaType, ErrInvalidMediaType, fmt.Sprintf("Invalid media type %q.", s), nil)
	}
	if !p.DisableRegisteredTopLevel && !isRegisteredTopLevelMediaType(typ) {
		return MediaType{}, newError(ReasonInvalidMediaType, ErrInvalidMediaType, fmt.Sprintf("Unregistered top-level media type %q.", typ), nil)
	}

	var formatted string
	if len(params) == 0 {
		params = nil
		formatted = essence
	} else {
		formatted = mime.FormatMediaType(essence, params)
		if formatted == "" {
			return MediaType{}, newError(ReasonInvalidMediaType, ErrInvalidMediaType, fmt.Sprintf("Invalid media type %q.", s), nil)
		}
	}

	return MediaType{
		typ:       typ,
		subtype:   subtype,
		essence:   essence,
		formatted: formatted,
		params:    params,
	}, nil
}

func isValidRestrictedMediaName(s string) bool {
	if len(s) == 0 || len(s) > 127 {
		return false
	}
	if !isASCIILetter(s[0]) && !isASCIIDigit(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		b := s[i]
		if isASCIILetter(b) || isASCIIDigit(b) {
			continue
		}
		switch b {
		case '!', '#', '$', '&', '^', '_', '.', '+', '-':
			continue
		default:
			return false
		}
	}
	return true
}

func isRegisteredTopLevelMediaType(typ string) bool {
	switch typ {
	case "application", "audio", "example", "font", "haptics", "image", "message", "model", "multipart", "text", "video":
		return true
	default:
		return false
	}
}

func hasASCIIUpper(s string) bool {
	for i := range len(s) {
		if isASCIIUpper(s[i]) {
			return true
		}
	}
	return false
}

func hasUpperParamName(paramPart string) bool {
	i := 0
	n := len(paramPart)
	for i < n {
		i = skipParamSeparators(paramPart, i)
		if i >= n {
			break
		}
		nameStart := i
		for i < n && paramPart[i] != '=' && paramPart[i] != ';' {
			i++
		}
		if hasASCIIUpper(paramPart[nameStart:i]) {
			return true
		}
		if i < n && paramPart[i] == '=' {
			i = skipParamValue(paramPart, i+1)
		}
	}
	return false
}

func skipParamSeparators(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == ';') {
		i++
	}
	return i
}

func skipParamValue(s string, i int) int {
	n := len(s)
	for i < n && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i < n && s[i] == '"' {
		i = skipQuotedString(s, i+1)
	}
	for i < n && s[i] != ';' {
		i++
	}
	return i
}

func skipQuotedString(s string, i int) int {
	n := len(s)
	for i < n {
		if s[i] == '\\' && i+1 < n {
			i += 2
			continue
		}
		if s[i] == '"' {
			return i + 1
		}
		i++
	}
	return i
}

// IsZero reports whether m is the zero [MediaType].
func (m MediaType) IsZero() bool {
	return m.typ == "" && m.subtype == ""
}

// Type returns the lowercase top-level type (such as "application"), or "" for the zero [MediaType].
func (m MediaType) Type() string {
	return m.typ
}

// Subtype returns the lowercase subtype (such as "json"), or "" for the zero [MediaType].
func (m MediaType) Subtype() string {
	return m.subtype
}

// Essence returns the lowercase "type/subtype" without parameters, or "" for the zero [MediaType].
func (m MediaType) Essence() string {
	return m.essence
}

// String returns the canonical formatted media type including sorted parameters,
// or "" for the zero [MediaType].
func (m MediaType) String() string {
	return m.formatted
}

// Param looks up a media type parameter value by case-insensitive key name.
func (m MediaType) Param(key string) (string, bool) {
	if len(m.params) == 0 {
		return "", false
	}
	if !hasASCIIUpper(key) {
		v, ok := m.params[key]
		return v, ok
	}
	v, ok := m.params[strings.ToLower(key)]
	return v, ok
}

// Params returns a cloned map of parameters on m, or nil when m has no parameters.
func (m MediaType) Params() map[string]string {
	if len(m.params) == 0 {
		return nil
	}
	return maps.Clone(m.params)
}

// Equal reports whether m and other have the same type, subtype, and parameter map.
func (m MediaType) Equal(other MediaType) bool {
	return m.typ == other.typ && m.subtype == other.subtype && maps.Equal(m.params, other.params)
}

// MarshalText implements [encoding.TextMarshaler], encoding m in canonical form
// or empty bytes for the zero value.
func (m MediaType) MarshalText() ([]byte, error) {
	if m.IsZero() {
		return []byte(""), nil
	}
	return []byte(m.formatted), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler], decoding a media type with default
// [ParseMediaType] rules or empty text into the zero value.
func (m *MediaType) UnmarshalText(text []byte) error {
	if m == nil {
		return newError(ReasonInvalidMediaType, ErrInvalidMediaType, "Cannot unmarshal into nil MediaType.", nil)
	}
	if len(text) == 0 {
		*m = MediaType{}
		return nil
	}
	parsed, err := ParseMediaType(string(text))
	if err != nil {
		return err
	}
	*m = parsed
	return nil
}
