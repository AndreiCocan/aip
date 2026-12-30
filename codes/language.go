package codes

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/language"
)

// LanguageParser configures IETF BCP-47 language tag validation and canonicalization.
//
// The zero value parses BCP-47 tags case-insensitively, suppresses default scripts,
// canonicalizes deprecated subtags, and applies no allowlist. Invalid Allowed entries
// fail with [ErrInvalidOption].
type LanguageParser struct {
	// CaseSensitive requires input tags to already use canonical BCP-47 letter case.
	CaseSensitive bool
	// DisableSuppressScript preserves explicit default scripts such as "Latn" in "en-Latn-US".
	DisableSuppressScript bool
	// DisableCanonicalizeDeprecated preserves deprecated subtags such as "iw" instead of replacing them.
	DisableCanonicalizeDeprecated bool
	// Allowed restricts parsed canonical tags to the listed values when non-empty.
	Allowed []string
}

// Language is an immutable, validated IETF BCP-47 language tag.
//
// Language values are comparable and safe for concurrent read access.
// The zero value represents an unset language tag ([Language.IsZero] returns true).
type Language struct {
	tag    string
	base   string
	script string
	region string
}

// Parse validates and canonicalizes s as an IETF BCP-47 language tag using p's rules.
func (p LanguageParser) Parse(s string) (Language, error) {
	var allowed []string
	if len(p.Allowed) > 0 {
		inner := p
		inner.Allowed = nil
		allowed = make([]string, len(p.Allowed))
		for i, raw := range p.Allowed {
			parsed, err := parseLanguageCore(raw, inner)
			if err != nil {
				return Language{}, fmt.Errorf("%w: invalid allowed language code %q", ErrInvalidOption, raw)
			}
			allowed[i] = parsed.tag
		}
	}

	lang, err := parseLanguageCore(s, p)
	if err != nil {
		return Language{}, err
	}
	if len(allowed) > 0 && !containsString(allowed, lang.tag) {
		return Language{}, notAllowedError(lang.tag)
	}
	return lang, nil
}

// MustParse calls [LanguageParser.Parse] and panics if validation fails.
func (p LanguageParser) MustParse(s string) Language {
	l, err := p.Parse(s)
	if err != nil {
		panic(err)
	}
	return l
}

// ParseLanguage validates and canonicalizes an IETF BCP-47 language tag using default rules.
// Use [LanguageParser] for allowlists, case-sensitive parsing, or custom normalization rules.
func ParseLanguage(s string) (Language, error) {
	return parseLanguageCore(s, LanguageParser{})
}

// MustParseLanguage calls [ParseLanguage] and panics if validation fails.
func MustParseLanguage(s string) Language {
	l, err := ParseLanguage(s)
	if err != nil {
		panic(err)
	}
	return l
}

func parseLanguageCore(s string, p LanguageParser) (Language, error) {
	if !utf8.ValidString(s) {
		return Language{}, invalidUTF8Error()
	}
	if !isWellFormedLanguageSyntax(s) {
		return Language{}, newError(ReasonInvalidLanguage, ErrInvalidLanguage, fmt.Sprintf("Invalid BCP-47 language tag %q.", s), nil)
	}
	if p.CaseSensitive && !isCanonicalBCP47Case(s) {
		return Language{}, newError(ReasonInvalidLanguage, ErrInvalidLanguage, fmt.Sprintf("BCP-47 language tag %q is not in canonical case.", s), nil)
	}

	canon := language.BCP47
	if p.DisableSuppressScript {
		canon &^= language.SuppressScript
	}
	if p.DisableCanonicalizeDeprecated {
		canon &^= language.Deprecated
	}

	parsed, err := canon.Parse(s)
	if err != nil {
		return Language{}, newError(ReasonInvalidLanguage, ErrInvalidLanguage, fmt.Sprintf("Invalid BCP-47 language tag %q.", s), nil)
	}

	b, sc, rg := parsed.Raw()
	var baseStr, scriptStr, regionStr string
	if b != (language.Base{}) {
		baseStr = b.String()
	}
	if sc != (language.Script{}) {
		scriptStr = sc.String()
	}
	if rg != (language.Region{}) {
		regionStr = rg.String()
	}

	return Language{
		tag:    parsed.String(),
		base:   baseStr,
		script: scriptStr,
		region: regionStr,
	}, nil
}

func isWellFormedLanguageSyntax(s string) bool {
	if s == "" || s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	prevHyphen := false
	for i := range len(s) {
		b := s[i]
		if b == '-' {
			if prevHyphen {
				return false
			}
			prevHyphen = true
			continue
		}
		prevHyphen = false
		if !isASCIILetter(b) && !isASCIIDigit(b) {
			return false
		}
	}
	return true
}

func isCanonicalBCP47Case(s string) bool {
	inExtension := false
	idx := 0
	rem := s
	for {
		subtag, after, hasMore := strings.Cut(rem, "-")
		switch {
		case idx == 0:
			if !isAllLowerOrDigit(subtag) {
				return false
			}
			inExtension = len(subtag) == 1
		case inExtension:
			if !isAllLowerOrDigit(subtag) {
				return false
			}
		default:
			ok, startsExt := checkCanonicalCoreSubtagCase(subtag)
			if !ok {
				return false
			}
			inExtension = startsExt
		}
		if !hasMore {
			return true
		}
		rem = after
		idx++
	}
}

func checkCanonicalCoreSubtagCase(subtag string) (ok, startsExtension bool) {
	switch {
	case len(subtag) == 1:
		return isAllLowerOrDigit(subtag), true
	case len(subtag) == 2 && isASCIILetter(subtag[0]) && isASCIILetter(subtag[1]):
		return isASCIIUpper(subtag[0]) && isASCIIUpper(subtag[1]), false
	case len(subtag) == 4 && isAllASCIILetters(subtag):
		return isASCIIUpper(subtag[0]) && isASCIILower(subtag[1]) && isASCIILower(subtag[2]) && isASCIILower(subtag[3]), false
	default:
		return isAllLowerOrDigit(subtag), false
	}
}

func isAllASCIILetters(s string) bool {
	for i := range len(s) {
		if !isASCIILetter(s[i]) {
			return false
		}
	}
	return true
}

func isAllLowerOrDigit(s string) bool {
	for i := range len(s) {
		if isASCIIUpper(s[i]) {
			return false
		}
	}
	return true
}

// IsZero reports whether l is the zero [Language].
func (l Language) IsZero() bool {
	return l.tag == ""
}

// String returns the canonical BCP-47 language tag string, or "" for the zero [Language].
func (l Language) String() string {
	return l.tag
}

// Base returns the primary language subtag (such as "en"), or "" when unspecified.
func (l Language) Base() string {
	return l.base
}

// Script returns the 4-letter script subtag (such as "Hans"), or "" when unspecified or suppressed.
func (l Language) Script() string {
	return l.script
}

// Region returns the region subtag (such as "US"), or "" when unspecified.
func (l Language) Region() string {
	return l.region
}

// MarshalText implements [encoding.TextMarshaler], encoding l as its canonical BCP-47 tag
// or empty bytes for the zero value.
func (l Language) MarshalText() ([]byte, error) {
	if l.IsZero() {
		return []byte(""), nil
	}
	return []byte(l.tag), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler], decoding a BCP-47 language tag with
// default [ParseLanguage] rules or empty text into the zero value.
func (l *Language) UnmarshalText(text []byte) error {
	if l == nil {
		return newError(ReasonInvalidLanguage, ErrInvalidLanguage, "Cannot unmarshal into nil Language.", nil)
	}
	if len(text) == 0 {
		*l = Language{}
		return nil
	}
	parsed, err := ParseLanguage(string(text))
	if err != nil {
		return err
	}
	*l = parsed
	return nil
}
