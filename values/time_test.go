package values_test

import (
	"testing"
	"time"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/values"
)

func TestNormalizeAndValidateTimestamp(t *testing.T) {
	if got := values.NormalizeTimestamp(time.Time{}); !got.IsZero() {
		t.Errorf("NormalizeTimestamp(zero) = %v, want zero", got)
	}

	now := time.Now()
	normNow := values.NormalizeTimestamp(now)
	if normNow.Location() != time.UTC {
		t.Errorf("NormalizeTimestamp location = %v, want UTC", normNow.Location())
	}
	if normNow != normNow.Round(0) {
		t.Errorf("NormalizeTimestamp did not strip monotonic clock: %v", normNow)
	}

	t1 := time.Date(2026, 6, 15, 12, 0, 0, 0, time.FixedZone("UTC+2", 2*3600))
	t2 := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	if values.NormalizeTimestamp(t1) != t2 {
		t.Errorf("NormalizeTimestamp(%v) = %v, want %v", t1, values.NormalizeTimestamp(t1), t2)
	}

	minT := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	maxT := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)

	tests := []struct {
		name       string
		input      time.Time
		validator  *values.TimestampValidator
		wantErr    error
		wantOptErr bool
	}{
		{name: "valid timestamp", input: t2},
		{name: "zero rejected by default", input: time.Time{}, wantErr: values.ErrInvalidTimestamp},
		{name: "zero allowed with option", input: time.Time{}, validator: &values.TimestampValidator{AllowZero: true, Min: minT}},
		{name: "within bounds", input: t2, validator: &values.TimestampValidator{Min: minT, Max: maxT}},
		{name: "before min", input: minT.Add(-time.Second), validator: &values.TimestampValidator{Min: minT}, wantErr: values.ErrInvalidTimestamp},
		{name: "after max", input: maxT.Add(time.Second), validator: &values.TimestampValidator{Max: maxT}, wantErr: values.ErrInvalidTimestamp},
		{name: "year 0 rejected", input: time.Date(0, 12, 31, 0, 0, 0, 0, time.UTC), wantErr: values.ErrInvalidTimestamp},
		{name: "year 10000 rejected", input: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC), wantErr: values.ErrInvalidTimestamp},
		{name: "min after max invalid", input: t2, validator: &values.TimestampValidator{Min: maxT, Max: minT}, wantOptErr: true},
		{name: "zero validator struct", input: t2, validator: &values.TimestampValidator{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.validator == nil {
				err = values.ValidateTimestamp(tc.input)
			} else {
				err = tc.validator.Validate(tc.input)
			}
			if tc.wantOptErr {
				assertInvalidOption(t, err)
				return
			}
			if tc.wantErr != nil {
				assertStatusError(t, err, aipstatus.CodeInvalidArgument, values.ReasonInvalidTimestamp, tc.wantErr)
				return
			}
			if err != nil {
				t.Fatalf("ValidateTimestamp unexpected error: %v", err)
			}
		})
	}
}

func TestValidateDuration(t *testing.T) {
	tests := []struct {
		name       string
		input      time.Duration
		validator  *values.DurationValidator
		wantErr    error
		wantOptErr bool
	}{
		{name: "zero valid", input: 0},
		{name: "positive valid", input: 5 * time.Second},
		{name: "negative rejected by default", input: -time.Second, wantErr: values.ErrInvalidDuration},
		{name: "negative allowed with AllowNegative", input: -5 * time.Second, validator: &values.DurationValidator{AllowNegative: true}},
		{name: "within bounds", input: 5 * time.Second, validator: &values.DurationValidator{Min: time.Second, Max: 10 * time.Second}},
		{name: "below min", input: 500 * time.Millisecond, validator: &values.DurationValidator{Min: time.Second}, wantErr: values.ErrInvalidDuration},
		{name: "above max", input: 11 * time.Second, validator: &values.DurationValidator{Max: 10 * time.Second}, wantErr: values.ErrInvalidDuration},
		{name: "negative bounds with AllowNegative", input: -3 * time.Second, validator: &values.DurationValidator{AllowNegative: true, Min: -5 * time.Second, Max: -time.Second}},
		{name: "negative min without AllowNegative fails", input: time.Second, validator: &values.DurationValidator{Min: -time.Second}, wantOptErr: true},
		{name: "negative max without AllowNegative fails", input: time.Second, validator: &values.DurationValidator{Max: -time.Second}, wantOptErr: true},
		{name: "min > max fails", input: time.Second, validator: &values.DurationValidator{Min: 5 * time.Second, Max: time.Second}, wantOptErr: true},
		{name: "zero validator struct", input: time.Second, validator: &values.DurationValidator{}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.validator == nil {
				err = values.ValidateDuration(tc.input)
			} else {
				err = tc.validator.Validate(tc.input)
			}
			if tc.wantOptErr {
				assertInvalidOption(t, err)
				return
			}
			if tc.wantErr != nil {
				assertStatusError(t, err, aipstatus.CodeInvalidArgument, values.ReasonInvalidDuration, tc.wantErr)
				return
			}
			if err != nil {
				t.Fatalf("ValidateDuration(%v) unexpected error: %v", tc.input, err)
			}
		})
	}
}
