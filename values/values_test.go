package values_test

import (
	"errors"
	"testing"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/values"
)

func assertStatusError(t *testing.T, err error, wantCode aipstatus.Code, wantReason string, wantCause error) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil error, want %v (%s)", wantCause, wantReason)
	}
	if !errors.Is(err, wantCause) {
		t.Errorf("errors.Is(%v, %v) = false, want true", err, wantCause)
	}
	if got := aipstatus.CodeOf(err); got != wantCode {
		t.Errorf("CodeOf(err) = %v, want %v", got, wantCode)
	}
	info, ok := aipstatus.DetailAs[aipstatus.ErrorInfo](err)
	if !ok {
		t.Fatalf("DetailAs[ErrorInfo](%v) = false, want true", err)
	}
	if info.Reason != wantReason {
		t.Errorf("ErrorInfo.Reason = %q, want %q", info.Reason, wantReason)
	}
	if info.Domain != values.DefaultErrorDomain {
		t.Errorf("ErrorInfo.Domain = %q, want %q", info.Domain, values.DefaultErrorDomain)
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
	if !errors.Is(err, values.ErrInvalidOption) {
		t.Errorf("errors.Is(%v, ErrInvalidOption) = false, want true", err)
	}
	if _, ok := aipstatus.FromError(err); ok {
		t.Errorf("FromError(%v) = true, want plain error for ErrInvalidOption", err)
	}
}

func TestDefaultErrorDomainAndWrapping(t *testing.T) {
	_, err := values.ParseUUIDv4("not-a-uuid")
	assertStatusError(t, err, aipstatus.CodeInvalidArgument, values.ReasonInvalidUUID, values.ErrInvalidUUID)

	wrapped := aipstatus.WithField(aipstatus.WithDomain(err, "api.example.com"), "request_id")
	info, ok := aipstatus.DetailAs[aipstatus.ErrorInfo](wrapped)
	if !ok || info.Domain != "api.example.com" {
		t.Fatalf("WithDomain = (%+v, %v), want api.example.com", info, ok)
	}
	br, ok := aipstatus.DetailAs[aipstatus.BadRequest](wrapped)
	if !ok || len(br.FieldViolations) != 1 || br.FieldViolations[0].Field != "request_id" {
		t.Fatalf("WithField = (%+v, %v), want request_id", br, ok)
	}
}
