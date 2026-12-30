package values_test

import (
	"errors"
	"testing"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/values"
)

func assertParsedIP(t *testing.T, got values.IPAddress, err error, input, want string, want4, want6, want4In6 bool, wantErr error, wantReason string) {
	t.Helper()
	if wantErr != nil {
		assertStatusError(t, err, aipstatus.CodeInvalidArgument, wantReason, wantErr)
		return
	}
	if err != nil {
		t.Fatalf("unexpected error for %q: %v", input, err)
	}
	if got.IsZero() {
		t.Error("IsZero() = true, want false")
	}
	if got.String() != want {
		t.Errorf("String() = %q, want %q", got.String(), want)
	}
	if got.Is4() != want4 {
		t.Errorf("Is4() = %v, want %v", got.Is4(), want4)
	}
	if got.Is6() != want6 {
		t.Errorf("Is6() = %v, want %v", got.Is6(), want6)
	}
	if got.Is4In6() != want4In6 {
		t.Errorf("Is4In6() = %v, want %v", got.Is4In6(), want4In6)
	}
	if !got.Addr().IsValid() {
		t.Error("Addr().IsValid() = false, want true")
	}
}

func TestParseIPAddress(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		parser     *values.IPParser
		want       string
		want4      bool
		want6      bool
		want4In6   bool
		wantErr    error
		wantReason string
	}{
		{name: "IPv4 standard", input: "192.0.2.1", want: "192.0.2.1", want4: true},
		{name: "IPv4 leading zeros decimal not octal", input: "010.008.000.001", parser: &values.IPParser{AllowIPv4LeadingZeros: true}, want: "10.8.0.1", want4: true},
		{name: "IPv6 ParseIPAddress", input: "::1", want: "::1", want6: true},
		{name: "IPv6 uppercase rejected with CaseSensitive", input: "2001:0DB8::1", parser: &values.IPParser{CaseSensitive: true}, wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "IPv6 zone ID rejected unconditionally", input: "fe80::1%eth0", wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "CIDR rejected", input: "192.0.2.1/24", wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "empty rejected", input: "", wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "whitespace rejected", input: " 192.0.2.1", wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "invalid UTF-8 rejected", input: "192.0.2.\xff", wantErr: values.ErrInvalidUTF8, wantReason: values.ReasonInvalidUTF8},
		{name: "zero parser struct", input: "192.0.2.1", parser: &values.IPParser{}, want: "192.0.2.1", want4: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var (
				got values.IPAddress
				err error
			)
			if tc.parser == nil {
				got, err = values.ParseIPAddress(tc.input)
			} else {
				got, err = tc.parser.Parse(tc.input)
			}
			assertParsedIP(t, got, err, tc.input, tc.want, tc.want4, tc.want6, tc.want4In6, tc.wantErr, tc.wantReason)
		})
	}
}

func TestParseIPv4(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		parser     *values.IPParser
		want       string
		want4      bool
		wantErr    error
		wantReason string
	}{
		{name: "IPv4 ParseIPv4", input: "1.22.233.40", want: "1.22.233.40", want4: true},
		{name: "IPv4 leading zeros rejected by default", input: "001.022.233.040", wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "IPv4 leading zeros allowed with option", input: "001.022.233.040", parser: &values.IPParser{AllowIPv4LeadingZeros: true}, want: "1.22.233.40", want4: true},
		{name: "IPv4 leading zeros rejects 4-digit octet", input: "0001.2.3.4", parser: &values.IPParser{AllowIPv4LeadingZeros: true}, wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "IPv4 leading zeros rejects overflow", input: "001.256.0.1", parser: &values.IPParser{AllowIPv4LeadingZeros: true}, wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "IPv4-mapped IPv6 rejected by ParseIPv4", input: "::ffff:192.0.2.1", wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "IPv6 rejected by ParseIPv4", input: "2001:db8::1", wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "zero parser struct", input: "192.0.2.1", parser: &values.IPParser{}, want: "192.0.2.1", want4: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var (
				got values.IPAddress
				err error
			)
			if tc.parser == nil {
				got, err = values.ParseIPv4(tc.input)
			} else {
				got, err = tc.parser.ParseV4(tc.input)
			}
			assertParsedIP(t, got, err, tc.input, tc.want, tc.want4, false, false, tc.wantErr, tc.wantReason)
		})
	}
}

func TestParseIPv6(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		parser     *values.IPParser
		want       string
		want6      bool
		want4In6   bool
		wantErr    error
		wantReason string
	}{
		{name: "IPv6 normalized lowercase compressed", input: "2001:0DB8:0::0", want: "2001:db8::", want6: true},
		{name: "IPv4-mapped IPv6 accepted by ParseIPv6", input: "::ffff:192.0.2.1", want: "::ffff:192.0.2.1", want6: true, want4In6: true},
		{name: "IPv4 rejected by ParseIPv6", input: "192.0.2.1", wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "IPv6 uppercase rejected with CaseSensitive", input: "2001:0DB8::1", parser: &values.IPParser{CaseSensitive: true}, wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "IPv6 lowercase accepted with CaseSensitive", input: "2001:0db8::1", parser: &values.IPParser{CaseSensitive: true}, want: "2001:db8::1", want6: true},
		{name: "IPv6 zone ID rejected by ParseIPv6", input: "fe80::1%25eth0", wantErr: values.ErrInvalidIPAddress, wantReason: values.ReasonInvalidIPAddress},
		{name: "zero parser struct", input: "::1", parser: &values.IPParser{}, want: "::1", want6: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var (
				got values.IPAddress
				err error
			)
			if tc.parser == nil {
				got, err = values.ParseIPv6(tc.input)
			} else {
				got, err = tc.parser.ParseV6(tc.input)
			}
			assertParsedIP(t, got, err, tc.input, tc.want, false, tc.want6, tc.want4In6, tc.wantErr, tc.wantReason)
		})
	}
}

func TestIPAddressZeroAndMarshaling(t *testing.T) {
	var zero values.IPAddress
	if !zero.IsZero() || zero.Is4() || zero.Is6() || zero.Is4In6() || zero.String() != "" || zero.Addr().IsValid() {
		t.Fatalf("unexpected zero IPAddress: %+v", zero)
	}
	b, err := zero.MarshalText()
	if err != nil || len(b) != 0 {
		t.Fatalf("zero.MarshalText() = (%q, %v), want empty nil", b, err)
	}

	ip4 := values.MustParseIPv4("192.0.2.1")
	ip6 := values.MustParseIPv6("2001:0DB8::1")
	ipAny := values.MustParseIPAddress("2001:db8::1")
	if ip6 != ipAny {
		t.Errorf("ip6 (%v) != ipAny (%v)", ip6, ipAny)
	}

	b, err = ip4.MarshalText()
	if err != nil || string(b) != "192.0.2.1" {
		t.Fatalf("MarshalText() = (%q, %v)", b, err)
	}
	var decoded values.IPAddress
	if err := decoded.UnmarshalText(b); err != nil || decoded != ip4 {
		t.Fatalf("UnmarshalText(%q) = (%v, %v), want %v", b, decoded, err, ip4)
	}
	if err := decoded.UnmarshalText(nil); err != nil || !decoded.IsZero() {
		t.Fatalf("UnmarshalText(nil) = (%v, %v), want zero", decoded, err)
	}
	if err := decoded.UnmarshalText([]byte("fe80::1%eth0")); !errors.Is(err, values.ErrInvalidIPAddress) {
		t.Errorf("UnmarshalText(zone) = %v, want ErrInvalidIPAddress", err)
	}

	var nilIP *values.IPAddress
	if err := nilIP.UnmarshalText(b); !errors.Is(err, values.ErrInvalidIPAddress) {
		t.Errorf("nil.UnmarshalText() = %v, want ErrInvalidIPAddress", err)
	}

	for _, fn := range []func(){
		func() { values.MustParseIPAddress("bad") },
		func() { values.MustParseIPv4("::1") },
		func() { values.MustParseIPv6("1.2.3.4") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("MustParse* did not panic on invalid input")
				}
			}()
			fn()
		}()
	}
}

func BenchmarkParseIPv4(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		ip, err := values.ParseIPv4("192.0.2.1")
		if err != nil || !ip.Is4() {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseIPv6(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		ip, err := values.ParseIPv6("2001:0db8::1")
		if err != nil || !ip.Is6() {
			b.Fatal(err)
		}
	}
}
