package codes

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// TimeZoneParser configures IANA time zone validation and loading.
//
// The zero value resolves IANA names with [time.LoadLocation] and applies no allowlist.
// Invalid Allowed entries fail with [ErrInvalidOption].
type TimeZoneParser struct {
	// LocationLoader resolves IANA time zone names into [*time.Location] values (nil uses [time.LoadLocation]).
	LocationLoader func(name string) (*time.Location, error)
	// Allowed restricts parsed IANA time zone names to the listed values when non-empty.
	Allowed []string
}

// UTCOffsetParser configures ISO-8601 UTC offset validation and canonicalization.
//
// The zero value accepts "Z", "z", "±HH:MM", "±HHMM", and "±HH" within [-18:00, +18:00],
// rejects negative zero offsets, and applies no allowlist. Invalid Allowed entries fail
// with [ErrInvalidOption].
type UTCOffsetParser struct {
	// CaseSensitive requires the UTC designator to be uppercase "Z".
	CaseSensitive bool
	// AllowNegativeZero permits negative-zero offsets ("-00:00", "-0000", "-00") and canonicalizes them to "Z".
	AllowNegativeZero bool
	// ExtendedFormatOnly restricts parsing to "Z" and extended "±HH:MM" forms.
	ExtendedFormatOnly bool
	// Allowed restricts parsed canonical offsets to the listed values when non-empty.
	Allowed []string
}

// TimeZone is an immutable, validated IANA time zone paired with its loaded [*time.Location].
//
// TimeZone values are safe for concurrent read access. Because [*time.Location] pointer
// identity may differ across loaders, callers should compare values with [TimeZone.Equal].
// The zero value represents an unset time zone ([TimeZone.IsZero] returns true).
type TimeZone struct {
	name string
	loc  *time.Location
}

// Parse validates s as an IANA time zone name and resolves its [*time.Location] using p's rules.
func (p TimeZoneParser) Parse(s string) (TimeZone, error) {
	loader := p.LocationLoader
	if loader == nil {
		loader = time.LoadLocation
	}

	var allowed []string
	if len(p.Allowed) > 0 {
		allowed = make([]string, len(p.Allowed))
		for i, raw := range p.Allowed {
			parsed, err := parseTimeZoneCore(raw, loader)
			if err != nil {
				return TimeZone{}, fmt.Errorf("%w: invalid allowed time zone %q", ErrInvalidOption, raw)
			}
			allowed[i] = parsed.name
		}
	}

	tz, err := parseTimeZoneCore(s, loader)
	if err != nil {
		return TimeZone{}, err
	}
	if len(allowed) > 0 && !containsString(allowed, tz.name) {
		return TimeZone{}, notAllowedError(tz.name)
	}
	return tz, nil
}

// MustParse calls [TimeZoneParser.Parse] and panics if validation fails.
func (p TimeZoneParser) MustParse(s string) TimeZone {
	tz, err := p.Parse(s)
	if err != nil {
		panic(err)
	}
	return tz
}

// ParseTimeZone validates an IANA time zone name and resolves its [*time.Location]
// using [time.LoadLocation]. Use [TimeZoneParser] for allowlists or custom loaders.
func ParseTimeZone(s string) (TimeZone, error) {
	return parseTimeZoneCore(s, time.LoadLocation)
}

// MustParseTimeZone calls [ParseTimeZone] and panics if validation fails.
func MustParseTimeZone(s string) TimeZone {
	tz, err := ParseTimeZone(s)
	if err != nil {
		panic(err)
	}
	return tz
}

func parseTimeZoneCore(s string, loader func(string) (*time.Location, error)) (TimeZone, error) {
	if !utf8.ValidString(s) {
		return TimeZone{}, invalidUTF8Error()
	}
	if !isValidIANATimeZoneSyntax(s) {
		return TimeZone{}, newError(ReasonInvalidTimeZone, ErrInvalidTimeZone, fmt.Sprintf("Invalid IANA time zone %q.", s), nil)
	}

	loc, err := loader(s)
	if err != nil || loc == nil {
		return TimeZone{}, newError(ReasonInvalidTimeZone, ErrInvalidTimeZone, fmt.Sprintf("Unknown IANA time zone %q.", s), nil)
	}

	return TimeZone{
		name: s,
		loc:  loc,
	}, nil
}

func isValidIANATimeZoneSyntax(s string) bool {
	if s == "" || s == "Local" || s == "posix" || s == "right" {
		return false
	}
	if strings.HasPrefix(s, "posix/") || strings.HasPrefix(s, "right/") {
		return false
	}
	if s[0] == '/' || s[len(s)-1] == '/' {
		return false
	}
	rem := s
	for {
		seg, after, hasMore := strings.Cut(rem, "/")
		if seg == "" {
			return false
		}
		for i := range len(seg) {
			b := seg[i]
			if isASCIILetter(b) || isASCIIDigit(b) || b == '_' || b == '+' || b == '-' {
				continue
			}
			return false
		}
		if !hasMore {
			return true
		}
		rem = after
	}
}

// IsZero reports whether tz is the zero [TimeZone].
func (tz TimeZone) IsZero() bool {
	return tz.name == ""
}

// String returns the IANA time zone name, or "" for the zero [TimeZone].
func (tz TimeZone) String() string {
	return tz.name
}

// Location returns the loaded [*time.Location], or nil for the zero [TimeZone].
func (tz TimeZone) Location() *time.Location {
	return tz.loc
}

// Equal reports whether tz and other represent the same IANA time zone name.
func (tz TimeZone) Equal(other TimeZone) bool {
	return tz.name == other.name
}

// MarshalText implements [encoding.TextMarshaler], encoding tz as its IANA time zone name
// or empty bytes for the zero value.
func (tz TimeZone) MarshalText() ([]byte, error) {
	if tz.IsZero() {
		return []byte(""), nil
	}
	return []byte(tz.name), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler], decoding an IANA time zone name with
// default [ParseTimeZone] rules or empty text into the zero value.
func (tz *TimeZone) UnmarshalText(text []byte) error {
	if tz == nil {
		return newError(ReasonInvalidTimeZone, ErrInvalidTimeZone, "Cannot unmarshal into nil TimeZone.", nil)
	}
	if len(text) == 0 {
		*tz = TimeZone{}
		return nil
	}
	parsed, err := ParseTimeZone(string(text))
	if err != nil {
		return err
	}
	*tz = parsed
	return nil
}

const maxUTCOffsetSeconds = 18 * 3600

// UTCOffset is an immutable, validated ISO-8601 UTC offset within [-18:00, +18:00].
//
// UTCOffset values are comparable and safe for concurrent read access.
// The zero value represents an unset offset ([UTCOffset.IsZero] returns true),
// distinct from a parsed zero offset ("Z" / "+00:00").
type UTCOffset struct {
	seconds int32
	valid   bool
}

// Parse validates and canonicalizes s as an ISO-8601 UTC offset using p's rules.
func (p UTCOffsetParser) Parse(s string) (UTCOffset, error) {
	var allowed []string
	if len(p.Allowed) > 0 {
		inner := p
		inner.Allowed = nil
		allowed = make([]string, len(p.Allowed))
		for i, raw := range p.Allowed {
			parsed, err := parseUTCOffsetCore(raw, inner)
			if err != nil {
				return UTCOffset{}, fmt.Errorf("%w: invalid allowed UTC offset %q", ErrInvalidOption, raw)
			}
			allowed[i] = parsed.String()
		}
	}

	off, err := parseUTCOffsetCore(s, p)
	if err != nil {
		return UTCOffset{}, err
	}
	if len(allowed) > 0 && !containsString(allowed, off.String()) {
		return UTCOffset{}, notAllowedError(off.String())
	}
	return off, nil
}

// MustParse calls [UTCOffsetParser.Parse] and panics if validation fails.
func (p UTCOffsetParser) MustParse(s string) UTCOffset {
	off, err := p.Parse(s)
	if err != nil {
		panic(err)
	}
	return off
}

// ParseUTCOffset validates and canonicalizes an ISO-8601 UTC offset using default rules.
// Use [UTCOffsetParser] for allowlists, extended-only format, or negative-zero handling.
func ParseUTCOffset(s string) (UTCOffset, error) {
	return parseUTCOffsetCore(s, UTCOffsetParser{})
}

// MustParseUTCOffset calls [ParseUTCOffset] and panics if validation fails.
func MustParseUTCOffset(s string) UTCOffset {
	off, err := ParseUTCOffset(s)
	if err != nil {
		panic(err)
	}
	return off
}

func parseUTCOffsetCore(s string, p UTCOffsetParser) (UTCOffset, error) {
	if !utf8.ValidString(s) {
		return UTCOffset{}, invalidUTF8Error()
	}
	if s == "Z" {
		return UTCOffset{seconds: 0, valid: true}, nil
	}
	if s == "z" {
		if p.CaseSensitive {
			return UTCOffset{}, newError(ReasonInvalidUTCOffset, ErrInvalidUTCOffset, "UTC designator must be uppercase \"Z\".", nil)
		}
		return UTCOffset{seconds: 0, valid: true}, nil
	}

	sign, hours, mins, msg, ok := parseUTCOffsetParts(s, p.ExtendedFormatOnly)
	if !ok {
		return UTCOffset{}, newError(ReasonInvalidUTCOffset, ErrInvalidUTCOffset, msg, nil)
	}
	if mins > 59 {
		return UTCOffset{}, newError(ReasonInvalidUTCOffset, ErrInvalidUTCOffset, fmt.Sprintf("UTC offset minutes out of range in %q.", s), nil)
	}
	total := hours*3600 + mins*60
	if total > maxUTCOffsetSeconds {
		return UTCOffset{}, newError(ReasonInvalidUTCOffset, ErrInvalidUTCOffset, fmt.Sprintf("UTC offset %q exceeds ±18:00 range.", s), nil)
	}
	if total == 0 && sign < 0 && !p.AllowNegativeZero {
		return UTCOffset{}, newError(ReasonInvalidUTCOffset, ErrInvalidUTCOffset, "Negative zero UTC offset is not allowed.", nil)
	}

	return UTCOffset{
		seconds: sign * total,
		valid:   true,
	}, nil
}

func parseUTCOffsetParts(s string, extendedOnly bool) (sign, hours, mins int32, errMsg string, ok bool) {
	if len(s) != 3 && len(s) != 5 && len(s) != 6 {
		return 0, 0, 0, fmt.Sprintf("Invalid UTC offset %q.", s), false
	}
	switch s[0] {
	case '+':
		sign = 1
	case '-':
		sign = -1
	default:
		return 0, 0, 0, fmt.Sprintf("Invalid UTC offset %q.", s), false
	}

	switch len(s) {
	case 3:
		if extendedOnly {
			return 0, 0, 0, "UTC offset must use extended format (±HH:MM or Z).", false
		}
		h, okH := parseTwoDigits(s[1], s[2])
		if !okH {
			return 0, 0, 0, fmt.Sprintf("Invalid UTC offset %q.", s), false
		}
		return sign, h, 0, "", true
	case 5:
		if extendedOnly {
			return 0, 0, 0, "UTC offset must use extended format (±HH:MM or Z).", false
		}
		h, okH := parseTwoDigits(s[1], s[2])
		m, okM := parseTwoDigits(s[3], s[4])
		if !okH || !okM {
			return 0, 0, 0, fmt.Sprintf("Invalid UTC offset %q.", s), false
		}
		return sign, h, m, "", true
	default:
		if s[3] != ':' {
			return 0, 0, 0, fmt.Sprintf("Invalid UTC offset %q.", s), false
		}
		h, okH := parseTwoDigits(s[1], s[2])
		m, okM := parseTwoDigits(s[4], s[5])
		if !okH || !okM {
			return 0, 0, 0, fmt.Sprintf("Invalid UTC offset %q.", s), false
		}
		return sign, h, m, "", true
	}
}

func parseTwoDigits(a, b byte) (int32, bool) {
	if !isASCIIDigit(a) || !isASCIIDigit(b) {
		return 0, false
	}
	return int32(a-'0')*10 + int32(b-'0'), true
}

// IsZero reports whether o is the zero (unset) [UTCOffset].
func (o UTCOffset) IsZero() bool {
	return !o.valid
}

// String returns "Z" for a zero offset, "±HH:MM" for non-zero offsets,
// or "" for the zero (unset) [UTCOffset].
func (o UTCOffset) String() string {
	if !o.valid {
		return ""
	}
	if o.seconds == 0 {
		return "Z"
	}
	var buf [6]byte
	sec := o.seconds
	if sec < 0 {
		buf[0] = '-'
		sec = -sec
	} else {
		buf[0] = '+'
	}
	const digits = "0123456789"
	h := sec / 3600
	m := (sec % 3600) / 60
	buf[1] = digits[h/10]
	buf[2] = digits[h%10]
	buf[3] = ':'
	buf[4] = digits[m/10]
	buf[5] = digits[m%10]
	return string(buf[:])
}

// Seconds returns the signed offset east of UTC in seconds, or 0 for the zero [UTCOffset].
func (o UTCOffset) Seconds() int {
	if !o.valid {
		return 0
	}
	return int(o.seconds)
}

// Duration returns the signed offset east of UTC as a [time.Duration], or 0 for the zero [UTCOffset].
func (o UTCOffset) Duration() time.Duration {
	if !o.valid {
		return 0
	}
	return time.Duration(o.seconds) * time.Second
}

// FixedZone returns a [*time.Location] fixed at o ([time.UTC] when offset is zero),
// or nil for the zero [UTCOffset].
func (o UTCOffset) FixedZone() *time.Location {
	if !o.valid {
		return nil
	}
	if o.seconds == 0 {
		return time.UTC
	}
	return time.FixedZone(o.String(), int(o.seconds))
}

// MarshalText implements [encoding.TextMarshaler], encoding o in canonical form
// or empty bytes for the zero value.
func (o UTCOffset) MarshalText() ([]byte, error) {
	if o.IsZero() {
		return []byte(""), nil
	}
	return []byte(o.String()), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler], decoding a UTC offset with default
// [ParseUTCOffset] rules or empty text into the zero value.
func (o *UTCOffset) UnmarshalText(text []byte) error {
	if o == nil {
		return newError(ReasonInvalidUTCOffset, ErrInvalidUTCOffset, "Cannot unmarshal into nil UTCOffset.", nil)
	}
	if len(text) == 0 {
		*o = UTCOffset{}
		return nil
	}
	parsed, err := ParseUTCOffset(string(text))
	if err != nil {
		return err
	}
	*o = parsed
	return nil
}
