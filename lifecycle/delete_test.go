package lifecycle

import (
	"testing"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/etag"
)

func TestDeleteAction(t *testing.T) {
	tests := []struct {
		action    DeleteAction
		wantValid bool
		wantStr   string
	}{
		{action: DeleteActionUnspecified, wantValid: false, wantStr: "UNSPECIFIED"},
		{action: DeleteActionDelete, wantValid: true, wantStr: "DELETE"},
		{action: DeleteActionNoOp, wantValid: true, wantStr: "NO_OP"},
		{action: DeleteActionCascade, wantValid: true, wantStr: "CASCADE"},
		{action: DeleteAction(99), wantValid: false, wantStr: "DELETE_ACTION(99)"},
	}

	for _, tc := range tests {
		t.Run(tc.wantStr, func(t *testing.T) {
			if got := tc.action.Valid(); got != tc.wantValid {
				t.Errorf("Valid() = %v, want %v", got, tc.wantValid)
			}
			if got := tc.action.String(); got != tc.wantStr {
				t.Errorf("String() = %q, want %q", got, tc.wantStr)
			}
		})
	}
}

func TestCheckDelete(t *testing.T) {
	etagV1 := etag.MustNewStrong("v1")
	weakV1 := etag.MustNewWeak("v1")

	tests := []struct {
		name       string
		req        DeleteRequest
		target     DeleteTarget
		policy     DeletePolicy
		wantAction DeleteAction
		wantETag   etag.ETag
		wantStatus *statusExpectation
	}{
		{
			name:       "existing_simple_delete",
			req:        DeleteRequest{},
			target:     DeleteTarget{ResourceName: "books/1", Exists: true, ETag: etagV1},
			wantAction: DeleteActionDelete,
		},
		{
			name:   "missing_without_allow_missing_returns_not_found",
			req:    DeleteRequest{},
			target: DeleteTarget{ResourceName: "books/1", Exists: false},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeNotFound,
				reason: ReasonResourceNotFound,
				cause:  ErrResourceNotFound,
			},
		},
		{
			name:       "missing_with_allow_missing_ignores_required_and_malformed_etag",
			req:        DeleteRequest{AllowMissing: true, ETag: "not-a-valid-etag"},
			target:     DeleteTarget{ResourceName: "books/1", Exists: false, ETag: etagV1},
			policy:     DeletePolicy{RequireETag: true},
			wantAction: DeleteActionNoOp,
		},
		{
			name:       "missing_with_allow_missing_ignores_missing_required_etag",
			req:        DeleteRequest{AllowMissing: true},
			target:     DeleteTarget{ResourceName: "books/1", Exists: false},
			policy:     DeletePolicy{RequireETag: true},
			wantAction: DeleteActionNoOp,
		},
		{
			name:   "existing_missing_required_etag_fails",
			req:    DeleteRequest{},
			target: DeleteTarget{ResourceName: "books/1", Exists: true, ETag: etagV1},
			policy: DeletePolicy{RequireETag: true},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: etag.ReasonMissingETag,
				cause:  etag.ErrMissingETag,
			},
		},
		{
			name:   "existing_malformed_etag_fails",
			req:    DeleteRequest{ETag: "unquoted"},
			target: DeleteTarget{ResourceName: "books/1", Exists: true, ETag: etagV1},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: etag.ReasonInvalidETag,
				cause:  etag.ErrInvalidETag,
			},
		},
		{
			name:   "existing_etag_mismatch_returns_aborted",
			req:    DeleteRequest{ETag: `"v2"`},
			target: DeleteTarget{ResourceName: "books/1", Exists: true, ETag: etagV1},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeAborted,
				reason: etag.ReasonETagMismatch,
				cause:  etag.ErrETagMismatch,
			},
		},
		{
			name:       "existing_strong_etag_match",
			req:        DeleteRequest{ETag: etagV1.String()},
			target:     DeleteTarget{ResourceName: "books/1", Exists: true, ETag: etagV1},
			policy:     DeletePolicy{RequireETag: true},
			wantAction: DeleteActionDelete,
			wantETag:   etagV1,
		},
		{
			name:   "weak_etag_rejected_by_default",
			req:    DeleteRequest{ETag: weakV1.String()},
			target: DeleteTarget{ResourceName: "books/1", Exists: true, ETag: etagV1},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeAborted,
				reason: etag.ReasonETagMismatch,
				cause:  etag.ErrETagMismatch,
			},
		},
		{
			name:       "weak_etag_accepted_with_option",
			req:        DeleteRequest{ETag: weakV1.String()},
			target:     DeleteTarget{ResourceName: "books/1", Exists: true, ETag: etagV1},
			policy:     DeletePolicy{WeakETag: true},
			wantAction: DeleteActionDelete,
			wantETag:   weakV1,
		},
		{
			name:   "has_children_without_force_fails_precondition",
			req:    DeleteRequest{},
			target: DeleteTarget{ResourceName: "publishers/1", Exists: true, HasChildren: true},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeFailedPrecondition,
				reason: ReasonHasChildResources,
				cause:  ErrHasChildResources,
			},
		},
		{
			name:       "has_children_with_force_cascades",
			req:        DeleteRequest{Force: true, ETag: etagV1.String()},
			target:     DeleteTarget{ResourceName: "publishers/1", Exists: true, HasChildren: true, ETag: etagV1},
			wantAction: DeleteActionCascade,
			wantETag:   etagV1,
		},
		{
			name:       "singleton_children_only_allowed_without_force",
			req:        DeleteRequest{},
			target:     DeleteTarget{ResourceName: "publishers/1", Exists: true, HasSingletonChildren: true},
			wantAction: DeleteActionDelete,
		},
		{
			name:   "both_singleton_and_non_singleton_children_requires_force",
			req:    DeleteRequest{},
			target: DeleteTarget{ResourceName: "publishers/1", Exists: true, HasChildren: true, HasSingletonChildren: true},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeFailedPrecondition,
				reason: ReasonHasChildResources,
				cause:  ErrHasChildResources,
			},
		},
		{
			name:       "force_without_children_still_returns_delete",
			req:        DeleteRequest{Force: true},
			target:     DeleteTarget{ResourceName: "publishers/1", Exists: true},
			wantAction: DeleteActionDelete,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			decision, err := tc.policy.Check(tc.req, tc.target)
			if tc.wantStatus != nil {
				assertStatusError(t, err, *tc.wantStatus)
				if decision != (DeleteDecision{}) {
					t.Errorf("decision = %+v, want zero", decision)
				}
				return
			}
			if err != nil {
				t.Fatalf("Check() unexpected error: %v", err)
			}
			if decision.Action != tc.wantAction {
				t.Errorf("Action = %s, want %s", decision.Action, tc.wantAction)
			}
			if decision.ETag != tc.wantETag {
				t.Errorf("ETag = %q, want %q", decision.ETag, tc.wantETag)
			}
			if decision.IsNoOp() != (tc.wantAction == DeleteActionNoOp) {
				t.Errorf("IsNoOp() = %v, want %v", decision.IsNoOp(), tc.wantAction == DeleteActionNoOp)
			}
			if decision.IsCascade() != (tc.wantAction == DeleteActionCascade) {
				t.Errorf("IsCascade() = %v, want %v", decision.IsCascade(), tc.wantAction == DeleteActionCascade)
			}
		})
	}

	if d, err := CheckDelete(DeleteRequest{}, DeleteTarget{ResourceName: "books/1", Exists: true}); err != nil || d.Action != DeleteActionDelete {
		t.Fatalf("CheckDelete() default = (%+v, %v)", d, err)
	}
}

func BenchmarkCheckDelete(b *testing.B) {
	tag := etag.MustNewStrong("v1")
	req := DeleteRequest{ETag: tag.String()}
	target := DeleteTarget{ResourceName: "publishers/1/books/2", Exists: true, ETag: tag}
	policy := DeletePolicy{RequireETag: true}

	b.ReportAllocs()
	for b.Loop() {
		decision, err := policy.Check(req, target)
		if err != nil || decision.Action != DeleteActionDelete || decision.ETag != tag {
			b.Fatalf("unexpected result: decision=%+v err=%v", decision, err)
		}
	}
}
