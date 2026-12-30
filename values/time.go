package values

import (
	"fmt"
	"time"
)

// TimestampValidator validates [time.Time] values against RFC 3339 year bounds
// and optional inclusive minimum and maximum times.
//
// The zero value rejects zero [time.Time] values, enforces RFC 3339 years
// 0001..9999, and applies no explicit Min or Max bounds. Setting Min after Max
// fails with [ErrInvalidOption].
type TimestampValidator struct {
	// AllowZero permits the zero [time.Time], bypassing Min and Max checks when the timestamp is zero.
	AllowZero bool
	// Min sets an inclusive lower bound on non-zero timestamps when non-zero.
	Min time.Time
	// Max sets an inclusive upper bound on non-zero timestamps when non-zero.
	Max time.Time
}

// DurationValidator validates [time.Duration] values against sign rules and
// optional inclusive minimum and maximum bounds.
//
// The zero value rejects negative durations and applies no explicit Min or Max
// bounds. Setting a negative Min or Max without AllowNegative, or setting
// Min > Max, fails with [ErrInvalidOption].
type DurationValidator struct {
	// AllowNegative permits negative durations and negative Min or Max bounds.
	AllowNegative bool
	// Min sets an inclusive lower bound when non-zero.
	Min time.Duration
	// Max sets an inclusive upper bound when non-zero.
	Max time.Duration
}

// NormalizeTimestamp converts a non-zero timestamp to UTC and strips any monotonic clock reading.
// A zero [time.Time] is returned as the pure zero [time.Time].
func NormalizeTimestamp(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Round(0)
}

// Validate checks that t is non-zero (unless AllowZero is true), falls within
// RFC 3339 years 0001..9999, and satisfies any configured Min and Max bounds.
//
// It returns a plain error wrapping [ErrInvalidOption] for invalid configuration,
// or an [*aipstatus.Error] wrapping [ErrInvalidTimestamp] on validation failure.
func (v TimestampValidator) Validate(t time.Time) error {
	hasMin := !v.Min.IsZero()
	hasMax := !v.Max.IsZero()
	if hasMin && hasMax && v.Min.After(v.Max) {
		return fmt.Errorf("%w: minimum time must not be after maximum time", ErrInvalidOption)
	}

	if t.IsZero() {
		if v.AllowZero {
			return nil
		}
		return newError(ReasonInvalidTimestamp, ErrInvalidTimestamp, "Timestamp must not be zero.", nil)
	}

	year := t.UTC().Year()
	if year < 1 || year > 9999 {
		return newError(ReasonInvalidTimestamp, ErrInvalidTimestamp, "Timestamp year must be between 0001 and 9999.", nil)
	}
	if hasMin && t.Before(v.Min) {
		return newError(ReasonInvalidTimestamp, ErrInvalidTimestamp, "Timestamp is before the configured minimum time.", nil)
	}
	if hasMax && t.After(v.Max) {
		return newError(ReasonInvalidTimestamp, ErrInvalidTimestamp, "Timestamp is after the configured maximum time.", nil)
	}
	return nil
}

// ValidateTimestamp checks that t is non-zero and falls within RFC 3339 years
// 0001..9999 using the default [TimestampValidator].
func ValidateTimestamp(t time.Time) error {
	return (TimestampValidator{}).Validate(t)
}

// Validate checks that d is non-negative (unless AllowNegative is true) and
// satisfies any configured Min and Max bounds.
//
// It returns a plain error wrapping [ErrInvalidOption] for invalid or conflicting
// configuration, or an [*aipstatus.Error] wrapping [ErrInvalidDuration] on
// validation failure.
func (v DurationValidator) Validate(d time.Duration) error {
	hasMin := v.Min != 0
	hasMax := v.Max != 0
	if !v.AllowNegative && ((hasMin && v.Min < 0) || (hasMax && v.Max < 0)) {
		return fmt.Errorf("%w: negative duration bound requires AllowNegative", ErrInvalidOption)
	}
	if hasMin && hasMax && v.Min > v.Max {
		return fmt.Errorf("%w: minimum duration must not exceed maximum duration", ErrInvalidOption)
	}

	if !v.AllowNegative && d < 0 {
		return newError(ReasonInvalidDuration, ErrInvalidDuration, "Duration must not be negative.", nil)
	}
	if hasMin && d < v.Min {
		return newError(ReasonInvalidDuration, ErrInvalidDuration, "Duration is shorter than the configured minimum.", nil)
	}
	if hasMax && d > v.Max {
		return newError(ReasonInvalidDuration, ErrInvalidDuration, "Duration exceeds the configured maximum.", nil)
	}
	return nil
}

// ValidateDuration checks that d is non-negative using the default
// [DurationValidator].
func ValidateDuration(d time.Duration) error {
	return (DurationValidator{}).Validate(d)
}
