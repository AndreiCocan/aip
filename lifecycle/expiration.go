package lifecycle

import (
	"fmt"
	"math"
	"time"

	"github.com/AndreiCocan/aip/values"
)

const maxTTLSeconds = math.MaxInt64 / int64(time.Second)

// ExpirationInput carries the mutually exclusive expiration input fields of a request:
// either an absolute ExpireTime or a relative TTL duration pointer.
// A non-nil TTL distinguishes an explicit zero TTL (new(time.Duration(0))) from an omitted TTL.
type ExpirationInput struct {
	// ExpireTime is an optional absolute expiration timestamp.
	ExpireTime time.Time
	// TTL is an optional relative time-to-live duration (input-only).
	TTL *time.Duration
}

// Expiration is the resolved output representation of a resource's expiration.
// Only ExpireTime is exposed on output; relative TTL values are always resolved to
// an absolute UTC ExpireTime. The zero value represents no expiration.
type Expiration struct {
	// ExpireTime is the resolved UTC expiration timestamp, or zero when the resource does not expire.
	ExpireTime time.Time
}

// IsSet reports whether e carries a non-zero expiration timestamp.
func (e Expiration) IsSet() bool {
	return !e.ExpireTime.IsZero()
}

// IsExpired reports whether e is set and now is at or after e.ExpireTime.
// Resources never expire before ExpireTime.
func (e Expiration) IsExpired(now time.Time) bool {
	return IsExpired(now, e.ExpireTime)
}

// RemainingTTL returns the positive duration remaining from now until e.ExpireTime,
// or 0 if e is unset or already expired at now.
func (e Expiration) RemainingTTL(now time.Time) time.Duration {
	return RemainingTTL(now, e.ExpireTime)
}

// IsExpired reports whether expireTime is non-zero and now is at or after expireTime.
// It always returns false when expireTime is zero or when now is strictly before expireTime.
func IsExpired(now, expireTime time.Time) bool {
	return !expireTime.IsZero() && !now.Before(expireTime)
}

// RemainingTTL returns the duration remaining from now until expireTime, or 0 if
// expireTime is zero or now is at or after expireTime.
func RemainingTTL(now, expireTime time.Time) time.Duration {
	if expireTime.IsZero() || !expireTime.After(now) {
		return 0
	}
	return expireTime.Sub(now)
}

// ExpirationPolicy validates and resolves resource expiration inputs and TTL seconds.
// The zero value accepts optional future ExpireTime or positive TTL values with no
// bounds and is safe for concurrent use.
type ExpirationPolicy struct {
	// DefaultTTL sets a fallback TTL when neither ExpireTime nor TTL is provided.
	// Mutually exclusive with RequireExpiration; negative values or values outside MinTTL..MaxTTL fail with [ErrInvalidOption].
	DefaultTTL time.Duration
	// RequireExpiration rejects requests that provide neither ExpireTime nor TTL with [ErrExpirationRequired].
	RequireExpiration bool
	// MinTTL sets an inclusive minimum duration for TTL and ExpireTime offsets when positive.
	// Mutually exclusive with AllowPastExpireTime.
	MinTTL time.Duration
	// MaxTTL sets an inclusive maximum duration for TTL and ExpireTime offsets when positive.
	MaxTTL time.Duration
	// AllowZeroTTL permits an explicit zero TTL and an ExpireTime equal to now.
	AllowZeroTTL bool
	// AllowPastExpireTime permits an explicit ExpireTime before now.
	AllowPastExpireTime bool
}

func (p ExpirationPolicy) validateTTLPolicy() error {
	if p.MinTTL < 0 {
		return fmt.Errorf("%w: minimum TTL must not be negative", ErrInvalidOption)
	}
	if p.MaxTTL < 0 {
		return fmt.Errorf("%w: maximum TTL must not be negative", ErrInvalidOption)
	}
	if p.MinTTL > 0 && p.MaxTTL > 0 && p.MinTTL > p.MaxTTL {
		return fmt.Errorf("%w: minimum TTL must not exceed maximum TTL", ErrInvalidOption)
	}
	return nil
}

func (p ExpirationPolicy) validate() error {
	if p.DefaultTTL < 0 {
		return fmt.Errorf("%w: default TTL must not be negative", ErrInvalidOption)
	}
	if err := p.validateTTLPolicy(); err != nil {
		return err
	}
	if p.DefaultTTL > 0 && p.RequireExpiration {
		return fmt.Errorf("%w: DefaultTTL and RequireExpiration are mutually exclusive", ErrInvalidOption)
	}
	if p.AllowPastExpireTime && p.MinTTL > 0 {
		return fmt.Errorf("%w: AllowPastExpireTime and MinTTL are mutually exclusive", ErrInvalidOption)
	}
	if p.DefaultTTL > 0 {
		if p.MinTTL > 0 && p.DefaultTTL < p.MinTTL {
			return fmt.Errorf("%w: default TTL must not be less than minimum TTL", ErrInvalidOption)
		}
		if p.MaxTTL > 0 && p.DefaultTTL > p.MaxTTL {
			return fmt.Errorf("%w: default TTL must not exceed maximum TTL", ErrInvalidOption)
		}
	}
	return nil
}

// ResolveExpiration validates in against now using the default [ExpirationPolicy]
// and resolves it into an output [Expiration] containing only a UTC-normalized ExpireTime.
func ResolveExpiration(now time.Time, in ExpirationInput) (Expiration, error) {
	return (ExpirationPolicy{}).Resolve(now, in)
}

// Resolve validates in against now and resolves it into an output [Expiration]
// containing only a UTC-normalized ExpireTime.
//
// Providing both ExpireTime and TTL fails with [aipstatus.CodeInvalidArgument] wrapping
// [ErrExpirationConflict]. Relative TTL inputs are validated against bounds and added to now;
// absolute ExpireTime inputs are validated against now and any configured MinTTL or MaxTTL
// bounds. When neither input is set, DefaultTTL is applied if positive, RequireExpiration
// fails with [ErrExpirationRequired], and otherwise the zero [Expiration] is returned.
// Invalid or conflicting policy fields return [ErrInvalidOption].
func (p ExpirationPolicy) Resolve(now time.Time, in ExpirationInput) (Expiration, error) {
	if err := p.validate(); err != nil {
		return Expiration{}, err
	}

	if err := validateTimestamp(now); err != nil {
		return Expiration{}, err
	}
	nowUTC := values.NormalizeTimestamp(now)

	hasExpireTime := !in.ExpireTime.IsZero()
	hasTTL := in.TTL != nil

	if hasExpireTime && hasTTL {
		return Expiration{}, invalidArgError(
			ReasonExpirationConflict,
			ErrExpirationConflict,
			"Cannot specify both expire_time and ttl.",
			nil,
		)
	}

	if hasTTL {
		if err := p.validateTTLDuration(*in.TTL); err != nil {
			return Expiration{}, err
		}
		return resolveOffsetExpiration(nowUTC, *in.TTL, "Computed expire_time exceeds valid timestamp range.")
	}

	if hasExpireTime {
		return p.resolveExpireTime(nowUTC, in.ExpireTime)
	}

	if p.DefaultTTL > 0 {
		return resolveOffsetExpiration(nowUTC, p.DefaultTTL, "Computed default expire_time exceeds valid timestamp range.")
	}

	if p.RequireExpiration {
		return Expiration{}, invalidArgError(
			ReasonExpirationRequired,
			ErrExpirationRequired,
			"Expiration time or TTL is required.",
			nil,
		)
	}

	return Expiration{}, nil
}

func resolveOffsetExpiration(nowUTC time.Time, d time.Duration, overflowMsg string) (Expiration, error) {
	expireTime := values.NormalizeTimestamp(nowUTC.Add(d))
	if expireTime.Before(nowUTC) || !isValidRFC3339Year(expireTime) {
		return Expiration{}, invalidArgError(
			ReasonInvalidExpireTime,
			ErrInvalidExpireTime,
			overflowMsg,
			nil,
		)
	}
	return Expiration{ExpireTime: expireTime}, nil
}

func (p ExpirationPolicy) resolveExpireTime(nowUTC, rawExpireTime time.Time) (Expiration, error) {
	if !isValidRFC3339Year(rawExpireTime) {
		return Expiration{}, invalidArgError(
			ReasonInvalidExpireTime,
			ErrInvalidExpireTime,
			"Expiration time year must be between 0001 and 9999.",
			nil,
		)
	}
	expireTime := values.NormalizeTimestamp(rawExpireTime)
	if !p.AllowPastExpireTime {
		if expireTime.Before(nowUTC) {
			return Expiration{}, invalidArgError(
				ReasonInvalidExpireTime,
				ErrInvalidExpireTime,
				"Expiration time must not be in the past.",
				nil,
			)
		}
		if expireTime.Equal(nowUTC) && !p.AllowZeroTTL {
			return Expiration{}, invalidArgError(
				ReasonInvalidExpireTime,
				ErrInvalidExpireTime,
				"Expiration time must be in the future.",
				nil,
			)
		}
	}
	if p.MinTTL > 0 {
		minTime := nowUTC.Add(p.MinTTL)
		if minTime.Before(nowUTC) || expireTime.Before(minTime) {
			return Expiration{}, invalidArgError(
				ReasonInvalidExpireTime,
				ErrInvalidExpireTime,
				"Expiration time is sooner than the configured minimum TTL.",
				nil,
			)
		}
	}
	if p.MaxTTL > 0 {
		maxTime := nowUTC.Add(p.MaxTTL)
		if !maxTime.Before(nowUTC) && expireTime.After(maxTime) {
			return Expiration{}, invalidArgError(
				ReasonInvalidExpireTime,
				ErrInvalidExpireTime,
				"Expiration time exceeds the configured maximum TTL.",
				nil,
			)
		}
	}
	return Expiration{ExpireTime: expireTime}, nil
}

func (p ExpirationPolicy) validateTTLDuration(d time.Duration) error {
	if d < 0 {
		return invalidArgError(ReasonInvalidTTL, ErrInvalidTTL, "TTL must not be negative.", nil)
	}
	if d == 0 && !p.AllowZeroTTL {
		return invalidArgError(ReasonInvalidTTL, ErrInvalidTTL, "TTL must be positive.", nil)
	}
	if p.MinTTL > 0 && d < p.MinTTL {
		return invalidArgError(ReasonInvalidTTL, ErrInvalidTTL, "TTL is shorter than the configured minimum.", nil)
	}
	if p.MaxTTL > 0 && d > p.MaxTTL {
		return invalidArgError(ReasonInvalidTTL, ErrInvalidTTL, "TTL exceeds the configured maximum.", nil)
	}
	return nil
}

// FromTTLSeconds safely converts an integer second count into an [ExpirationInput]
// using the default [ExpirationPolicy] (strictly positive TTL seconds, no bounds).
func FromTTLSeconds(seconds int64) (ExpirationInput, error) {
	return (ExpirationPolicy{}).FromTTLSeconds(seconds)
}

// FromTTLSeconds safely converts an integer second count into an [ExpirationInput]
// with a non-nil TTL pointer, rejecting negative values, values that would overflow
// [time.Duration], zero without [ExpirationPolicy.AllowZeroTTL], and values outside
// configured MinTTL/MaxTTL bounds with [aipstatus.CodeInvalidArgument] wrapping
// [ErrInvalidTTL]. Invalid policy fields return [ErrInvalidOption].
func (p ExpirationPolicy) FromTTLSeconds(seconds int64) (ExpirationInput, error) {
	if err := p.validateTTLPolicy(); err != nil {
		return ExpirationInput{}, err
	}
	if seconds < 0 {
		return ExpirationInput{}, invalidArgError(ReasonInvalidTTL, ErrInvalidTTL, "TTL seconds must not be negative.", nil)
	}
	if seconds > maxTTLSeconds {
		return ExpirationInput{}, invalidArgError(ReasonInvalidTTL, ErrInvalidTTL, "TTL seconds exceeds maximum representable duration.", nil)
	}
	d := time.Duration(seconds) * time.Second
	if err := p.validateTTLDuration(d); err != nil {
		return ExpirationInput{}, err
	}
	return ExpirationInput{TTL: &d}, nil
}
