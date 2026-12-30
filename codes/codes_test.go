package codes_test

import (
	"errors"
	"testing"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/codes"
)

func assertStatusError(t *testing.T, err error, wantReason string, wantCause error) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil error, want %v (%s)", wantCause, wantReason)
	}
	if !errors.Is(err, wantCause) {
		t.Errorf("errors.Is(%v, %v) = false, want true", err, wantCause)
	}
	if got := aipstatus.CodeOf(err); got != aipstatus.CodeInvalidArgument {
		t.Errorf("CodeOf(err) = %v, want %v", got, aipstatus.CodeInvalidArgument)
	}
	info, ok := aipstatus.DetailAs[aipstatus.ErrorInfo](err)
	if !ok {
		t.Fatalf("DetailAs[ErrorInfo](%v) = false, want true", err)
	}
	if info.Reason != wantReason {
		t.Errorf("ErrorInfo.Reason = %q, want %q", info.Reason, wantReason)
	}
	if info.Domain != codes.DefaultErrorDomain {
		t.Errorf("ErrorInfo.Domain = %q, want %q", info.Domain, codes.DefaultErrorDomain)
	}
	if br, hasBR := aipstatus.DetailAs[aipstatus.BadRequest](err); hasBR {
		t.Errorf("unexpected BadRequest detail: %+v", br)
	}
}

func assertInvalidOption(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil error, want ErrInvalidOption")
	}
	if !errors.Is(err, codes.ErrInvalidOption) {
		t.Errorf("errors.Is(%v, ErrInvalidOption) = false, want true", err)
	}
	if _, ok := aipstatus.FromError(err); ok {
		t.Errorf("FromError(%v) = true, want plain error for ErrInvalidOption", err)
	}
}

func TestInvalidAllowlistEntry(t *testing.T) {
	_, err := (codes.RegionParser{Allowed: []string{""}}).Parse("US")
	assertInvalidOption(t, err)
	_, err = (codes.CurrencyParser{Allowed: []string{""}}).Parse("USD")
	assertInvalidOption(t, err)
	_, err = (codes.LanguageParser{Allowed: []string{""}}).Parse("en-US")
	assertInvalidOption(t, err)
	_, err = (codes.MediaTypeParser{Allowed: []string{""}}).Parse("application/json")
	assertInvalidOption(t, err)
	_, err = (codes.TimeZoneParser{Allowed: []string{""}}).Parse("UTC")
	assertInvalidOption(t, err)
	_, err = (codes.UTCOffsetParser{Allowed: []string{""}}).Parse("Z")
	assertInvalidOption(t, err)
}
