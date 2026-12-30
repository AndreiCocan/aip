package values_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"testing"

	"github.com/AndreiCocan/aip/values"
)

func TestSecret(t *testing.T) {
	var zero values.Secret[string]
	if zero.IsSet() || !zero.IsZero() {
		t.Fatalf("zero Secret: IsSet=%v IsZero=%v", zero.IsSet(), zero.IsZero())
	}
	if v, ok := zero.Expose(); ok || v != "" {
		t.Fatalf("zero.Expose() = (%q, %v), want (\"\", false)", v, ok)
	}

	const raw = "super-secret-token-123"
	s := values.NewSecret(raw)
	if !s.IsSet() || s.IsZero() {
		t.Fatalf("NewSecret: IsSet=%v IsZero=%v", s.IsSet(), s.IsZero())
	}
	if v, ok := s.Expose(); !ok || v != raw {
		t.Fatalf("Expose() = (%q, %v), want (%q, true)", v, ok, raw)
	}

	if s.String() != values.Redacted {
		t.Errorf("String() = %q, want %q", s.String(), values.Redacted)
	}
	if s.GoString() != values.Redacted {
		t.Errorf("GoString() = %q, want %q", s.GoString(), values.Redacted)
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		out := fmt.Sprintf(verb, s)
		if strings.Contains(out, raw) || out != values.Redacted {
			t.Errorf("fmt.Sprintf(%q, s) = %q, want %q", verb, out, values.Redacted)
		}
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	logger.Info("check", slog.Any("secret", s))
	if strings.Contains(logBuf.String(), raw) || !strings.Contains(logBuf.String(), values.Redacted) {
		t.Errorf("slog output leaked or missed redaction: %q", logBuf.String())
	}

	tb, err := s.MarshalText()
	if err != nil || string(tb) != values.Redacted {
		t.Fatalf("MarshalText() = (%q, %v), want %q", tb, err, values.Redacted)
	}

	jb, err := json.Marshal(s)
	if err != nil || string(jb) != "null" {
		t.Fatalf("json.Marshal(s) = (%q, %v), want null", jb, err)
	}

	type payload struct {
		APIKey values.Secret[string] `json:"api_key"`
	}
	pb, err := json.Marshal(payload{APIKey: s})
	if err != nil || string(pb) != `{"api_key":null}` {
		t.Fatalf("json.Marshal(payload) = (%q, %v), want {\"api_key\":null}", pb, err)
	}

	var decoded payload
	if err := json.Unmarshal([]byte(`{"api_key":"incoming-key"}`), &decoded); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	if v, ok := decoded.APIKey.Expose(); !ok || v != "incoming-key" {
		t.Fatalf("decoded Expose() = (%q, %v), want (incoming-key, true)", v, ok)
	}

	if err := decoded.APIKey.UnmarshalJSON([]byte("null")); err != nil {
		t.Fatalf("UnmarshalJSON(null) failed: %v", err)
	}
	if decoded.APIKey.IsSet() || !decoded.APIKey.IsZero() {
		t.Fatal("UnmarshalJSON(null) did not clear Secret")
	}

	decoded.APIKey = values.NewSecret("keep")
	if err := decoded.APIKey.UnmarshalJSON([]byte("123")); err == nil {
		t.Fatal("UnmarshalJSON(wrong type) succeeded")
	}
	if v, ok := decoded.APIKey.Expose(); !ok || v != "keep" {
		t.Errorf("failed UnmarshalJSON mutated Secret: got (%q, %v)", v, ok)
	}

	buf := []byte("sensitive-bytes")
	bs := values.NewSecret(buf)
	bs.Clear()
	if bs.IsSet() || !bs.IsZero() {
		t.Fatal("Clear() did not unset Secret")
	}
	for i, b := range buf {
		if b != 0 {
			t.Fatalf("Clear() did not zero byte slice at index %d: got %d", i, b)
		}
	}

	var nilSecret *values.Secret[string]
	nilSecret.Clear()
	if err := nilSecret.UnmarshalJSON([]byte(`"x"`)); err == nil {
		t.Error("nil.UnmarshalJSON succeeded, want error")
	}
}

func TestObfuscate(t *testing.T) {
	tests := []struct {
		name  string
		input string
		obf   *values.Obfuscator
		want  string
	}{
		{name: "empty", input: "", want: ""},
		{name: "default masks all", input: "secret", want: "******"},
		{name: "keep prefix", input: "secret", obf: &values.Obfuscator{KeepPrefix: 2}, want: "se****"},
		{name: "keep suffix", input: "4111111111111234", obf: &values.Obfuscator{KeepSuffix: 4}, want: "************1234"},
		{name: "keep prefix and suffix", input: "example", obf: &values.Obfuscator{KeepPrefix: 1, KeepSuffix: 1}, want: "e*****e"},
		{name: "prefix suffix and mask rune", input: "example", obf: &values.Obfuscator{KeepPrefix: 1, KeepSuffix: 1, MaskRune: '#'}, want: "e#####e"},
		{name: "short string never fully revealed", input: "ab", obf: &values.Obfuscator{KeepPrefix: 1, KeepSuffix: 1}, want: "**"},
		{name: "single char never revealed", input: "a", obf: &values.Obfuscator{KeepPrefix: 1}, want: "*"},
		{name: "custom mask rune", input: "secret", obf: &values.Obfuscator{KeepPrefix: 1, KeepSuffix: 1, MaskRune: '•'}, want: "s••••t"},
		{name: "unicode runes counted properly", input: "héllo", obf: &values.Obfuscator{KeepPrefix: 2, KeepSuffix: 1}, want: "hé**o"},
		{name: "negative options clamped to zero", input: "secret", obf: &values.Obfuscator{KeepPrefix: -5, KeepSuffix: -3}, want: "******"},
		{name: "zero mask rune falls back to default", input: "secret", obf: &values.Obfuscator{MaskRune: 0}, want: "******"},
		{name: "zero obfuscator struct", input: "secret", obf: &values.Obfuscator{}, want: "******"},
		{name: "keepPrefix MaxInt plus keepSuffix 1 does not overflow", input: "secret", obf: &values.Obfuscator{KeepPrefix: math.MaxInt, KeepSuffix: 1}, want: "******"},
		{name: "keepPrefix 1 plus keepSuffix MaxInt does not overflow", input: "secret", obf: &values.Obfuscator{KeepPrefix: 1, KeepSuffix: math.MaxInt}, want: "******"},
		{name: "both keepPrefix and keepSuffix MaxInt does not overflow", input: "secret", obf: &values.Obfuscator{KeepPrefix: math.MaxInt, KeepSuffix: math.MaxInt}, want: "******"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			if tc.obf == nil {
				got = values.Obfuscate(tc.input)
			} else {
				got = tc.obf.Obfuscate(tc.input)
			}
			if got != tc.want {
				t.Errorf("Obfuscate(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestObfuscateEmail(t *testing.T) {
	tests := []struct {
		name  string
		input string
		obf   *values.Obfuscator
		want  string
	}{
		{name: "empty", input: "", want: ""},
		{name: "canonical example", input: "ada@example.com", want: "a**@e*****e.com"},
		{name: "single-char local and host masked", input: "a@b.io", want: "*@*.io"},
		{name: "custom mask rune", input: "ada@example.com", obf: &values.Obfuscator{MaskRune: '#'}, want: "a##@e#####e.com"},
		{name: "custom local keep prefix", input: "alice@example.com", obf: &values.Obfuscator{KeepPrefix: 2}, want: "al***@e*****e.com"},
		{name: "domain without dot", input: "ada@localhost", want: "a**@l*******t"},
		{name: "not an email fully masked", input: "not-an-email", want: "************"},
		{name: "leading at fully masked", input: "@example.com", want: "************"},
		{name: "trailing at fully masked", input: "ada@", want: "****"},
		{name: "unicode email", input: "élodie@exämple.com", want: "é*****@e*****e.com"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			if tc.obf == nil {
				got = values.ObfuscateEmail(tc.input)
			} else {
				got = tc.obf.ObfuscateEmail(tc.input)
			}
			if got != tc.want {
				t.Errorf("ObfuscateEmail(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func BenchmarkObfuscate(b *testing.B) {
	obf := values.Obfuscator{KeepPrefix: 2, KeepSuffix: 2}
	b.ReportAllocs()
	for b.Loop() {
		got := obf.Obfuscate("secret-token-value")
		if len(got) == 0 {
			b.Fatal("empty result")
		}
	}
}
