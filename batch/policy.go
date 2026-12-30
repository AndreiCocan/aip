// Package batch provides transport- and storage-agnostic validation, execution,
// result ordering, hoisted-field reconciliation, and partial-failure tracking
// for atomic and long-running batch operations.
//
// Configure batch validation rules once with [NewPolicy] or [MustNewPolicy].
// A [*Policy] is immutable after construction and safe for concurrent use by
// multiple goroutines; a nil [*Policy] uses package defaults.
//
// Configuration and programming errors return plain errors wrapping
// [ErrInvalidOption], [ErrForbiddenHoistField], [ErrInvalidIndex],
// [ErrIncompleteBatch], [ErrResultCountMismatch], or [ErrTransientPartialError].
// Runtime request validation and missing-resource failures return structured
// [*aipstatus.Error] values whose cause matches the exported Err* sentinels via
// [errors.Is].
package batch

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AndreiCocan/aip/aipstatus"
	"github.com/AndreiCocan/aip/fields"
	"github.com/AndreiCocan/aip/resourcename"
)

const (
	// DefaultErrorDomain is the default [aipstatus.ErrorInfo] domain attached to structured errors.
	DefaultErrorDomain = "github.com/AndreiCocan/aip/batch"
	// DefaultMaxBatchSize is the default maximum item count allowed per batch request (1000).
	DefaultMaxBatchSize = 1000

	// ReasonEmptyBatch is the [aipstatus.ErrorInfo] reason used when a batch request has zero items and empty batches are disallowed.
	ReasonEmptyBatch = "BATCH_EMPTY"
	// ReasonBatchTooLarge is the [aipstatus.ErrorInfo] reason used when a batch request exceeds the configured maximum item count.
	ReasonBatchTooLarge = "BATCH_TOO_LARGE"
	// ReasonMissingParent is the [aipstatus.ErrorInfo] reason used when a required batch or child parent is empty.
	ReasonMissingParent = "BATCH_MISSING_PARENT"
	// ReasonUnexpectedParent is the [aipstatus.ErrorInfo] reason used when a non-empty parent is supplied for a top-level resource.
	ReasonUnexpectedParent = "BATCH_UNEXPECTED_PARENT"
	// ReasonParentMismatch is the [aipstatus.ErrorInfo] reason used when a child parent does not match the batch parent.
	ReasonParentMismatch = "BATCH_PARENT_MISMATCH"
	// ReasonWildcardParentNotAllowed is the [aipstatus.ErrorInfo] reason used when a wildcard parent segment is rejected.
	ReasonWildcardParentNotAllowed = "BATCH_WILDCARD_PARENT_NOT_ALLOWED"
	// ReasonHoistedFieldMismatch is the [aipstatus.ErrorInfo] reason used when a child request field conflicts with a hoisted batch-level value.
	ReasonHoistedFieldMismatch = "BATCH_HOISTED_FIELD_MISMATCH"
	// ReasonDuplicateResourceID is the [aipstatus.ErrorInfo] reason used when two create items share the same parent and client-specified resource ID.
	ReasonDuplicateResourceID = "BATCH_DUPLICATE_RESOURCE_ID"
	// ReasonDuplicateTarget is the [aipstatus.ErrorInfo] reason used when two update or delete items target the same resource name.
	ReasonDuplicateTarget = "BATCH_DUPLICATE_TARGET"
	// ReasonFilterNotAllowed is the [aipstatus.ErrorInfo] reason used when a non-empty filter is supplied to batch delete.
	ReasonFilterNotAllowed = "BATCH_FILTER_NOT_ALLOWED"
	// ReasonMissingResourceName is the [aipstatus.ErrorInfo] reason used when an item resource name is empty.
	ReasonMissingResourceName = "BATCH_MISSING_RESOURCE_NAME"
	// ReasonInvalidETag is the [aipstatus.ErrorInfo] reason used when an item ETag is not valid UTF-8.
	ReasonInvalidETag = "BATCH_INVALID_ETAG"
	// ReasonResourceNotFound is the [aipstatus.ErrorInfo] reason used when a requested resource is missing from execution results.
	ReasonResourceNotFound = "BATCH_RESOURCE_NOT_FOUND"
	// ReasonAllRequestsFailed is the [aipstatus.ErrorInfo] reason used when every item in a partial-failure batch fails.
	ReasonAllRequestsFailed = "BATCH_ALL_REQUESTS_FAILED"
	// ReasonPartialSuccessNotSupported is the [aipstatus.ErrorInfo] reason used when partial success is disabled for a batch operation.
	ReasonPartialSuccessNotSupported = "BATCH_PARTIAL_SUCCESS_NOT_SUPPORTED"

	defaultNamesField      = "names"
	defaultRequestsField   = "requests"
	defaultResourceIDField = "resource_id"
)

var (
	// ErrInvalidOption reports invalid configuration, conflicting request fields, or nil arguments.
	ErrInvalidOption = errors.New("batch: invalid option")
	// ErrForbiddenHoistField reports that a field is unique per child request and cannot be hoisted to the batch level.
	ErrForbiddenHoistField = errors.New("batch: field cannot be hoisted")
	// ErrTransientPartialError reports an attempt to record a transient failure in a [PartialTracker].
	ErrTransientPartialError = errors.New("batch: transient error must not be recorded as partial failure")
	// ErrInvalidIndex reports a negative, out-of-range, or already-recorded request index.
	ErrInvalidIndex = errors.New("batch: request index out of range")
	// ErrIncompleteBatch reports calling [PartialTracker.Finish] before every item has been recorded.
	ErrIncompleteBatch = errors.New("batch: not all requests have been recorded")
	// ErrResultCountMismatch reports that a create callback returned a different number of resources than requested.
	ErrResultCountMismatch = errors.New("batch: result count does not match request count")

	// ErrEmptyBatch is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for empty batch requests.
	ErrEmptyBatch = errors.New("batch: batch request must not be empty")
	// ErrBatchTooLarge is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when batch size exceeds the configured maximum.
	ErrBatchTooLarge = errors.New("batch: batch request exceeds maximum size")
	// ErrMissingParent is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for missing required parents.
	ErrMissingParent = errors.New("batch: parent is required")
	// ErrUnexpectedParent is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when a top-level resource receives a parent.
	ErrUnexpectedParent = errors.New("batch: parent is not allowed for top-level resource")
	// ErrParentMismatch is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when a child parent disagrees with the batch parent.
	ErrParentMismatch = errors.New("batch: child parent does not match batch parent")
	// ErrWildcardParentNotAllowed is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for disallowed wildcard parents.
	ErrWildcardParentNotAllowed = errors.New("batch: wildcard parent is not allowed")
	// ErrHoistedFieldMismatch is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for conflicting hoisted and child field values.
	ErrHoistedFieldMismatch = errors.New("batch: child field value does not match batch-level hoisted value")
	// ErrDuplicateResourceID is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for duplicate create resource IDs under the same parent.
	ErrDuplicateResourceID = errors.New("batch: duplicate resource ID in batch")
	// ErrDuplicateTarget is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for duplicate update or delete target names.
	ErrDuplicateTarget = errors.New("batch: duplicate target resource in batch")
	// ErrFilterNotAllowed is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when a filter is passed to [Policy.RejectFilter].
	ErrFilterNotAllowed = errors.New("batch: filter-based batch delete is not allowed")
	// ErrMissingResourceName is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for empty item resource names.
	ErrMissingResourceName = errors.New("batch: resource name must not be empty")
	// ErrInvalidETag is the internal cause attached to [aipstatus.CodeInvalidArgument] errors for non-UTF-8 ETag values.
	ErrInvalidETag = errors.New("batch: etag must be valid UTF-8")
	// ErrResourceNotFound is the internal cause attached to [aipstatus.CodeNotFound] errors when a requested item is absent from results.
	ErrResourceNotFound = errors.New("batch: resource not found")
	// ErrAllRequestsFailed is the internal cause attached to [aipstatus.CodeAborted] errors when all items in a partial batch fail.
	ErrAllRequestsFailed = errors.New("batch: all requests in batch failed")
	// ErrPartialSuccessNotSupported is the internal cause attached to [aipstatus.CodeInvalidArgument] errors when partial success is disabled.
	ErrPartialSuccessNotSupported = errors.New("batch: partial success is not supported")
)

// PolicyConfig configures a [Policy] constructed by [NewPolicy] or [MustNewPolicy].
// A nil config or zero values select package defaults: [DefaultMaxBatchSize],
// empty batches rejected, wildcard parents rejected, duplicate update/delete
// targets rejected, and relative resource names only.
type PolicyConfig struct {
	// Pattern parses and validates child and parent resource names against a
	// single pattern. Cannot be combined with Descriptor.
	Pattern *resourcename.Pattern
	// Descriptor parses and validates child and parent resource names across
	// multi-pattern descriptors. Cannot be combined with Pattern.
	Descriptor *resourcename.Descriptor
	// IDValidator validates client-specified create resource IDs. When nil,
	// [resourcename.ValidateID] is used with default settings.
	IDValidator *resourcename.IDValidator
	// MaxBatchSize sets the maximum number of items per batch request.
	// Zero uses [DefaultMaxBatchSize]. Cannot be negative or combined with
	// DisableMaxBatchSize.
	MaxBatchSize int
	// DisableMaxBatchSize disables the maximum batch size limit when true.
	DisableMaxBatchSize bool
	// AllowEmpty permits batch requests containing zero items when true.
	AllowEmpty bool
	// AllowWildcardParent permits "-" wildcard segments in the batch parent
	// when true. Cannot be set for top-level resources.
	AllowWildcardParent bool
	// RequireParent requires a non-empty batch parent even when no Pattern or
	// Descriptor enforces one. Cannot be combined with ParentOptional or used
	// on a top-level resource.
	RequireParent bool
	// ParentOptional allows omitting the batch parent even when Pattern or
	// Descriptor patterns have parents. Cannot be combined with RequireParent.
	ParentOptional bool
	// AllowDuplicateTargets permits repeated target names within a single
	// batch update or batch delete request when true.
	AllowDuplicateTargets bool
	// AllowFullName permits full resource names ("//service/...") in addition
	// to relative resource names when true.
	AllowFullName bool
	// Service pins the service hostname required for full resource names.
	// Requires AllowFullName to be true.
	Service string
	// NamesField overrides the field path reported in [aipstatus.FieldViolation]
	// for name-list batch requests (default "names").
	NamesField string
	// RequestsField overrides the field path reported in [aipstatus.FieldViolation]
	// for child-request batch requests (default "requests").
	RequestsField string
	// ResourceIDField overrides the child field name reported in
	// [aipstatus.FieldViolation] for create resource IDs (default "resource_id").
	ResourceIDField string
}

func newFieldError(
	reason string,
	cause error,
	field string,
	message string,
	metadata map[string]string,
) *aipstatus.Error {
	return aipstatus.MustNew(
		aipstatus.CodeInvalidArgument,
		message,
		aipstatus.ErrorInfo{
			Reason:   reason,
			Domain:   DefaultErrorDomain,
			Metadata: metadata,
		},
	).WithCause(cause).WithDetails(aipstatus.BadRequest{
		FieldViolations: []aipstatus.FieldViolation{
			{
				Field:       field,
				Description: message,
				Reason:      reason,
			},
		},
	})
}

func newNotFoundError(resourceType, resourceName string) *aipstatus.Error {
	return aipstatus.MustNew(
		aipstatus.CodeNotFound,
		fmt.Sprintf("Resource %q was not found.", resourceName),
		aipstatus.ErrorInfo{
			Reason: ReasonResourceNotFound,
			Domain: DefaultErrorDomain,
			Metadata: map[string]string{
				"resource": resourceName,
			},
		},
	).WithCause(ErrResourceNotFound).WithDetails(aipstatus.ResourceInfo{
		ResourceType: resourceType,
		ResourceName: resourceName,
		Description:  "Requested resource was not found.",
	})
}

func derefBool(b *bool) bool {
	return b != nil && *b
}

// Policy defines validation, parent reconciliation, hoisted-field resolution,
// and result ordering rules for batch operations.
// Policy is immutable after construction and safe for concurrent use by
// multiple goroutines. A nil *Policy behaves identically to MustNewPolicy(nil).
type Policy struct {
	pattern               *resourcename.Pattern
	descriptor            *resourcename.Descriptor
	idValidator           *resourcename.IDValidator
	maxBatchSize          int
	unlimitedSize         bool
	allowEmpty            bool
	allowWildcardParent   bool
	requireParent         bool
	parentOptional        bool
	allowDuplicateTargets bool
	allowFullName         bool
	service               string
	namesField            string
	requestsField         string
	resourceIDField       string
	isTopLevel            bool
	allPatternsHaveParent bool
}

// NewPolicy constructs a [Policy] from an optional [PolicyConfig]. A nil cfg
// uses package defaults. Conflicting options, an uninitialized pattern or
// descriptor, or an invalid field or service returns an error wrapping
// [ErrInvalidOption].
func NewPolicy(cfg *PolicyConfig) (*Policy, error) {
	p := &Policy{}
	if cfg == nil {
		return p, nil
	}

	c := *cfg
	if err := p.applyResourceConfig(c); err != nil {
		return nil, err
	}
	if err := p.applySizeAndParentConfig(c); err != nil {
		return nil, err
	}
	if err := p.applyNamingConfig(c); err != nil {
		return nil, err
	}
	if err := p.finalizeParentRules(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Policy) applyResourceConfig(c PolicyConfig) error {
	if c.Pattern != nil && c.Descriptor != nil {
		return fmt.Errorf("%w: Pattern and Descriptor cannot be combined", ErrInvalidOption)
	}
	if c.Pattern != nil {
		if c.Pattern.String() == "" {
			return fmt.Errorf("%w: pattern must not be uninitialized", ErrInvalidOption)
		}
		p.pattern = c.Pattern
	}
	if c.Descriptor != nil {
		if c.Descriptor.NumPatterns() == 0 {
			return fmt.Errorf("%w: descriptor must not be uninitialized", ErrInvalidOption)
		}
		p.descriptor = c.Descriptor
	}
	p.idValidator = c.IDValidator
	return nil
}

func (p *Policy) applySizeAndParentConfig(c PolicyConfig) error {
	if c.MaxBatchSize < 0 {
		return fmt.Errorf("%w: max batch size must not be negative", ErrInvalidOption)
	}
	if c.MaxBatchSize > 0 && c.DisableMaxBatchSize {
		return fmt.Errorf("%w: MaxBatchSize and DisableMaxBatchSize cannot be combined", ErrInvalidOption)
	}
	if c.RequireParent && c.ParentOptional {
		return fmt.Errorf("%w: RequireParent and ParentOptional cannot be combined", ErrInvalidOption)
	}
	p.maxBatchSize = c.MaxBatchSize
	p.unlimitedSize = c.DisableMaxBatchSize
	p.allowEmpty = c.AllowEmpty
	p.allowWildcardParent = c.AllowWildcardParent
	p.requireParent = c.RequireParent
	p.parentOptional = c.ParentOptional
	p.allowDuplicateTargets = c.AllowDuplicateTargets
	return nil
}

func (p *Policy) applyNamingConfig(c PolicyConfig) error {
	p.allowFullName = c.AllowFullName
	if c.Service != "" {
		if !c.AllowFullName {
			return fmt.Errorf("%w: Service requires AllowFullName", ErrInvalidOption)
		}
		if err := validateServiceOption(c.Service); err != nil {
			return err
		}
		p.service = c.Service
	}
	if c.NamesField != "" {
		if err := validateFieldName(c.NamesField, "names"); err != nil {
			return err
		}
		p.namesField = c.NamesField
	}
	if c.RequestsField != "" {
		if err := validateFieldName(c.RequestsField, "requests"); err != nil {
			return err
		}
		p.requestsField = c.RequestsField
	}
	if c.ResourceIDField != "" {
		if err := validateFieldName(c.ResourceIDField, "resource_id"); err != nil {
			return err
		}
		p.resourceIDField = c.ResourceIDField
	}
	return nil
}

func (p *Policy) finalizeParentRules() error {
	if p.pattern != nil {
		p.isTopLevel = !p.pattern.HasParent()
		p.allPatternsHaveParent = p.pattern.HasParent()
	} else if p.descriptor != nil {
		p.isTopLevel = p.descriptor.NumParentPatterns() == 0
		allHaveParent := true
		for pat := range p.descriptor.Patterns() {
			if !pat.HasParent() {
				allHaveParent = false
				break
			}
		}
		p.allPatternsHaveParent = allHaveParent
	}

	if p.isTopLevel {
		if p.requireParent {
			return fmt.Errorf("%w: RequireParent cannot be used on a top-level resource", ErrInvalidOption)
		}
		if p.allowWildcardParent {
			return fmt.Errorf("%w: AllowWildcardParent cannot be used on a top-level resource", ErrInvalidOption)
		}
	}
	return nil
}

// MustNewPolicy is like [NewPolicy] but panics if configuration is invalid.
func MustNewPolicy(cfg *PolicyConfig) *Policy {
	p, err := NewPolicy(cfg)
	if err != nil {
		panic(err)
	}
	return p
}

func validateServiceOption(service string) error {
	if service == "" {
		return fmt.Errorf("%w: service name must not be empty", ErrInvalidOption)
	}
	if _, err := resourcename.JoinFullName(service, "collections/id"); err != nil {
		return fmt.Errorf("%w: invalid service name %q", ErrInvalidOption, service)
	}
	return nil
}

func validateFieldName(field, label string) error {
	if !utf8.ValidString(field) || strings.TrimSpace(field) == "" {
		return fmt.Errorf("%w: %s field name must be non-empty valid UTF-8", ErrInvalidOption, label)
	}
	return nil
}

// MaxBatchSize returns the effective maximum number of items allowed per batch,
// or 0 when the maximum batch size limit is disabled.
func (p *Policy) MaxBatchSize() int {
	if p == nil {
		return DefaultMaxBatchSize
	}
	if p.unlimitedSize {
		return 0
	}
	if p.maxBatchSize == 0 {
		return DefaultMaxBatchSize
	}
	return p.maxBatchSize
}

// AllowsEmpty reports whether empty batch requests are permitted.
func (p *Policy) AllowsEmpty() bool {
	return p != nil && p.allowEmpty
}

// AllowsWildcardParent reports whether wildcard parent segments ("-") are permitted.
func (p *Policy) AllowsWildcardParent() bool {
	return p != nil && p.allowWildcardParent
}

// RejectsDuplicateTargets reports whether duplicate target resource names are
// rejected in batch update and delete requests.
func (p *Policy) RejectsDuplicateTargets() bool {
	return p == nil || !p.allowDuplicateTargets
}

// Pattern returns the configured resource name pattern, or nil if unset.
func (p *Policy) Pattern() *resourcename.Pattern {
	if p == nil {
		return nil
	}
	return p.pattern
}

// Descriptor returns the configured resource descriptor, or nil if unset.
func (p *Policy) Descriptor() *resourcename.Descriptor {
	if p == nil {
		return nil
	}
	return p.descriptor
}

func (p *Policy) effectiveNamesField() string {
	if p == nil || p.namesField == "" {
		return defaultNamesField
	}
	return p.namesField
}

func (p *Policy) effectiveRequestsField() string {
	if p == nil || p.requestsField == "" {
		return defaultRequestsField
	}
	return p.requestsField
}

func (p *Policy) effectiveResourceIDField() string {
	if p == nil || p.resourceIDField == "" {
		return defaultResourceIDField
	}
	return p.resourceIDField
}

func (p *Policy) effectiveRequireParent() bool {
	if p == nil || p.isTopLevel {
		return false
	}
	if p.parentOptional {
		return false
	}
	if p.requireParent {
		return true
	}
	return p.allPatternsHaveParent
}

func (p *Policy) resourceTypeString() string {
	if p != nil && p.descriptor != nil {
		return p.descriptor.Type().String()
	}
	return ""
}

func (p *Policy) validateBatchSize(count int, field string) error {
	if count == 0 {
		if p.AllowsEmpty() {
			return nil
		}
		return newFieldError(
			ReasonEmptyBatch,
			ErrEmptyBatch,
			field,
			fmt.Sprintf("Field %q must contain at least one item.", field),
			nil,
		)
	}
	maxSize := p.MaxBatchSize()
	if maxSize > 0 && count > maxSize {
		return newFieldError(
			ReasonBatchTooLarge,
			ErrBatchTooLarge,
			field,
			fmt.Sprintf("Field %q contains %d items, exceeding maximum batch size of %d.", field, count, maxSize),
			map[string]string{
				"count": strconv.Itoa(count),
				"max":   strconv.Itoa(maxSize),
			},
		)
	}
	return nil
}

type parsedBatchParent struct {
	raw        string
	parsed     resourcename.Name
	isAny      bool
	isWildcard bool
}

func (p *Policy) validateBatchParent(raw string) (parsedBatchParent, error) {
	if raw == "" {
		if p.effectiveRequireParent() {
			return parsedBatchParent{}, newFieldError(
				ReasonMissingParent,
				ErrMissingParent,
				"parent",
				"Parent resource name is required.",
				nil,
			)
		}
		return parsedBatchParent{}, nil
	}

	if p != nil && p.isTopLevel {
		return parsedBatchParent{}, newFieldError(
			ReasonUnexpectedParent,
			ErrUnexpectedParent,
			"parent",
			"Parent must be empty for a top-level resource.",
			nil,
		)
	}

	if raw == resourcename.WildcardID {
		if !p.AllowsWildcardParent() {
			return parsedBatchParent{}, newFieldError(
				ReasonWildcardParentNotAllowed,
				ErrWildcardParentNotAllowed,
				"parent",
				"Wildcard parent '-' is not allowed.",
				nil,
			)
		}
		return parsedBatchParent{
			raw:        raw,
			isAny:      true,
			isWildcard: true,
		}, nil
	}

	if p != nil && (p.pattern != nil || p.descriptor != nil) {
		return p.parseStructuredBatchParent(raw)
	}
	return p.parsePatternlessBatchParent(raw)
}

func (p *Policy) parseStructuredBatchParent(raw string) (parsedBatchParent, error) {
	np := p.resourcenameParser(p.AllowsWildcardParent())
	var name resourcename.Name
	var err error
	if p.pattern != nil {
		name, err = np.Parse(p.pattern.Parent(), raw)
	} else {
		name, err = np.ParseParent(p.descriptor, raw)
	}
	if err != nil {
		return parsedBatchParent{}, p.remapWildcardError(p.wrapResourceNameErr(err, "parent"), "parent")
	}
	return parsedBatchParent{
		raw:        raw,
		parsed:     name,
		isWildcard: name.HasWildcard(),
	}, nil
}

func (p *Policy) parsePatternlessBatchParent(raw string) (parsedBatchParent, error) {
	np := p.resourcenameParser(p.AllowsWildcardParent())
	if err := np.Validate(raw); err != nil {
		return parsedBatchParent{}, p.remapWildcardError(p.wrapResourceNameErr(err, "parent"), "parent")
	}
	return parsedBatchParent{
		raw:        raw,
		isWildcard: patternlessHasWildcard(raw),
	}, nil
}

func (p *Policy) parseChildName(raw, field string) (resourcename.Name, string, error) {
	if raw == "" {
		return resourcename.Name{}, "", newFieldError(
			ReasonMissingResourceName,
			ErrMissingResourceName,
			field,
			"Resource name must not be empty.",
			nil,
		)
	}

	np := p.resourcenameParser(false)
	if p != nil && p.pattern != nil {
		parsed, err := np.Parse(p.pattern, raw)
		if err != nil {
			return resourcename.Name{}, "", p.wrapResourceNameErr(err, field)
		}
		parentName, hasParent := parsed.Parent()
		if !hasParent {
			return parsed, "", nil
		}
		return parsed, parentName.String(), nil
	}

	if p != nil && p.descriptor != nil {
		parsed, err := np.ParseDescriptor(p.descriptor, raw)
		if err != nil {
			return resourcename.Name{}, "", p.wrapResourceNameErr(err, field)
		}
		parentName, hasParent := parsed.Parent()
		if !hasParent {
			return parsed, "", nil
		}
		return parsed, parentName.String(), nil
	}

	if err := np.Validate(raw); err != nil {
		return resourcename.Name{}, "", p.wrapResourceNameErr(err, field)
	}
	return resourcename.Name{}, derivePatternlessParent(raw), nil
}

func (p *Policy) parseChildCreateParent(raw, field string) (resourcename.Name, error) {
	if raw == resourcename.WildcardID {
		return resourcename.Name{}, newFieldError(
			ReasonWildcardParentNotAllowed,
			ErrWildcardParentNotAllowed,
			field,
			"Wildcard parent '-' is not allowed in child requests.",
			nil,
		)
	}

	np := p.resourcenameParser(false)
	if p != nil && p.pattern != nil {
		name, err := np.Parse(p.pattern.Parent(), raw)
		if err != nil {
			return resourcename.Name{}, p.remapWildcardError(p.wrapResourceNameErr(err, field), field)
		}
		return name, nil
	}

	if p != nil && p.descriptor != nil {
		name, err := np.ParseParent(p.descriptor, raw)
		if err != nil {
			return resourcename.Name{}, p.remapWildcardError(p.wrapResourceNameErr(err, field), field)
		}
		return name, nil
	}

	if err := np.Validate(raw); err != nil {
		return resourcename.Name{}, p.remapWildcardError(p.wrapResourceNameErr(err, field), field)
	}
	return resourcename.Name{}, nil
}

func (p *Policy) reconcileChildParent(
	batchParent parsedBatchParent,
	childParentRaw string,
	childParentParsed resourcename.Name,
	field string,
) error {
	if batchParent.raw == "" {
		return nil
	}
	if batchParent.isAny {
		if childParentRaw == "" {
			return p.newParentMismatchError(field, batchParent.raw, childParentRaw)
		}
		return nil
	}

	if !batchParent.parsed.IsZero() {
		if childParentParsed.IsZero() || !structuredParentMatches(batchParent.parsed, childParentParsed) {
			return p.newParentMismatchError(field, batchParent.raw, childParentRaw)
		}
		return nil
	}

	if !patternlessParentMatches(batchParent.raw, childParentRaw) {
		return p.newParentMismatchError(field, batchParent.raw, childParentRaw)
	}
	return nil
}

func (p *Policy) newParentMismatchError(field, batchParent, childParent string) *aipstatus.Error {
	return newFieldError(
		ReasonParentMismatch,
		ErrParentMismatch,
		field,
		fmt.Sprintf("Child parent %q does not match batch parent %q.", childParent, batchParent),
		map[string]string{
			"parent":       batchParent,
			"child_parent": childParent,
		},
	)
}

func (p *Policy) remapWildcardError(err error, field string) error {
	if !errors.Is(err, resourcename.ErrWildcardNotAllowed) {
		return err
	}
	return newFieldError(
		ReasonWildcardParentNotAllowed,
		ErrWildcardParentNotAllowed,
		field,
		"Wildcard parent is not allowed.",
		nil,
	)
}

func (p *Policy) resourcenameParser(allowWildcards bool) resourcename.NameParser {
	np := resourcename.NameParser{
		AllowWildcards: allowWildcards,
	}
	if p != nil {
		np.AllowFullName = p.allowFullName
		np.Service = p.service
	}
	return np
}

func (p *Policy) wrapResourceNameErr(err error, field string) error {
	if err == nil {
		return nil
	}
	err = aipstatus.WithDomain(err, DefaultErrorDomain)
	if field != "" {
		err = aipstatus.WithField(err, field)
	}
	return err
}

func (p *Policy) validateETag(etag, field string) error {
	if etag == "" || utf8.ValidString(etag) {
		return nil
	}
	return newFieldError(
		ReasonInvalidETag,
		ErrInvalidETag,
		field,
		"ETag must be valid UTF-8.",
		nil,
	)
}

func (p *Policy) validateResourceID(id, field string) error {
	if p == nil || p.idValidator == nil {
		return p.wrapResourceNameErr(resourcename.ValidateID(id), field)
	}
	err := p.idValidator.Validate(id)
	if err == nil {
		return nil
	}
	statusErr, ok := aipstatus.FromError(err)
	if !ok {
		return err
	}
	info := statusErr.ErrorInfo()
	return newFieldError(
		info.Reason,
		err,
		field,
		statusErr.Message(),
		info.Metadata,
	)
}

func structuredParentMatches(batchParent, childParent resourcename.Name) bool {
	if batchParent.Pattern().Skeleton() != childParent.Pattern().Skeleton() {
		return false
	}
	if batchParent.Service() != childParent.Service() {
		return false
	}
	if batchParent.Len() != childParent.Len() {
		return false
	}
	for i := range batchParent.Len() {
		bv, _ := batchParent.At(i)
		cv, _ := childParent.At(i)
		if bv != resourcename.WildcardID && bv != cv {
			return false
		}
	}
	return true
}

func patternlessHasWildcard(raw string) bool {
	_, rel, ok := resourcename.SplitFullName(raw)
	if !ok {
		rel = raw
	}
	for seg := range strings.SplitSeq(rel, "/") {
		if seg == resourcename.WildcardID {
			return true
		}
	}
	return false
}

func derivePatternlessParent(raw string) string {
	svc, rel, isFull := resourcename.SplitFullName(raw)
	if !isFull {
		rel = raw
	}
	segCount := strings.Count(rel, "/") + 1
	if segCount < 3 {
		return ""
	}
	drop := 2
	if segCount == 3 {
		drop = 1
	}
	end := len(rel)
	for range drop {
		slash := strings.LastIndexByte(rel[:end], '/')
		if slash < 0 {
			return ""
		}
		end = slash
	}
	parentRel := rel[:end]
	if isFull {
		return "//" + svc + "/" + parentRel
	}
	return parentRel
}

func patternlessParentMatches(batchParent, childParent string) bool {
	if childParent == "" {
		return false
	}
	if batchParent == childParent {
		return true
	}
	batchSvc, batchRel, batchFull := resourcename.SplitFullName(batchParent)
	if !batchFull {
		batchRel = batchParent
	}
	childSvc, childRel, childFull := resourcename.SplitFullName(childParent)
	if !childFull {
		childRel = childParent
	}
	if batchSvc != childSvc {
		return false
	}
	if strings.Count(batchRel, "/") != strings.Count(childRel, "/") {
		return false
	}
	bRem := batchRel
	cRem := childRel
	for {
		bSeg, bNext, bMore := strings.Cut(bRem, "/")
		cSeg, cNext, cMore := strings.Cut(cRem, "/")
		if bSeg != resourcename.WildcardID && bSeg != cSeg {
			return false
		}
		if !bMore && !cMore {
			return true
		}
		if bMore != cMore {
			return false
		}
		bRem = bNext
		cRem = cNext
	}
}

// ValidateHoistableField verifies that field is a non-empty valid UTF-8 field
// name that may be hoisted from child requests to a batch-level request.
// Per-resource unique fields (id, uid, etag, name, request_id, resource, and
// any field ending in "_id", including dotted leaf segments) return an error
// wrapping [ErrForbiddenHoistField]. Blank or invalid UTF-8 names return an
// error wrapping [ErrInvalidOption].
func ValidateHoistableField(field string) error {
	if !utf8.ValidString(field) || strings.TrimSpace(field) == "" {
		return fmt.Errorf("%w: field name must be non-empty valid UTF-8", ErrInvalidOption)
	}
	lower := strings.ToLower(strings.TrimSpace(field))
	if isForbiddenHoistName(lower) {
		return fmt.Errorf("%w: %q is unique per child request", ErrForbiddenHoistField, field)
	}
	if dot := strings.LastIndexByte(lower, '.'); dot >= 0 {
		if isForbiddenHoistName(lower[dot+1:]) {
			return fmt.Errorf("%w: %q is unique per child request", ErrForbiddenHoistField, field)
		}
	}
	return nil
}

func isForbiddenHoistName(lower string) bool {
	switch lower {
	case "id", "uid", "etag", "name", "request_id", "resource":
		return true
	default:
		return strings.HasSuffix(lower, "_id")
	}
}

// ReconcileHoisted resolves a hoisted batch-level optional field against a
// child request optional field at index using equality on comparable type V.
// When only one side is non-nil, that value wins. When both are non-nil and
// differ, it returns an [*aipstatus.Error] with code [aipstatus.CodeInvalidArgument]
// wrapping [ErrHoistedFieldMismatch]. Invalid field names wrap
// [ErrInvalidOption] or [ErrForbiddenHoistField]; negative indices wrap
// [ErrInvalidIndex].
func ReconcileHoisted[V comparable](
	p *Policy,
	field string,
	index int,
	batchVal, childVal *V,
) (*V, error) {
	return ReconcileHoistedFunc(p, field, index, batchVal, childVal, func(a, b V) bool {
		return a == b
	})
}

// ReconcileHoistedFunc resolves a hoisted batch-level optional field against a
// child request optional field at index using equal to compare values when both
// are non-nil. Returns an error wrapping [ErrInvalidOption] if equal is nil or
// field is blank/invalid UTF-8, [ErrForbiddenHoistField] if field cannot be
// hoisted, [ErrInvalidIndex] if index is negative, or an [*aipstatus.Error]
// wrapping [ErrHoistedFieldMismatch] when both values are non-nil and unequal.
func ReconcileHoistedFunc[V any](
	p *Policy,
	field string,
	index int,
	batchVal, childVal *V,
	equal func(a, b V) bool,
) (*V, error) {
	if err := ValidateHoistableField(field); err != nil {
		return nil, err
	}
	if equal == nil {
		return nil, fmt.Errorf("%w: equal function must not be nil", ErrInvalidOption)
	}
	if index < 0 {
		return nil, fmt.Errorf("%w: index %d must not be negative", ErrInvalidIndex, index)
	}
	if batchVal == nil {
		return childVal, nil
	}
	if childVal == nil {
		return batchVal, nil
	}
	if equal(*batchVal, *childVal) {
		return batchVal, nil
	}
	return nil, p.newHoistedMismatchError(field, index)
}

// ReconcileHoistedMask resolves a hoisted batch-level [fields.Mask] against a
// child request mask at index. Omitted masks defer to the other side; two
// non-omitted masks must be equal or an [*aipstatus.Error] wrapping
// [ErrHoistedFieldMismatch] is returned.
func (p *Policy) ReconcileHoistedMask(
	field string,
	index int,
	batchMask, childMask fields.Mask,
) (fields.Mask, error) {
	if err := ValidateHoistableField(field); err != nil {
		return fields.Omitted(), err
	}
	if index < 0 {
		return fields.Omitted(), fmt.Errorf("%w: index %d must not be negative", ErrInvalidIndex, index)
	}
	if batchMask.IsOmitted() {
		return childMask, nil
	}
	if childMask.IsOmitted() {
		return batchMask, nil
	}
	if batchMask.Equal(childMask) {
		return batchMask, nil
	}
	return fields.Omitted(), p.newHoistedMismatchError(field, index)
}

// ReconcileHoistedView resolves a hoisted batch-level [fields.View] against a
// child request view at index. [fields.ViewUnspecified] defers to the other
// side; two specified views must match or an [*aipstatus.Error] wrapping
// [ErrHoistedFieldMismatch] is returned.
func (p *Policy) ReconcileHoistedView(
	field string,
	index int,
	batchView, childView fields.View,
) (fields.View, error) {
	if err := ValidateHoistableField(field); err != nil {
		return fields.ViewUnspecified, err
	}
	if index < 0 {
		return fields.ViewUnspecified, fmt.Errorf("%w: index %d must not be negative", ErrInvalidIndex, index)
	}
	if batchView == fields.ViewUnspecified {
		return childView, nil
	}
	if childView == fields.ViewUnspecified {
		return batchView, nil
	}
	if batchView == childView {
		return batchView, nil
	}
	return fields.ViewUnspecified, p.newHoistedMismatchError(field, index)
}

func (p *Policy) newHoistedMismatchError(field string, index int) *aipstatus.Error {
	reqField := p.effectiveRequestsField()
	fieldPath := fmt.Sprintf("%s[%d].%s", reqField, index, field)
	return newFieldError(
		ReasonHoistedFieldMismatch,
		ErrHoistedFieldMismatch,
		fieldPath,
		fmt.Sprintf("Child request field %q does not match batch-level hoisted value.", field),
		map[string]string{
			"field": field,
			"index": strconv.Itoa(index),
		},
	)
}

// OrderResults aligns fetched resources to match the exact order and
// multiplicity of expectedNames using nameOf to extract each resource's name.
// When fetched already matches expectedNames in length and order, fetched is
// returned directly without extra allocation. Missing resources return an
// [*aipstatus.Error] with code [aipstatus.CodeNotFound] wrapping
// [ErrResourceNotFound]. A nil nameOf returns an error wrapping
// [ErrInvalidOption].
func OrderResults[T any](
	p *Policy,
	expectedNames []string,
	fetched []T,
	nameOf func(T) string,
) ([]T, error) {
	if nameOf == nil {
		return nil, fmt.Errorf("%w: nameOf function must not be nil", ErrInvalidOption)
	}
	if len(expectedNames) == 0 {
		return nil, nil
	}

	if len(fetched) == len(expectedNames) {
		inOrder := true
		for i, expected := range expectedNames {
			if nameOf(fetched[i]) != expected {
				inOrder = false
				break
			}
		}
		if inOrder {
			return fetched, nil
		}
	}

	byName := make(map[string]T, len(fetched))
	for _, res := range fetched {
		name := nameOf(res)
		if _, exists := byName[name]; !exists {
			byName[name] = res
		}
	}

	ordered := make([]T, len(expectedNames))
	resType := p.resourceTypeString()
	for i, expected := range expectedNames {
		res, ok := byName[expected]
		if !ok {
			return nil, newNotFoundError(resType, expected)
		}
		ordered[i] = res
	}
	return ordered, nil
}
