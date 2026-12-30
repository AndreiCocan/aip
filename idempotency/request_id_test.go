package idempotency

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/values"
)

func assertStatusError(t *testing.T, err error, wantCode aipstatus.Code, wantReason string, wantCause error) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil error, want %v", wantCause)
	}
	if !errors.Is(err, wantCause) {
		t.Errorf("errors.Is(%v, %v) = false, want true", err, wantCause)
	}
	statusErr, ok := aipstatus.FromError(err)
	if !ok {
		t.Fatalf("error %T is not *aipstatus.Error", err)
	}
	if statusErr.Code() != wantCode {
		t.Errorf("Code() = %v, want %v", statusErr.Code(), wantCode)
	}
	info := statusErr.ErrorInfo()
	if info.Reason != wantReason {
		t.Errorf("ErrorInfo.Reason = %q, want %q", info.Reason, wantReason)
	}
	if info.Domain != DefaultErrorDomain {
		t.Errorf("ErrorInfo.Domain = %q, want %q", info.Domain, DefaultErrorDomain)
	}
}

func TestParseRequestID(t *testing.T) {
	const (
		lowerUUID = "550e8400-e29b-41d4-a716-446655440000"
		upperUUID = "550E8400-E29B-41D4-A716-446655440000"
		nilUUID   = "00000000-0000-0000-0000-000000000000"
		v1UUID    = "550e8400-e29b-11d4-a716-446655440000"
	)

	tests := []struct {
		name       string
		raw        string
		parser     RequestIDParser
		wantZero   bool
		wantStr    string
		wantUUID   bool
		wantCause  error
		wantReason string
	}{
		{
			name:     "empty_optional_returns_zero",
			raw:      "",
			wantZero: true,
		},
		{
			name:       "empty_required_fails",
			raw:        "",
			parser:     RequestIDParser{Required: true},
			wantCause:  ErrMissingRequestID,
			wantReason: ReasonMissingRequestID,
		},
		{
			name:     "valid_uuidv4_lowercase",
			raw:      lowerUUID,
			wantStr:  lowerUUID,
			wantUUID: true,
		},
		{
			name:     "valid_uuidv4_uppercase_normalized",
			raw:      upperUUID,
			wantStr:  lowerUUID,
			wantUUID: true,
		},
		{
			name:       "uppercase_rejected_case_sensitive",
			raw:        upperUUID,
			parser:     RequestIDParser{CaseSensitive: true},
			wantCause:  ErrInvalidRequestID,
			wantReason: ReasonInvalidRequestID,
		},
		{
			name:       "nil_uuid_rejected",
			raw:        nilUUID,
			wantCause:  ErrInvalidRequestID,
			wantReason: ReasonInvalidRequestID,
		},
		{
			name:       "non_v4_uuid_rejected",
			raw:        v1UUID,
			wantCause:  ErrInvalidRequestID,
			wantReason: ReasonInvalidRequestID,
		},
		{
			name:       "malformed_uuid_rejected",
			raw:        "not-a-uuid",
			wantCause:  ErrInvalidRequestID,
			wantReason: ReasonInvalidRequestID,
		},
		{
			name:       "invalid_utf8_rejected",
			raw:        "bad-\xff",
			wantCause:  ErrInvalidUTF8,
			wantReason: ReasonInvalidUTF8,
		},
		{
			name:       "exceeds_max_length_rejected",
			raw:        strings.Repeat("a", DefaultMaxRequestIDLength+1),
			wantCause:  ErrInvalidRequestID,
			wantReason: ReasonInvalidRequestID,
		},
		{
			name:       "exceeds_custom_max_length_rejected",
			raw:        "req-12345",
			parser:     RequestIDParser{CustomFormat: func(string) bool { return true }, MaxLength: 5},
			wantCause:  ErrInvalidRequestID,
			wantReason: ReasonInvalidRequestID,
		},
		{
			name: "custom_format_valid",
			raw:  "req_42",
			parser: RequestIDParser{
				CustomFormat: func(s string) bool { return strings.HasPrefix(s, "req_") },
			},
			wantStr:  "req_42",
			wantUUID: false,
		},
		{
			name: "custom_format_invalid",
			raw:  "bad_42",
			parser: RequestIDParser{
				CustomFormat: func(s string) bool { return strings.HasPrefix(s, "req_") },
			},
			wantCause:  ErrInvalidRequestID,
			wantReason: ReasonInvalidRequestID,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.parser.Parse(tc.raw)
			if tc.wantCause != nil {
				assertStatusError(t, err, aipstatus.CodeInvalidArgument, tc.wantReason, tc.wantCause)
				return
			}
			if err != nil {
				t.Fatalf("Parse(%q) unexpected error: %v", tc.raw, err)
			}
			if got.IsZero() != tc.wantZero {
				t.Errorf("IsZero() = %v, want %v", got.IsZero(), tc.wantZero)
			}
			if got.String() != tc.wantStr {
				t.Errorf("String() = %q, want %q", got.String(), tc.wantStr)
			}
			u, hasUUID := got.UUID()
			if hasUUID != tc.wantUUID {
				t.Errorf("UUID() ok = %v, want %v", hasUUID, tc.wantUUID)
			}
			if hasUUID && u.String() != tc.wantStr {
				t.Errorf("UUID().String() = %q, want %q", u.String(), tc.wantStr)
			}
		})
	}
}

func TestRequestIDParserOptionValidation(t *testing.T) {
	const sampleUUID = "550e8400-e29b-41d4-a716-446655440000"

	tests := []struct {
		name   string
		parser RequestIDParser
	}{
		{
			name:   "custom_format_conflicts_with_case_sensitive",
			parser: RequestIDParser{CustomFormat: func(string) bool { return true }, CaseSensitive: true},
		},
		{
			name:   "negative_max_length",
			parser: RequestIDParser{MaxLength: -1},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.parser.Parse(sampleUUID)
			if !errors.Is(err, ErrInvalidOption) {
				t.Errorf("err = %v, want ErrInvalidOption", err)
			}
			if _, ok := aipstatus.FromError(err); ok {
				t.Errorf("ErrInvalidOption must be plain error, not *aipstatus.Error")
			}
		})
	}
}

func TestRequestIDConstructorsAndEquality(t *testing.T) {
	id := NewRequestID()
	if id.IsZero() {
		t.Fatalf("NewRequestID() returned zero RequestID")
	}
	u, ok := id.UUID()
	if !ok || u.IsZero() {
		t.Fatalf("NewRequestID().UUID() = (%v, %v), want valid UUID", u, ok)
	}

	fromUUID, err := RequestIDFromUUID(u)
	if err != nil {
		t.Fatalf("RequestIDFromUUID() err = %v", err)
	}
	if !fromUUID.Equal(id) || fromUUID != id {
		t.Errorf("RequestIDFromUUID(%v) = %q, want %q", u, fromUUID, id)
	}

	if _, err := RequestIDFromUUID(values.UUID{}); err == nil {
		t.Errorf("RequestIDFromUUID(zero) succeeded, want error")
	} else {
		assertStatusError(t, err, aipstatus.CodeInvalidArgument, ReasonInvalidRequestID, ErrInvalidRequestID)
	}

	var nonV4 values.UUID
	nonV4[6] = 0x10
	nonV4[8] = 0x80
	if _, err := RequestIDFromUUID(nonV4); !errors.Is(err, ErrInvalidRequestID) {
		t.Errorf("RequestIDFromUUID(v1) err = %v, want ErrInvalidRequestID", err)
	}

	parsed := MustParseRequestID(strings.ToUpper(id.String()))
	if !parsed.Equal(id) {
		t.Errorf("case-normalized parsed ID %q != %q", parsed, id)
	}

	parsedByParser := (RequestIDParser{Required: true}).MustParse(id.String())
	if !parsedByParser.Equal(id) {
		t.Errorf("MustParse ID %q != %q", parsedByParser, id)
	}

	defer func() {
		if recover() == nil {
			t.Errorf("MustParseRequestID should panic on invalid input")
		}
	}()
	MustParseRequestID("invalid")
}

func TestRequestIDTextMarshaling(t *testing.T) {
	type payload struct {
		ID RequestID `json:"id"`
	}

	cases := []RequestID{
		{},
		NewRequestID(),
	}
	for _, want := range cases {
		data, err := json.Marshal(payload{ID: want})
		if err != nil {
			t.Fatalf("json.Marshal(%q) err = %v", want, err)
		}
		var got payload
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("json.Unmarshal(%s) err = %v", data, err)
		}
		if diff := cmp.Diff(want, got.ID, cmp.AllowUnexported(RequestID{})); diff != "" {
			t.Errorf("round-trip mismatch (-want +got):\n%s", diff)
		}
	}

	var nilID *RequestID
	if err := nilID.UnmarshalText([]byte(NewRequestID().String())); !errors.Is(err, ErrInvalidRequestID) {
		t.Errorf("nil UnmarshalText err = %v, want ErrInvalidRequestID", err)
	}

	var target RequestID
	if err := target.UnmarshalText([]byte("bad")); !errors.Is(err, ErrInvalidRequestID) {
		t.Errorf("UnmarshalText(bad) err = %v, want ErrInvalidRequestID", err)
	}
}

func TestHashFingerprint(t *testing.T) {
	h1 := HashFingerprint([]byte("a"), []byte("bc"))
	h2 := HashFingerprint([]byte("ab"), []byte("c"))
	h3 := HashFingerprint([]byte("a"), []byte("bc"))
	hEmptyNone := HashFingerprint()
	hEmptyOne := HashFingerprint([]byte{})

	if len(h1) != 32 {
		t.Fatalf("len(HashFingerprint) = %d, want 32", len(h1))
	}
	if !bytes.Equal(h1, h3) {
		t.Errorf("identical inputs produced different fingerprints")
	}
	if bytes.Equal(h1, h2) {
		t.Errorf("length-prefixing failed to distinguish part boundaries")
	}
	if bytes.Equal(hEmptyNone, hEmptyOne) {
		t.Errorf("part-count prefix failed to distinguish 0 parts from 1 empty part")
	}
}

func BenchmarkParseRequestID(b *testing.B) {
	raw := "550E8400-E29B-41D4-A716-446655440000"
	b.ReportAllocs()
	for b.Loop() {
		_, err := ParseRequestID(raw)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHashFingerprint(b *testing.B) {
	p1 := []byte("publishers/acme")
	p2 := []byte(`{"title":"Go Programming","isbn":"978-0134190440"}`)
	b.ReportAllocs()
	for b.Loop() {
		_ = HashFingerprint(p1, p2)
	}
}
