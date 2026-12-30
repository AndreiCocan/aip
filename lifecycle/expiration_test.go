package lifecycle

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/values"
)

func TestExpirationMethods(t *testing.T) {
	t0 := time.Date(2025, 5, 1, 10, 0, 0, 0, time.UTC)
	exp := Expiration{ExpireTime: t0}

	var zero Expiration
	if zero.IsSet() {
		t.Errorf("zero.IsSet() = true, want false")
	}
	if zero.IsExpired(t0) {
		t.Errorf("zero.IsExpired(t0) = true, want false")
	}
	if got := zero.RemainingTTL(t0); got != 0 {
		t.Errorf("zero.RemainingTTL(t0) = %v, want 0", got)
	}

	if !exp.IsSet() {
		t.Errorf("exp.IsSet() = false, want true")
	}
	if exp.IsExpired(t0.Add(-time.Nanosecond)) {
		t.Errorf("exp.IsExpired(before) = true, want false")
	}
	if !exp.IsExpired(t0) {
		t.Errorf("exp.IsExpired(equal) = false, want true")
	}
	if !exp.IsExpired(t0.Add(time.Second)) {
		t.Errorf("exp.IsExpired(after) = false, want true")
	}
	if got := exp.RemainingTTL(t0.Add(-5 * time.Minute)); got != 5*time.Minute {
		t.Errorf("exp.RemainingTTL(before) = %v, want 5m", got)
	}
	if got := exp.RemainingTTL(t0); got != 0 {
		t.Errorf("exp.RemainingTTL(equal) = %v, want 0", got)
	}
	if got := exp.RemainingTTL(t0.Add(time.Minute)); got != 0 {
		t.Errorf("exp.RemainingTTL(after) = %v, want 0", got)
	}
}

func TestResolveExpiration(t *testing.T) {
	loc := time.FixedZone("UTC-5", -5*3600)
	nowLocal := time.Date(2025, 7, 1, 7, 0, 0, 0, loc)
	nowUTC := time.Date(2025, 7, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name       string
		now        time.Time
		in         ExpirationInput
		policy     ExpirationPolicy
		wantExpire time.Time
		wantStatus *statusExpectation
		wantOptErr bool
	}{
		{
			name:       "unset_returns_zero_expiration",
			now:        nowUTC,
			in:         ExpirationInput{},
			wantExpire: time.Time{},
		},
		{
			name:       "ttl_resolved_to_utc_expire_time",
			now:        nowLocal,
			in:         ExpirationInput{TTL: new(2 * time.Hour)},
			wantExpire: nowUTC.Add(2 * time.Hour),
		},
		{
			name:       "expire_time_normalized_to_utc",
			now:        nowUTC,
			in:         ExpirationInput{ExpireTime: nowLocal.Add(time.Hour)},
			wantExpire: nowUTC.Add(time.Hour),
		},
		{
			name:       "default_ttl_applied_when_unset",
			now:        nowUTC,
			in:         ExpirationInput{},
			policy:     ExpirationPolicy{DefaultTTL: 24 * time.Hour},
			wantExpire: nowUTC.Add(24 * time.Hour),
		},
		{
			name:   "require_expiration_fails_when_unset",
			now:    nowUTC,
			in:     ExpirationInput{},
			policy: ExpirationPolicy{RequireExpiration: true},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonExpirationRequired,
				cause:  ErrExpirationRequired,
			},
		},
		{
			name: "both_expire_time_and_ttl_conflict",
			now:  nowUTC,
			in:   ExpirationInput{ExpireTime: nowUTC.Add(time.Hour), TTL: new(time.Hour)},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonExpirationConflict,
				cause:  ErrExpirationConflict,
			},
		},
		{
			name: "both_expire_time_and_explicit_zero_ttl_conflict",
			now:  nowUTC,
			in:   ExpirationInput{ExpireTime: nowUTC.Add(time.Hour), TTL: new(time.Duration(0))},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonExpirationConflict,
				cause:  ErrExpirationConflict,
			},
		},
		{
			name: "negative_ttl_rejected",
			now:  nowUTC,
			in:   ExpirationInput{TTL: new(-time.Second)},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidTTL,
				cause:  ErrInvalidTTL,
			},
		},
		{
			name: "explicit_zero_ttl_rejected_by_default",
			now:  nowUTC,
			in:   ExpirationInput{TTL: new(time.Duration(0))},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidTTL,
				cause:  ErrInvalidTTL,
			},
		},
		{
			name:       "explicit_zero_ttl_allowed_with_option",
			now:        nowUTC,
			in:         ExpirationInput{TTL: new(time.Duration(0))},
			policy:     ExpirationPolicy{AllowZeroTTL: true},
			wantExpire: nowUTC,
		},
		{
			name:   "ttl_below_min_rejected",
			now:    nowUTC,
			in:     ExpirationInput{TTL: new(30 * time.Second)},
			policy: ExpirationPolicy{MinTTL: time.Minute},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidTTL,
				cause:  ErrInvalidTTL,
			},
		},
		{
			name:   "ttl_above_max_rejected",
			now:    nowUTC,
			in:     ExpirationInput{TTL: new(2 * time.Hour)},
			policy: ExpirationPolicy{MaxTTL: time.Hour},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidTTL,
				cause:  ErrInvalidTTL,
			},
		},
		{
			name: "ttl_overflow_year_9999_rejected",
			now:  time.Date(9999, 12, 31, 23, 0, 0, 0, time.UTC),
			in:   ExpirationInput{TTL: new(2 * time.Hour)},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidExpireTime,
				cause:  ErrInvalidExpireTime,
			},
		},
		{
			name: "past_expire_time_rejected_by_default",
			now:  nowUTC,
			in:   ExpirationInput{ExpireTime: nowUTC.Add(-time.Second)},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidExpireTime,
				cause:  ErrInvalidExpireTime,
			},
		},
		{
			name:       "past_expire_time_allowed_with_option",
			now:        nowUTC,
			in:         ExpirationInput{ExpireTime: nowUTC.Add(-time.Minute)},
			policy:     ExpirationPolicy{AllowPastExpireTime: true},
			wantExpire: nowUTC.Add(-time.Minute),
		},
		{
			name: "equal_expire_time_rejected_without_allow_zero_ttl",
			now:  nowUTC,
			in:   ExpirationInput{ExpireTime: nowUTC},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidExpireTime,
				cause:  ErrInvalidExpireTime,
			},
		},
		{
			name:       "equal_expire_time_allowed_with_allow_zero_ttl",
			now:        nowUTC,
			in:         ExpirationInput{ExpireTime: nowUTC},
			policy:     ExpirationPolicy{AllowZeroTTL: true},
			wantExpire: nowUTC,
		},
		{
			name:   "expire_time_below_min_ttl_rejected",
			now:    nowUTC,
			in:     ExpirationInput{ExpireTime: nowUTC.Add(30 * time.Second)},
			policy: ExpirationPolicy{MinTTL: time.Minute},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidExpireTime,
				cause:  ErrInvalidExpireTime,
			},
		},
		{
			name:   "expire_time_above_max_ttl_rejected",
			now:    nowUTC,
			in:     ExpirationInput{ExpireTime: nowUTC.Add(2 * time.Hour)},
			policy: ExpirationPolicy{MaxTTL: time.Hour},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidExpireTime,
				cause:  ErrInvalidExpireTime,
			},
		},
		{
			name: "expire_time_invalid_year_rejected",
			now:  nowUTC,
			in:   ExpirationInput{ExpireTime: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidExpireTime,
				cause:  ErrInvalidExpireTime,
			},
		},
		{
			name: "zero_now_fails",
			now:  time.Time{},
			in:   ExpirationInput{TTL: new(time.Minute)},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: values.ReasonInvalidTimestamp,
				cause:  values.ErrInvalidTimestamp,
			},
		},
		{
			name:       "default_ttl_and_require_expiration_mutually_exclusive",
			now:        nowUTC,
			policy:     ExpirationPolicy{DefaultTTL: time.Hour, RequireExpiration: true},
			wantOptErr: true,
		},
		{
			name:       "allow_past_expire_time_and_min_ttl_mutually_exclusive",
			now:        nowUTC,
			policy:     ExpirationPolicy{AllowPastExpireTime: true, MinTTL: time.Minute},
			wantOptErr: true,
		},
		{
			name:       "negative_default_ttl",
			now:        nowUTC,
			policy:     ExpirationPolicy{DefaultTTL: -time.Second},
			wantOptErr: true,
		},
		{
			name:       "negative_min_ttl",
			now:        nowUTC,
			policy:     ExpirationPolicy{MinTTL: -time.Second},
			wantOptErr: true,
		},
		{
			name:       "negative_max_ttl",
			now:        nowUTC,
			policy:     ExpirationPolicy{MaxTTL: -time.Second},
			wantOptErr: true,
		},
		{
			name:       "min_greater_than_max",
			now:        nowUTC,
			policy:     ExpirationPolicy{MinTTL: time.Hour, MaxTTL: time.Minute},
			wantOptErr: true,
		},
		{
			name:       "default_less_than_min",
			now:        nowUTC,
			policy:     ExpirationPolicy{MinTTL: time.Hour, DefaultTTL: time.Minute},
			wantOptErr: true,
		},
		{
			name:       "default_greater_than_max",
			now:        nowUTC,
			policy:     ExpirationPolicy{MaxTTL: time.Minute, DefaultTTL: time.Hour},
			wantOptErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.policy.Resolve(tc.now, tc.in)
			if tc.wantOptErr {
				if !errors.Is(err, ErrInvalidOption) {
					t.Fatalf("Resolve() err = %v, want %v", err, ErrInvalidOption)
				}
				return
			}
			if tc.wantStatus != nil {
				assertStatusError(t, err, *tc.wantStatus)
				return
			}
			if err != nil {
				t.Fatalf("Resolve() unexpected error: %v", err)
			}
			if tc.wantExpire.IsZero() {
				if got.IsSet() {
					t.Errorf("got ExpireTime %v, want zero", got.ExpireTime)
				}
				return
			}
			if !got.ExpireTime.Equal(tc.wantExpire) || got.ExpireTime.Location() != time.UTC {
				t.Errorf("ExpireTime = %v (%v), want %v (UTC)", got.ExpireTime, got.ExpireTime.Location(), tc.wantExpire)
			}
		})
	}

	if got, err := ResolveExpiration(nowUTC, ExpirationInput{TTL: new(time.Hour)}); err != nil || !got.ExpireTime.Equal(nowUTC.Add(time.Hour)) {
		t.Fatalf("ResolveExpiration() default = (%+v, %v)", got, err)
	}
}

func TestFromTTLSeconds(t *testing.T) {
	tests := []struct {
		name       string
		seconds    int64
		policy     ExpirationPolicy
		wantTTL    time.Duration
		wantStatus *statusExpectation
		wantOptErr bool
	}{
		{
			name:    "positive_seconds",
			seconds: 300,
			wantTTL: 5 * time.Minute,
		},
		{
			name:    "max_representable_seconds",
			seconds: maxTTLSeconds,
			wantTTL: time.Duration(maxTTLSeconds) * time.Second,
		},
		{
			name:    "overflow_seconds_rejected",
			seconds: maxTTLSeconds + 1,
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidTTL,
				cause:  ErrInvalidTTL,
			},
		},
		{
			name:    "max_int64_overflow_rejected",
			seconds: math.MaxInt64,
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidTTL,
				cause:  ErrInvalidTTL,
			},
		},
		{
			name:    "negative_seconds_rejected",
			seconds: -1,
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidTTL,
				cause:  ErrInvalidTTL,
			},
		},
		{
			name:    "zero_seconds_rejected_by_default",
			seconds: 0,
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidTTL,
				cause:  ErrInvalidTTL,
			},
		},
		{
			name:    "zero_seconds_allowed_with_option",
			seconds: 0,
			policy:  ExpirationPolicy{AllowZeroTTL: true},
			wantTTL: 0,
		},
		{
			name:    "bounds_enforced",
			seconds: 120,
			policy:  ExpirationPolicy{MaxTTL: time.Minute},
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidTTL,
				cause:  ErrInvalidTTL,
			},
		},
		{
			name:       "invalid_option",
			seconds:    60,
			policy:     ExpirationPolicy{MinTTL: -time.Second},
			wantOptErr: true,
		},
		{
			name:       "conflicting_bounds_option",
			seconds:    60,
			policy:     ExpirationPolicy{MinTTL: time.Hour, MaxTTL: time.Minute},
			wantOptErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.policy.FromTTLSeconds(tc.seconds)
			if tc.wantOptErr {
				if !errors.Is(err, ErrInvalidOption) {
					t.Fatalf("FromTTLSeconds() err = %v, want %v", err, ErrInvalidOption)
				}
				return
			}
			if tc.wantStatus != nil {
				assertStatusError(t, err, *tc.wantStatus)
				return
			}
			if err != nil {
				t.Fatalf("FromTTLSeconds() unexpected error: %v", err)
			}
			if got.TTL == nil {
				t.Fatalf("TTL = nil, want non-nil")
			}
			if *got.TTL != tc.wantTTL {
				t.Errorf("*TTL = %v, want %v", *got.TTL, tc.wantTTL)
			}
		})
	}

	if got, err := FromTTLSeconds(60); err != nil || got.TTL == nil || *got.TTL != time.Minute {
		t.Fatalf("FromTTLSeconds(60) = (%+v, %v)", got, err)
	}
}

func BenchmarkResolveExpiration(b *testing.B) {
	now := time.Date(2025, 7, 1, 12, 0, 0, 0, time.UTC)
	in := ExpirationInput{TTL: new(time.Hour)}
	policy := ExpirationPolicy{MinTTL: time.Minute, MaxTTL: 24 * time.Hour}

	b.ReportAllocs()
	for b.Loop() {
		exp, err := policy.Resolve(now, in)
		if err != nil || !exp.IsSet() {
			b.Fatalf("unexpected result: exp=%+v err=%v", exp, err)
		}
	}
}
