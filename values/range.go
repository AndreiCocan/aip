package values

import (
	"cmp"
	"time"
)

// RangeValidator validates and constructs half-open [Range] values.
//
// The zero value permits empty half-open ranges (start == end).
type RangeValidator[T cmp.Ordered] struct {
	// NonEmpty rejects empty half-open ranges (start == end) with [ErrInvalidRange].
	NonEmpty bool
}

// IntervalValidator validates and constructs half-open UTC [Interval] values.
//
// The zero value permits unbounded zero endpoints and empty bounded intervals
// (start == end).
type IntervalValidator struct {
	// Bounded requires both start and end timestamps to be non-zero.
	Bounded bool
	// NonEmpty rejects empty bounded intervals (start == end) with [ErrInvalidInterval].
	NonEmpty bool
}

func isNaN[T cmp.Ordered](v T) bool {
	other := v
	return v != other
}

// Range is an immutable half-open range [start, end) of ordered values.
//
// Range values are comparable and safe for concurrent read access.
// The zero value represents an empty range at the zero value of T.
type Range[T cmp.Ordered] struct {
	start T
	end   T
}

// New validates and constructs a half-open [Range] [start, end).
//
// NaN floating-point bounds and inverted bounds (start > end) fail with
// [ErrInvalidRange]. When NonEmpty is true, empty ranges (start == end) are
// also rejected.
func (v RangeValidator[T]) New(start, end T) (Range[T], error) {
	if isNaN(start) || isNaN(end) {
		return Range[T]{}, newError(ReasonInvalidRange, ErrInvalidRange, "Range bounds must not be NaN.", nil)
	}
	if start > end {
		return Range[T]{}, newError(ReasonInvalidRange, ErrInvalidRange, "Range start must not exceed end.", nil)
	}
	if v.NonEmpty && start == end {
		return Range[T]{}, newError(ReasonInvalidRange, ErrInvalidRange, "Range must not be empty.", nil)
	}
	return Range[T]{start: start, end: end}, nil
}

// MustNew calls [RangeValidator.New] and panics if validation fails.
func (v RangeValidator[T]) MustNew(start, end T) Range[T] {
	r, err := v.New(start, end)
	if err != nil {
		panic(err)
	}
	return r
}

// NewRange validates and constructs a half-open [Range] [start, end) using the
// default [RangeValidator].
func NewRange[T cmp.Ordered](start, end T) (Range[T], error) {
	return (RangeValidator[T]{}).New(start, end)
}

// MustNewRange calls [NewRange] and panics if validation fails.
func MustNewRange[T cmp.Ordered](start, end T) Range[T] {
	return (RangeValidator[T]{}).MustNew(start, end)
}

// Start returns the inclusive lower bound of r.
func (r Range[T]) Start() T {
	return r.start
}

// End returns the exclusive upper bound of r.
func (r Range[T]) End() T {
	return r.end
}

// IsEmpty reports whether r contains no values (start >= end or either bound is NaN).
func (r Range[T]) IsEmpty() bool {
	return isNaN(r.start) || isNaN(r.end) || r.start >= r.end
}

// Contains reports whether v lies within the half-open interval [start, end).
func (r Range[T]) Contains(v T) bool {
	if isNaN(v) || r.IsEmpty() {
		return false
	}
	return v >= r.start && v < r.end
}

// Overlaps reports whether r and other share at least one value.
// Abutting half-open ranges such as [0, 5) and [5, 10) do not overlap.
func (r Range[T]) Overlaps(other Range[T]) bool {
	if r.IsEmpty() || other.IsEmpty() {
		return false
	}
	return r.start < other.end && other.start < r.end
}

// InclusiveRange is an immutable closed range [first, last] of ordered values.
//
// InclusiveRange values are comparable and safe for concurrent read access.
type InclusiveRange[T cmp.Ordered] struct {
	first T
	last  T
}

// NewInclusiveRange validates and constructs a closed [InclusiveRange] [first, last].
//
// NaN floating-point bounds and inverted bounds (first > last) fail with [ErrInvalidRange].
func NewInclusiveRange[T cmp.Ordered](first, last T) (InclusiveRange[T], error) {
	if isNaN(first) || isNaN(last) {
		return InclusiveRange[T]{}, newError(ReasonInvalidRange, ErrInvalidRange, "Inclusive range bounds must not be NaN.", nil)
	}
	if first > last {
		return InclusiveRange[T]{}, newError(ReasonInvalidRange, ErrInvalidRange, "Inclusive range first must not exceed last.", nil)
	}

	return InclusiveRange[T]{first: first, last: last}, nil
}

// MustNewInclusiveRange calls [NewInclusiveRange] and panics if validation fails.
func MustNewInclusiveRange[T cmp.Ordered](first, last T) InclusiveRange[T] {
	r, err := NewInclusiveRange(first, last)
	if err != nil {
		panic(err)
	}
	return r
}

// First returns the inclusive lower bound of r.
func (r InclusiveRange[T]) First() T {
	return r.first
}

// Last returns the inclusive upper bound of r.
func (r InclusiveRange[T]) Last() T {
	return r.last
}

// Contains reports whether v lies within the closed interval [first, last].
func (r InclusiveRange[T]) Contains(v T) bool {
	if isNaN(v) || isNaN(r.first) || isNaN(r.last) || r.first > r.last {
		return false
	}
	return v >= r.first && v <= r.last
}

// Overlaps reports whether r and other share at least one value, including shared endpoints.
func (r InclusiveRange[T]) Overlaps(other InclusiveRange[T]) bool {
	if isNaN(r.first) || isNaN(r.last) || r.first > r.last {
		return false
	}
	if isNaN(other.first) || isNaN(other.last) || other.first > other.last {
		return false
	}
	return r.first <= other.last && other.first <= r.last
}

// Interval is an immutable half-open time interval [start, end) normalized to UTC
// with monotonic clock readings stripped for safe == comparison.
//
// A zero start represents an unbounded lower endpoint (-∞), and a zero end represents
// an unbounded upper endpoint (+∞). The zero value represents (-∞, +∞).
// Interval values are comparable and safe for concurrent read access.
type Interval struct {
	start time.Time
	end   time.Time
}

// New validates and constructs a half-open UTC [Interval] [start, end).
//
// Non-zero endpoints are normalized via [NormalizeTimestamp]. Zero endpoints
// represent unbounded ends unless Bounded is true. Inverted bounds (start > end)
// and, when NonEmpty is true, empty bounded intervals (start == end) fail with
// [ErrInvalidInterval].
func (v IntervalValidator) New(start, end time.Time) (Interval, error) {
	normStart := NormalizeTimestamp(start)
	normEnd := NormalizeTimestamp(end)

	if v.Bounded && (normStart.IsZero() || normEnd.IsZero()) {
		return Interval{}, newError(ReasonInvalidInterval, ErrInvalidInterval, "Interval must have non-zero start and end times.", nil)
	}
	if !normStart.IsZero() && !normEnd.IsZero() {
		if normStart.After(normEnd) {
			return Interval{}, newError(ReasonInvalidInterval, ErrInvalidInterval, "Interval start time must not be after end time.", nil)
		}
		if v.NonEmpty && normStart.Equal(normEnd) {
			return Interval{}, newError(ReasonInvalidInterval, ErrInvalidInterval, "Interval must not be empty.", nil)
		}
	}

	return Interval{
		start: normStart,
		end:   normEnd,
	}, nil
}

// MustNew calls [IntervalValidator.New] and panics if validation fails.
func (v IntervalValidator) MustNew(start, end time.Time) Interval {
	iv, err := v.New(start, end)
	if err != nil {
		panic(err)
	}
	return iv
}

// NewInterval validates and constructs a half-open UTC [Interval] [start, end)
// using the default [IntervalValidator].
func NewInterval(start, end time.Time) (Interval, error) {
	return (IntervalValidator{}).New(start, end)
}

// MustNewInterval calls [NewInterval] and panics if validation fails.
func MustNewInterval(start, end time.Time) Interval {
	return (IntervalValidator{}).MustNew(start, end)
}

// Start returns the inclusive UTC start time, or the zero [time.Time] if unbounded below.
func (iv Interval) Start() time.Time {
	return iv.start
}

// End returns the exclusive UTC end time, or the zero [time.Time] if unbounded above.
func (iv Interval) End() time.Time {
	return iv.end
}

// IsZero reports whether both start and end are zero (completely unbounded).
func (iv Interval) IsZero() bool {
	return iv.start.IsZero() && iv.end.IsZero()
}

// IsBounded reports whether both start and end are non-zero.
func (iv Interval) IsBounded() bool {
	return !iv.start.IsZero() && !iv.end.IsZero()
}

// IsEmpty reports whether iv is bounded and contains no instants (start >= end).
func (iv Interval) IsEmpty() bool {
	return iv.IsBounded() && !iv.start.Before(iv.end)
}

// Duration returns the elapsed duration between start and end and true if iv is bounded
// with start <= end, or (0, false) otherwise.
func (iv Interval) Duration() (time.Duration, bool) {
	if !iv.IsBounded() || iv.start.After(iv.end) {
		return 0, false
	}
	return iv.end.Sub(iv.start), true
}

// Contains reports whether non-zero timestamp t lies within [start, end).
// It returns false for the zero [time.Time] or an empty interval.
func (iv Interval) Contains(t time.Time) bool {
	if t.IsZero() || iv.IsEmpty() {
		return false
	}
	if !iv.start.IsZero() && t.Before(iv.start) {
		return false
	}
	if !iv.end.IsZero() && !t.Before(iv.end) {
		return false
	}
	return true
}

// Overlaps reports whether iv and other share at least one instant.
// Abutting half-open intervals such as [t1, t2) and [t2, t3) do not overlap.
func (iv Interval) Overlaps(other Interval) bool {
	if iv.IsEmpty() || other.IsEmpty() {
		return false
	}
	startBeforeOtherEnd := iv.start.IsZero() || other.end.IsZero() || iv.start.Before(other.end)
	otherStartBeforeEnd := other.start.IsZero() || iv.end.IsZero() || other.start.Before(iv.end)
	return startBeforeOtherEnd && otherStartBeforeEnd
}
