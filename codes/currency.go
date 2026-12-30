package codes

import (
	"fmt"
	"unicode/utf8"

	"golang.org/x/text/currency"
)

// CurrencyParser configures ISO-4217 currency code validation and canonicalization.
//
// The zero value parses ISO-4217 currency codes case-insensitively with no allowlist.
// Invalid Allowed entries fail with [ErrInvalidOption].
type CurrencyParser struct {
	// CaseSensitive requires currency codes to already be uppercase.
	CaseSensitive bool
	// Allowed restricts parsed canonical uppercase currency codes to the listed values when non-empty.
	Allowed []string
}

// Currency is an immutable, validated 3-letter ISO-4217 currency code.
//
// Currency values are comparable and safe for concurrent read access.
// The zero value represents an unset currency ([Currency.IsZero] returns true);
// the ISO-4217 no-currency code "XXX" parses as a non-zero [Currency].
type Currency struct {
	code string
}

// Parse validates and canonicalizes s as a 3-letter ISO-4217 currency code using p's rules.
func (p CurrencyParser) Parse(s string) (Currency, error) {
	var allowed []string
	if len(p.Allowed) > 0 {
		inner := p
		inner.Allowed = nil
		allowed = make([]string, len(p.Allowed))
		for i, raw := range p.Allowed {
			parsed, err := parseCurrencyCore(raw, inner)
			if err != nil {
				return Currency{}, fmt.Errorf("%w: invalid allowed currency code %q", ErrInvalidOption, raw)
			}
			allowed[i] = parsed.code
		}
	}

	cur, err := parseCurrencyCore(s, p)
	if err != nil {
		return Currency{}, err
	}
	if len(allowed) > 0 && !containsString(allowed, cur.code) {
		return Currency{}, notAllowedError(cur.code)
	}
	return cur, nil
}

// MustParse calls [CurrencyParser.Parse] and panics if validation fails.
func (p CurrencyParser) MustParse(s string) Currency {
	c, err := p.Parse(s)
	if err != nil {
		panic(err)
	}
	return c
}

// ParseCurrency validates and canonicalizes a 3-letter ISO-4217 currency code to uppercase
// using default rules. Use [CurrencyParser] for allowlists or case-sensitive parsing.
func ParseCurrency(s string) (Currency, error) {
	return parseCurrencyCore(s, CurrencyParser{})
}

// MustParseCurrency calls [ParseCurrency] and panics if validation fails.
func MustParseCurrency(s string) Currency {
	c, err := ParseCurrency(s)
	if err != nil {
		panic(err)
	}
	return c
}

func parseCurrencyCore(s string, p CurrencyParser) (Currency, error) {
	if !utf8.ValidString(s) {
		return Currency{}, invalidUTF8Error()
	}
	if len(s) != 3 || !isASCIILetter(s[0]) || !isASCIILetter(s[1]) || !isASCIILetter(s[2]) {
		return Currency{}, newError(ReasonInvalidCurrency, ErrInvalidCurrency, "Currency code must be a 3-letter ISO-4217 code.", nil)
	}

	hasLower := isASCIILower(s[0]) || isASCIILower(s[1]) || isASCIILower(s[2])
	if p.CaseSensitive && hasLower {
		return Currency{}, newError(ReasonInvalidCurrency, ErrInvalidCurrency, "Currency code must be uppercase.", nil)
	}

	upper := s
	if hasLower {
		var buf [3]byte
		for i := range 3 {
			b := s[i]
			if isASCIILower(b) {
				b -= 'a' - 'A'
			}
			buf[i] = b
		}
		upper = string(buf[:])
	}

	if _, err := currency.ParseISO(upper); err != nil && !isSupplementalISO4217(upper) {
		return Currency{}, newError(ReasonInvalidCurrency, ErrInvalidCurrency, fmt.Sprintf("Unknown ISO-4217 currency code %q.", upper), nil)
	}

	return Currency{code: upper}, nil
}

func isSupplementalISO4217(code string) bool {
	switch code {
	case "MRU", "SLE", "UYW", "VED", "VES", "XAD", "XCG", "ZWG":
		return true
	default:
		return false
	}
}

// IsZero reports whether c is the zero [Currency].
func (c Currency) IsZero() bool {
	return c.code == ""
}

// String returns the canonical uppercase 3-letter currency code, or "" for the zero [Currency].
func (c Currency) String() string {
	return c.code
}

// MarshalText implements [encoding.TextMarshaler], encoding c as its canonical uppercase code
// or empty bytes for the zero value.
func (c Currency) MarshalText() ([]byte, error) {
	if c.IsZero() {
		return []byte(""), nil
	}
	return []byte(c.code), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler], decoding a currency code with default
// [ParseCurrency] rules or empty text into the zero value.
func (c *Currency) UnmarshalText(text []byte) error {
	if c == nil {
		return newError(ReasonInvalidCurrency, ErrInvalidCurrency, "Cannot unmarshal into nil Currency.", nil)
	}
	if len(text) == 0 {
		*c = Currency{}
		return nil
	}
	parsed, err := ParseCurrency(string(text))
	if err != nil {
		return err
	}
	*c = parsed
	return nil
}
