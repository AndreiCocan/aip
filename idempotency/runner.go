package idempotency

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/AndreiCocan/aip/aipstatus"
)

// Key carries the caller-facing request identity passed to [Runner.Execute] and
// [Run]: raw request ID, optional operation scope, and optional payload
// fingerprint digest.
type Key struct {
	ID          string
	Scope       string
	Fingerprint []byte
}

// Codec encodes and decodes typed response values stored by [Run].
// Implementations must be safe for concurrent use when shared across a [Runner].
type Codec interface {
	Marshal(v any) ([]byte, error)
	Unmarshal(data []byte, dst any) error
}

type jsonCodec struct{}

func (jsonCodec) Marshal(v any) ([]byte, error) {
	return json.Marshal(v)
}

func (jsonCodec) Unmarshal(data []byte, dst any) error {
	return json.Unmarshal(data, dst)
}

// RunnerConfig configures [NewRunner] and [MustNewRunner].
// A nil config or zero value uses [DefaultTTL], [DefaultLeaseTTL], [time.Now],
// standard JSON encoding, optional request IDs, immediate rejection of
// concurrent in-flight duplicates, and no failure persistence.
type RunnerConfig struct {
	// TTL overrides [DefaultTTL] when positive. Negative values fail with [ErrInvalidOption].
	TTL time.Duration
	// LeaseTTL overrides [DefaultLeaseTTL] when positive. Negative values fail with [ErrInvalidOption].
	LeaseTTL time.Duration
	// Clock overrides [time.Now] when non-nil.
	Clock func() time.Time
	// WaitForInFlight sets the polling interval while a matching request is in flight.
	// Zero disables polling and rejects duplicates immediately with [ErrRequestInFlight];
	// negative values fail with [ErrInvalidOption].
	WaitForInFlight time.Duration
	// PersistFailure selects which execution errors are persisted and replayed.
	// When nil, errors release the lease without persisting.
	PersistFailure func(error) bool
	// Codec overrides the default JSON [Codec] used by [Run] when non-nil.
	Codec Codec
	// Required rejects empty request IDs with [ErrMissingRequestID].
	Required bool
}

// RunOptions configures a single [Runner.Execute] or [Run] invocation.
// A nil pointer or zero value uses no replay resolver and inherits [Runner]
// settings for Required.
type RunOptions struct {
	// ReplayResolver transforms or refreshes cached response bytes on [StateCompleted] replays when non-nil.
	ReplayResolver func(ctx context.Context, cached []byte) ([]byte, error)
	// Required rejects empty request IDs with [ErrMissingRequestID] for this call.
	Required bool
}

// Runner coordinates lease-fenced idempotent execution and replay on top of a [Store].
// Runner values are immutable after construction and safe for concurrent use.
type Runner struct {
	store          Store
	ttl            time.Duration
	leaseTTL       time.Duration
	clock          func() time.Time
	waitInterval   time.Duration
	persistFailure func(error) bool
	codec          Codec
	required       bool
}

// NewRunner constructs a [*Runner] backed by store and configured by cfg.
// A nil cfg uses default settings. A nil store or invalid [RunnerConfig] fails
// with a plain error wrapping [ErrInvalidOption].
func NewRunner(store Store, cfg *RunnerConfig) (*Runner, error) {
	if store == nil {
		return nil, fmt.Errorf("%w: store must not be nil", ErrInvalidOption)
	}

	r := &Runner{
		store:    store,
		ttl:      DefaultTTL,
		leaseTTL: DefaultLeaseTTL,
		clock:    time.Now,
		codec:    jsonCodec{},
	}

	if cfg == nil {
		return r, nil
	}

	if cfg.TTL < 0 {
		return nil, fmt.Errorf("%w: TTL must not be negative", ErrInvalidOption)
	}
	if cfg.TTL > 0 {
		r.ttl = cfg.TTL
	}
	if cfg.LeaseTTL < 0 {
		return nil, fmt.Errorf("%w: lease TTL must not be negative", ErrInvalidOption)
	}
	if cfg.LeaseTTL > 0 {
		r.leaseTTL = cfg.LeaseTTL
	}
	if cfg.Clock != nil {
		r.clock = cfg.Clock
	}
	if cfg.WaitForInFlight < 0 {
		return nil, fmt.Errorf("%w: wait poll interval must not be negative", ErrInvalidOption)
	}
	if cfg.WaitForInFlight > 0 {
		r.waitInterval = cfg.WaitForInFlight
	}
	if cfg.PersistFailure != nil {
		r.persistFailure = cfg.PersistFailure
	}
	if cfg.Codec != nil {
		r.codec = cfg.Codec
	}
	r.required = cfg.Required

	return r, nil
}

// MustNewRunner calls [NewRunner] and panics if configuration fails.
func MustNewRunner(store Store, cfg *RunnerConfig) *Runner {
	r, err := NewRunner(store, cfg)
	if err != nil {
		panic(err)
	}
	return r
}

// Execute runs fn idempotently for key, returning the response bytes, whether
// the outcome was replayed from a previous execution, and any error.
//
// Execute validates r, ctx, fn, and key.Scope, then parses key.ID with default
// UUIDv4 rules (even when [IsValidateOnly] is true). When Required is enabled
// on the runner or opts and key.ID is empty, Execute fails with
// [ErrMissingRequestID]. When [IsValidateOnly] is true or key.ID is empty and
// not required, Execute bypasses the [Store] and runs fn directly with
// replayed=false.
//
// For fresh claims, Execute persists successful responses and errors accepted
// by [RunnerConfig.PersistFailure] via [Store.Complete] using
// [context.WithoutCancel], returning (nil, false, completeErr) if completion
// fails (for example, with [ErrLeaseLost]). Non-persisted errors and panics
// release the lease via [context.WithoutCancel] (and panics are re-raised).
// Duplicate requests verify any configured fingerprint across in-flight,
// completed, and failed records before replaying or rejecting/polling in-flight
// executions.
func (r *Runner) Execute(
	ctx context.Context,
	key Key,
	fn func(context.Context) ([]byte, error),
	opts *RunOptions,
) ([]byte, bool, error) {
	if ctx == nil {
		return nil, false, fmt.Errorf("%w: context must not be nil", ErrInvalidOption)
	}
	if fn == nil {
		return nil, false, fmt.Errorf("%w: execution function must not be nil", ErrInvalidOption)
	}
	reqID, resolver, err := prepareRunCall(r, key, opts)
	if err != nil {
		return nil, false, err
	}

	if IsValidateOnly(ctx) || reqID.IsZero() {
		resp, execErr := fn(ctx)
		return resp, false, execErr
	}

	recKey := RecordKey{
		Scope:     key.Scope,
		RequestID: reqID,
	}

	for {
		now := r.clock().UTC()
		claim, err := r.store.Claim(ctx, ClaimRequest{
			Key:            recKey,
			Fingerprint:    key.Fingerprint,
			Now:            now,
			LeaseExpiresAt: now.Add(r.leaseTTL),
		})
		if err != nil {
			return nil, false, err
		}
		if claim.Acquired {
			return r.executeClaimed(ctx, recKey, claim.Token, fn)
		}

		resp, replayed, retry, err := r.handleExistingRecord(ctx, claim.Record, key.Fingerprint, resolver)
		if !retry {
			return resp, replayed, err
		}
	}
}

// Run executes fn idempotently for key using r's [Store] and [Codec], returning
// the typed result, whether it was replayed from a previous execution, and any
// error.
//
// Run validates r, ctx, fn, and key.Scope, then parses key.ID with default
// UUIDv4 rules even when [IsValidateOnly] is true. When key.ID is empty (and
// not required) or [IsValidateOnly] is true, Run invokes fn directly without
// touching the [Store] or [Codec].
//
// On fresh claims, fn's result is marshaled with r's [Codec] before
// [Store.Complete]. Marshal failures release the lease without persisting and
// return an error wrapping [ErrCodec]. On replays, optional
// [RunOptions.ReplayResolver] runs before unmarshaling into T (unmarshal errors
// wrap [ErrCodec]); persisted failures replay the reconstructed
// [*aipstatus.Error].
func Run[T any](
	ctx context.Context,
	r *Runner,
	key Key,
	fn func(context.Context) (T, error),
	opts *RunOptions,
) (T, bool, error) {
	var zero T
	if ctx == nil {
		return zero, false, fmt.Errorf("%w: context must not be nil", ErrInvalidOption)
	}
	if fn == nil {
		return zero, false, fmt.Errorf("%w: execution function must not be nil", ErrInvalidOption)
	}
	reqID, resolver, err := prepareRunCall(r, key, opts)
	if err != nil {
		return zero, false, err
	}

	if IsValidateOnly(ctx) || reqID.IsZero() {
		val, execErr := fn(ctx)
		return val, false, execErr
	}

	recKey := RecordKey{
		Scope:     key.Scope,
		RequestID: reqID,
	}

	for {
		now := r.clock().UTC()
		claim, err := r.store.Claim(ctx, ClaimRequest{
			Key:            recKey,
			Fingerprint:    key.Fingerprint,
			Now:            now,
			LeaseExpiresAt: now.Add(r.leaseTTL),
		})
		if err != nil {
			return zero, false, err
		}
		if claim.Acquired {
			return runClaimed(ctx, r, recKey, claim.Token, fn)
		}

		resp, replayed, retry, err := r.handleExistingRecord(ctx, claim.Record, key.Fingerprint, resolver)
		if retry {
			continue
		}
		if err != nil {
			return zero, replayed, err
		}
		var val T
		if unmarshalErr := r.effectiveCodec().Unmarshal(resp, &val); unmarshalErr != nil {
			return zero, false, fmt.Errorf("%w: unmarshal response: %w", ErrCodec, unmarshalErr)
		}
		return val, true, nil
	}
}

func prepareRunCall(
	r *Runner,
	key Key,
	opts *RunOptions,
) (RequestID, func(context.Context, []byte) ([]byte, error), error) {
	if r == nil || r.store == nil {
		return RequestID{}, nil, fmt.Errorf("%w: nil or uninitialized runner", ErrInvalidOption)
	}
	if !utf8.ValidString(key.Scope) {
		return RequestID{}, nil, fmt.Errorf("%w: scope must be valid UTF-8", ErrInvalidOption)
	}

	required := r.required
	var resolver func(context.Context, []byte) ([]byte, error)
	if opts != nil {
		required = required || opts.Required
		resolver = opts.ReplayResolver
	}

	reqID, err := (RequestIDParser{Required: required}).Parse(key.ID)
	if err != nil {
		return RequestID{}, nil, err
	}
	return reqID, resolver, nil
}

func runClaimed[T any](
	ctx context.Context,
	r *Runner,
	key RecordKey,
	token string,
	fn func(context.Context) (T, error),
) (T, bool, error) {
	var zero T
	completed := false
	defer func() {
		if !completed {
			_ = r.store.Release(context.WithoutCancel(ctx), key, token)
		}
	}()

	val, fnErr := fn(ctx)
	if fnErr != nil {
		if r.persistFailure != nil && r.persistFailure(fnErr) {
			stored := toStoredError(fnErr)
			expiresAt := r.clock().UTC().Add(r.ttl)
			completed = true
			if completeErr := r.store.Complete(
				context.WithoutCancel(ctx),
				key,
				token,
				Outcome{Failure: stored},
				expiresAt,
			); completeErr != nil {
				return zero, false, completeErr
			}
			return zero, false, fnErr
		}
		completed = true
		_ = r.store.Release(context.WithoutCancel(ctx), key, token)
		return zero, false, fnErr
	}

	data, marshalErr := r.effectiveCodec().Marshal(val)
	if marshalErr != nil {
		completed = true
		_ = r.store.Release(context.WithoutCancel(ctx), key, token)
		return zero, false, fmt.Errorf("%w: marshal response: %w", ErrCodec, marshalErr)
	}

	expiresAt := r.clock().UTC().Add(r.ttl)
	completed = true
	if completeErr := r.store.Complete(
		context.WithoutCancel(ctx),
		key,
		token,
		Outcome{Response: slices.Clone(data)},
		expiresAt,
	); completeErr != nil {
		return zero, false, completeErr
	}
	return val, false, nil
}

func (r *Runner) effectiveCodec() Codec {
	if r.codec != nil {
		return r.codec
	}
	return jsonCodec{}
}

func (r *Runner) handleExistingRecord(
	ctx context.Context,
	rec Record,
	fingerprint []byte,
	replayResolver func(context.Context, []byte) ([]byte, error),
) ([]byte, bool, bool, error) {
	if !fingerprintsMatch(fingerprint, rec.Fingerprint) {
		return nil, false, false, newError(
			ReasonFingerprintMismatch,
			ErrFingerprintMismatch,
			"Request payload does not match the original request for this request ID.",
		)
	}

	switch rec.State {
	case StateCompleted:
		resp := slices.Clone(rec.Outcome.Response)
		if replayResolver != nil {
			resolved, resolveErr := replayResolver(ctx, resp)
			if resolveErr != nil {
				return nil, false, false, resolveErr
			}
			return resolved, true, false, nil
		}
		return resp, true, false, nil

	case StateFailed:
		return nil, true, false, reconstructStoredError(rec.Outcome.Failure)

	case StateInFlight:
		if r.waitInterval <= 0 {
			return nil, false, false, newCodeError(
				aipstatus.CodeAborted,
				ReasonRequestInFlight,
				ErrRequestInFlight,
				"A request with this request ID is already in flight.",
			)
		}
		if err := waitPoll(ctx, r.waitInterval); err != nil {
			return nil, false, false, err
		}
		return nil, false, true, nil

	default:
		return nil, false, false, fmt.Errorf("idempotency: store returned invalid state %s", rec.State)
	}
}

func (r *Runner) executeClaimed(
	ctx context.Context,
	key RecordKey,
	token string,
	fn func(context.Context) ([]byte, error),
) ([]byte, bool, error) {
	completed := false
	defer func() {
		if !completed {
			_ = r.store.Release(context.WithoutCancel(ctx), key, token)
		}
	}()

	resp, fnErr := fn(ctx)
	if fnErr != nil {
		if r.persistFailure != nil && r.persistFailure(fnErr) {
			stored := toStoredError(fnErr)
			expiresAt := r.clock().UTC().Add(r.ttl)
			completed = true
			if completeErr := r.store.Complete(
				context.WithoutCancel(ctx),
				key,
				token,
				Outcome{Failure: stored},
				expiresAt,
			); completeErr != nil {
				return nil, false, completeErr
			}
			return nil, false, fnErr
		}
		completed = true
		_ = r.store.Release(context.WithoutCancel(ctx), key, token)
		return nil, false, fnErr
	}

	expiresAt := r.clock().UTC().Add(r.ttl)
	completed = true
	if completeErr := r.store.Complete(
		context.WithoutCancel(ctx),
		key,
		token,
		Outcome{Response: slices.Clone(resp)},
		expiresAt,
	); completeErr != nil {
		return nil, false, completeErr
	}
	return resp, false, nil
}

func waitPoll(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func fingerprintsMatch(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	return subtle.ConstantTimeCompare(a, b) == 1
}

func toStoredError(err error) *StoredError {
	if statusErr, ok := aipstatus.FromError(err); ok {
		return &StoredError{
			Code:    statusErr.Code(),
			Message: statusErr.Message(),
			Info:    statusErr.ErrorInfo(),
		}
	}
	msg := err.Error()
	if !utf8.ValidString(msg) {
		msg = "Request failed."
	}
	return &StoredError{
		Code:    aipstatus.CodeUnknown,
		Message: msg,
		Info: aipstatus.ErrorInfo{
			Reason: "UNKNOWN_ERROR",
			Domain: DefaultErrorDomain,
		},
	}
}

func reconstructStoredError(se *StoredError) error {
	if se == nil {
		return aipstatus.MustNew(
			aipstatus.CodeInternal,
			"Stored failure payload is missing.",
			aipstatus.ErrorInfo{
				Reason: "STORED_FAILURE_MISSING",
				Domain: DefaultErrorDomain,
			},
		)
	}
	reconstructed, err := aipstatus.New(se.Code, se.Message, se.Info, &aipstatus.Options{AllowEmptyMessage: true})
	if err != nil {
		return fmt.Errorf("idempotency: reconstruct stored failure: %w", err)
	}
	return reconstructed
}
