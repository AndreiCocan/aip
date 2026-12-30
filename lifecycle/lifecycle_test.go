package lifecycle

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/etag"
)

type statusExpectation struct {
	code     aipstatus.Code
	reason   string
	cause    error
	metadata map[string]string
}

func assertStatusError(t *testing.T, err error, want statusExpectation) {
	t.Helper()
	if err == nil {
		t.Fatalf("got nil error, want code %s reason %q", want.code, want.reason)
	}
	if want.cause != nil && !errors.Is(err, want.cause) {
		t.Errorf("errors.Is(%v, %v) = false, want true", err, want.cause)
	}
	st, ok := aipstatus.FromError(err)
	if !ok {
		t.Fatalf("aipstatus.FromError(%v) = (_, false), want true", err)
	}
	if got := st.Code(); got != want.code {
		t.Errorf("status code = %s, want %s", got, want.code)
	}
	info := st.ErrorInfo()
	if want.reason != "" && info.Reason != want.reason {
		t.Errorf("ErrorInfo.Reason = %q, want %q", info.Reason, want.reason)
	}
	if info.Domain != DefaultErrorDomain {
		t.Errorf("ErrorInfo.Domain = %q, want %q", info.Domain, DefaultErrorDomain)
	}
	if want.metadata != nil {
		if diff := cmp.Diff(want.metadata, info.Metadata); diff != "" {
			t.Errorf("ErrorInfo.Metadata mismatch (-want +got):\n%s", diff)
		}
	}
}

func TestErrorHelpersDetails(t *testing.T) {
	t.Run("not_found_with_resource_name", func(t *testing.T) {
		err := notFoundError("publishers/1/books/2")
		assertStatusError(t, err, statusExpectation{
			code:   aipstatus.CodeNotFound,
			reason: ReasonResourceNotFound,
			cause:  ErrResourceNotFound,
		})
		st, _ := aipstatus.FromError(err)
		ri, ok := aipstatus.DetailAs[aipstatus.ResourceInfo](st)
		if !ok {
			t.Fatalf("missing ResourceInfo detail")
		}
		if ri.ResourceName != "publishers/1/books/2" {
			t.Errorf("ResourceInfo.ResourceName = %q, want %q", ri.ResourceName, "publishers/1/books/2")
		}
	})

	t.Run("not_found_invalid_utf8_resource_name_sanitized", func(t *testing.T) {
		err := notFoundError("\xff")
		assertStatusError(t, err, statusExpectation{
			code:   aipstatus.CodeNotFound,
			reason: ReasonResourceNotFound,
			cause:  ErrResourceNotFound,
		})
		st, _ := aipstatus.FromError(err)
		ri, ok := aipstatus.DetailAs[aipstatus.ResourceInfo](st)
		if !ok {
			t.Fatalf("missing ResourceInfo detail")
		}
		if ri.ResourceName != "" {
			t.Errorf("ResourceInfo.ResourceName = %q, want empty", ri.ResourceName)
		}
	})

	t.Run("precondition_invalid_utf8_subject_sanitized", func(t *testing.T) {
		err := preconditionError(ReasonHasChildResources, ErrHasChildResources, "\xff", "Blocked.", nil)
		assertStatusError(t, err, statusExpectation{
			code:   aipstatus.CodeFailedPrecondition,
			reason: ReasonHasChildResources,
			cause:  ErrHasChildResources,
		})
		st, _ := aipstatus.FromError(err)
		pf, ok := aipstatus.DetailAs[aipstatus.PreconditionFailure](st)
		if !ok {
			t.Fatalf("missing PreconditionFailure detail")
		}
		if pf.Violations[0].Subject != "" {
			t.Errorf("PreconditionViolation.Subject = %q, want empty", pf.Violations[0].Subject)
		}
	})

	t.Run("parse_and_check_etag_delegates_to_etag", func(t *testing.T) {
		current := etag.MustNewStrong("v1")

		parsed, err := parseAndCheckETag(`"v1"`, current, freshnessConfig{requireETag: true})
		if err != nil || parsed != current {
			t.Fatalf("parseAndCheckETag() exact match = (%v, %v), want (%v, nil)", parsed, err, current)
		}

		_, err = parseAndCheckETag(`"v2"`, current, freshnessConfig{})
		assertStatusError(t, err, statusExpectation{
			code:   aipstatus.CodeAborted,
			reason: etag.ReasonETagMismatch,
			cause:  etag.ErrETagMismatch,
		})

		_, err = parseAndCheckETag("", current, freshnessConfig{requireETag: true})
		assertStatusError(t, err, statusExpectation{
			code:   aipstatus.CodeInvalidArgument,
			reason: etag.ReasonMissingETag,
			cause:  etag.ErrMissingETag,
		})

		weakParsed, err := parseAndCheckETag(`W/"v1"`, current, freshnessConfig{weakETag: true})
		if err != nil || weakParsed != etag.MustNewWeak("v1") {
			t.Fatalf("parseAndCheckETag() weak match = (%v, %v)", weakParsed, err)
		}
	})
}
