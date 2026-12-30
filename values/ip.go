package values

import (
	"fmt"
	"net/netip"
	"strings"
	"unicode/utf8"
)

// IPParser parses and validates IPv4 and IPv6 addresses.
//
// The zero value parses IPv6 hexadecimal digits case-insensitively and rejects
// leading zeros in IPv4 octets. IPv6 zone identifiers (such as "%eth0") are
// always rejected.
type IPParser struct {
	// CaseSensitive rejects uppercase hexadecimal digits in IPv6 input.
	CaseSensitive bool
	// AllowIPv4LeadingZeros permits decimal leading zeros in dotted-quad IPv4 octets
	// (each octet is interpreted in base 10 with 1 to 3 digits in 0..255).
	AllowIPv4LeadingZeros bool
}

type ipMode uint8

const (
	ipModeAny ipMode = iota
	ipModeV4
	ipModeV6
)

// IPAddress is an immutable, validated IPv4 or IPv6 address backed by [netip.Addr]
// without IPv6 zone identifiers.
//
// IPAddress values are comparable and safe for concurrent read access.
// The zero value represents an unset address ([IPAddress.IsZero] returns true).
type IPAddress struct {
	addr netip.Addr
}

// Parse validates and normalizes an IPv4 or IPv6 address string.
//
// It returns an [*aipstatus.Error] wrapping [ErrInvalidUTF8] or
// [ErrInvalidIPAddress] on validation failure.
func (p IPParser) Parse(s string) (IPAddress, error) {
	return p.parse(s, ipModeAny)
}

// MustParse calls [IPParser.Parse] and panics if validation fails.
func (p IPParser) MustParse(s string) IPAddress {
	ip, err := p.Parse(s)
	if err != nil {
		panic(err)
	}
	return ip
}

// ParseV4 validates and normalizes an IPv4 address string, rejecting IPv6 and
// IPv4-mapped IPv6 addresses.
func (p IPParser) ParseV4(s string) (IPAddress, error) {
	return p.parse(s, ipModeV4)
}

// MustParseV4 calls [IPParser.ParseV4] and panics if validation fails.
func (p IPParser) MustParseV4(s string) IPAddress {
	ip, err := p.ParseV4(s)
	if err != nil {
		panic(err)
	}
	return ip
}

// ParseV6 validates and normalizes an IPv6 address string (including IPv4-mapped IPv6),
// rejecting pure IPv4 addresses and IPv6 zone identifiers.
func (p IPParser) ParseV6(s string) (IPAddress, error) {
	return p.parse(s, ipModeV6)
}

// MustParseV6 calls [IPParser.ParseV6] and panics if validation fails.
func (p IPParser) MustParseV6(s string) IPAddress {
	ip, err := p.ParseV6(s)
	if err != nil {
		panic(err)
	}
	return ip
}

// ParseIPAddress validates and normalizes an IPv4 or IPv6 address string using
// the default [IPParser].
func ParseIPAddress(s string) (IPAddress, error) {
	return (IPParser{}).Parse(s)
}

// MustParseIPAddress calls [ParseIPAddress] and panics if validation fails.
func MustParseIPAddress(s string) IPAddress {
	return (IPParser{}).MustParse(s)
}

// ParseIPv4 validates and normalizes an IPv4 address string using the default
// [IPParser], rejecting IPv6 and IPv4-mapped IPv6 addresses.
func ParseIPv4(s string) (IPAddress, error) {
	return (IPParser{}).ParseV4(s)
}

// MustParseIPv4 calls [ParseIPv4] and panics if validation fails.
func MustParseIPv4(s string) IPAddress {
	return (IPParser{}).MustParseV4(s)
}

// ParseIPv6 validates and normalizes an IPv6 address string (including IPv4-mapped
// IPv6) using the default [IPParser], rejecting pure IPv4 addresses and zone IDs.
func ParseIPv6(s string) (IPAddress, error) {
	return (IPParser{}).ParseV6(s)
}

// MustParseIPv6 calls [ParseIPv6] and panics if validation fails.
func MustParseIPv6(s string) IPAddress {
	return (IPParser{}).MustParseV6(s)
}

func (p IPParser) parse(s string, mode ipMode) (IPAddress, error) {
	if !utf8.ValidString(s) {
		return IPAddress{}, invalidUTF8Error()
	}
	if s == "" || strings.IndexByte(s, '%') >= 0 {
		return IPAddress{}, newError(ReasonInvalidIPAddress, ErrInvalidIPAddress, fmt.Sprintf("Invalid IP address %q.", s), nil)
	}

	hasColon := strings.IndexByte(s, ':') >= 0
	if hasColon {
		if mode == ipModeV4 {
			return IPAddress{}, newError(ReasonInvalidIPAddress, ErrInvalidIPAddress, fmt.Sprintf("Expected an IPv4 address, got %q.", s), nil)
		}
		if p.CaseSensitive && hasUppercaseHex(s) {
			return IPAddress{}, newError(ReasonInvalidIPAddress, ErrInvalidIPAddress, fmt.Sprintf("IPv6 address %q must use lowercase hexadecimal digits.", s), nil)
		}
		addr, err := netip.ParseAddr(s)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return IPAddress{}, newError(ReasonInvalidIPAddress, ErrInvalidIPAddress, fmt.Sprintf("Invalid IPv6 address %q.", s), nil)
		}
		return IPAddress{addr: addr}, nil
	}

	if mode == ipModeV6 {
		return IPAddress{}, newError(ReasonInvalidIPAddress, ErrInvalidIPAddress, fmt.Sprintf("Expected an IPv6 address, got %q.", s), nil)
	}

	if p.AllowIPv4LeadingZeros {
		addr, ok := parseIPv4DecimalLeadingZeros(s)
		if !ok {
			return IPAddress{}, newError(ReasonInvalidIPAddress, ErrInvalidIPAddress, fmt.Sprintf("Invalid IPv4 address %q.", s), nil)
		}
		return IPAddress{addr: addr}, nil
	}

	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.Is4() {
		return IPAddress{}, newError(ReasonInvalidIPAddress, ErrInvalidIPAddress, fmt.Sprintf("Invalid IPv4 address %q.", s), nil)
	}
	return IPAddress{addr: addr}, nil
}

func hasUppercaseHex(s string) bool {
	for i := range len(s) {
		if s[i] >= 'A' && s[i] <= 'F' {
			return true
		}
	}
	return false
}

func parseIPv4DecimalLeadingZeros(s string) (netip.Addr, bool) {
	var octets [4]byte
	rem := s
	for i := range 4 {
		var part string
		if i < 3 {
			var ok bool
			part, rem, ok = strings.Cut(rem, ".")
			if !ok {
				return netip.Addr{}, false
			}
		} else {
			if strings.IndexByte(rem, '.') >= 0 {
				return netip.Addr{}, false
			}
			part = rem
		}
		if len(part) == 0 || len(part) > 3 {
			return netip.Addr{}, false
		}
		val := 0
		for j := range len(part) {
			b := part[j]
			if !isASCIIDigit(b) {
				return netip.Addr{}, false
			}
			val = val*10 + int(b-'0')
		}
		if val > 255 {
			return netip.Addr{}, false
		}
		octets[i] = byte(val)
	}
	return netip.AddrFrom4(octets), true
}

// IsZero reports whether ip is the zero [IPAddress].
func (ip IPAddress) IsZero() bool {
	return !ip.addr.IsValid()
}

// Is4 reports whether ip is a pure IPv4 address.
func (ip IPAddress) Is4() bool {
	return ip.addr.Is4()
}

// Is6 reports whether ip is an IPv6 address (including IPv4-mapped IPv6).
func (ip IPAddress) Is6() bool {
	return ip.addr.Is6()
}

// Is4In6 reports whether ip is an IPv4-mapped IPv6 address.
func (ip IPAddress) Is4In6() bool {
	return ip.addr.Is4In6()
}

// Addr returns the underlying [netip.Addr], or the invalid zero [netip.Addr] when ip is zero.
func (ip IPAddress) Addr() netip.Addr {
	return ip.addr
}

// String returns the canonical string representation of ip, or "" for the zero [IPAddress].
func (ip IPAddress) String() string {
	if !ip.addr.IsValid() {
		return ""
	}
	return ip.addr.String()
}

// MarshalText implements [encoding.TextMarshaler], encoding ip in canonical form
// or empty bytes for the zero value.
func (ip IPAddress) MarshalText() ([]byte, error) {
	if ip.IsZero() {
		return []byte(""), nil
	}
	return []byte(ip.addr.String()), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler], decoding an IPv4 or IPv6 address
// with default [ParseIPAddress] rules or empty text into the zero value.
func (ip *IPAddress) UnmarshalText(text []byte) error {
	if ip == nil {
		return newError(ReasonInvalidIPAddress, ErrInvalidIPAddress, "Cannot unmarshal into nil IPAddress.", nil)
	}
	if len(text) == 0 {
		*ip = IPAddress{}
		return nil
	}
	parsed, err := ParseIPAddress(string(text))
	if err != nil {
		return err
	}
	*ip = parsed
	return nil
}
