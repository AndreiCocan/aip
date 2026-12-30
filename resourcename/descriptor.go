package resourcename

import (
	"errors"
	"fmt"
	"iter"
)

const defaultNameField = "name"

var (
	// ErrInvalidDescriptor reports that a [Descriptor] configuration is invalid or a nil descriptor was used.
	ErrInvalidDescriptor = errors.New("resourcename: invalid resource descriptor")

	// ErrDuplicatePattern reports that two patterns in a [Descriptor] have colliding or overlapping skeletons.
	ErrDuplicatePattern = errors.New("resourcename: duplicate resource name pattern")
)

// DescriptorConfig configures [NewDescriptor] and [MustNewDescriptor].
type DescriptorConfig struct {
	// Type is the required non-zero [ResourceType] for the resource.
	Type ResourceType
	// Patterns is the required non-empty, non-overlapping list of compiled patterns.
	// Patterns is defensively copied by [NewDescriptor].
	Patterns []*Pattern
	// Singular is the optional lowerCamelCase singular name (required when any pattern is a singleton).
	Singular string
	// Plural is the optional lowerCamelCase plural name (required when any pattern is a singleton).
	Plural string
	// NameField overrides the snake_case resource name field (default "name") when non-empty.
	NameField string
}

// Descriptor associates a [ResourceType] with its ordered, non-overlapping [Pattern] set,
// deduplicated parent patterns, and metadata. Descriptor values are immutable and safe for concurrent use.
type Descriptor struct {
	resourceType   ResourceType
	singular       string
	plural         string
	nameField      string
	patterns       []*Pattern
	parentPatterns []*Pattern
	hasSingleton   bool
}

// NewDescriptor constructs an immutable [Descriptor] from cfg.
// Patterns in cfg is defensively copied.
//
// Invalid Singular, Plural, or NameField values wrap [ErrInvalidOption].
// Zero resource types, empty or nil patterns, and singleton patterns missing Singular or
// Plural wrap [ErrInvalidDescriptor]. Colliding or overlapping patterns wrap [ErrDuplicatePattern].
func NewDescriptor(cfg DescriptorConfig) (*Descriptor, error) {
	if cfg.Singular != "" && !isValidLowerCamelASCII(cfg.Singular) {
		return nil, fmt.Errorf("%w: singular %q must be lowerCamelCase ASCII", ErrInvalidOption, cfg.Singular)
	}
	if cfg.Plural != "" && !isValidLowerCamelASCII(cfg.Plural) {
		return nil, fmt.Errorf("%w: plural %q must be lowerCamelCase ASCII", ErrInvalidOption, cfg.Plural)
	}
	nameField := defaultNameField
	if cfg.NameField != "" {
		if !isValidSnakeCaseASCII(cfg.NameField) {
			return nil, fmt.Errorf("%w: name field %q must be snake_case ASCII", ErrInvalidOption, cfg.NameField)
		}
		nameField = cfg.NameField
	}

	if cfg.Type.IsZero() {
		return nil, fmt.Errorf("%w: resource type must not be zero", ErrInvalidDescriptor)
	}
	if len(cfg.Patterns) == 0 {
		return nil, fmt.Errorf("%w: at least one pattern is required", ErrInvalidDescriptor)
	}

	copied := make([]*Pattern, len(cfg.Patterns))
	hasSingleton := false

	for i, p := range cfg.Patterns {
		if p == nil || len(p.segments) == 0 {
			return nil, fmt.Errorf("%w: pattern at index %d must not be nil or uninitialized", ErrInvalidDescriptor, i)
		}
		for j := range i {
			if err := checkPatternCollision(p, copied[j]); err != nil {
				return nil, err
			}
		}
		copied[i] = p
		if p.isSingleton {
			hasSingleton = true
		}
	}

	if hasSingleton && (cfg.Singular == "" || cfg.Plural == "") {
		return nil, fmt.Errorf("%w: singleton resource descriptor must specify both singular and plural", ErrInvalidDescriptor)
	}

	parentPatterns := collectParentPatterns(copied)

	return &Descriptor{
		resourceType:   cfg.Type,
		singular:       cfg.Singular,
		plural:         cfg.Plural,
		nameField:      nameField,
		patterns:       copied,
		parentPatterns: parentPatterns,
		hasSingleton:   hasSingleton,
	}, nil
}

// MustNewDescriptor calls [NewDescriptor] and panics with the returned error on failure.
func MustNewDescriptor(cfg DescriptorConfig) *Descriptor {
	d, err := NewDescriptor(cfg)
	if err != nil {
		panic(err)
	}
	return d
}

func checkPatternCollision(a, b *Pattern) error {
	if a.skeleton == b.skeleton {
		return fmt.Errorf("%w: pattern %q collides with %q", ErrDuplicatePattern, a.raw, b.raw)
	}
	if equalLengthPatternsOverlap(a, b) {
		return fmt.Errorf("%w: pattern %q overlaps %q", ErrDuplicatePattern, a.raw, b.raw)
	}
	if terminalSlashOverlaps(a, b) || terminalSlashOverlaps(b, a) {
		return fmt.Errorf("%w: pattern %q overlaps terminal-slash pattern %q", ErrDuplicatePattern, a.raw, b.raw)
	}
	return nil
}

func equalLengthPatternsOverlap(a, b *Pattern) bool {
	if len(a.segments) != len(b.segments) {
		return false
	}
	for i := range len(a.segments) {
		sa := a.segments[i]
		sb := b.segments[i]
		if !sa.isVar && !sb.isVar && sa.literal != sb.literal {
			return false
		}
	}
	return true
}

func terminalSlashOverlaps(slashPat, other *Pattern) bool {
	if !slashPat.allowTerminalSlash {
		return false
	}
	prefixLen := len(slashPat.segments) - 1
	if len(other.segments) <= len(slashPat.segments) {
		return false
	}
	for i := range prefixLen {
		a := slashPat.segments[i]
		b := other.segments[i]
		if !a.isVar && !b.isVar && a.literal != b.literal {
			return false
		}
	}
	return true
}

func collectParentPatterns(patterns []*Pattern) []*Pattern {
	var parents []*Pattern
	for _, p := range patterns {
		parent := p.Parent()
		if parent == nil {
			continue
		}
		dup := false
		for _, existing := range parents {
			if existing.skeleton == parent.skeleton {
				dup = true
				break
			}
		}
		if !dup {
			parents = append(parents, parent)
		}
	}
	return parents
}

// Type returns the descriptor's [ResourceType], or the zero value if d is nil.
func (d *Descriptor) Type() ResourceType {
	if d == nil {
		return ResourceType{}
	}
	return d.resourceType
}

// Singular returns the configured singular name, or "" if unset or d is nil.
func (d *Descriptor) Singular() string {
	if d == nil {
		return ""
	}
	return d.singular
}

// Plural returns the configured plural name, or "" if unset or d is nil.
func (d *Descriptor) Plural() string {
	if d == nil {
		return ""
	}
	return d.plural
}

// NameField returns the configured resource name field (default "name"), or "" if d is nil.
func (d *Descriptor) NameField() string {
	if d == nil {
		return ""
	}
	return d.nameField
}

// HasSingleton reports whether any pattern in d is a singleton.
func (d *Descriptor) HasSingleton() bool {
	return d != nil && d.hasSingleton
}

// NumPatterns returns the number of patterns in d, or 0 if d is nil.
func (d *Descriptor) NumPatterns() int {
	if d == nil {
		return 0
	}
	return len(d.patterns)
}

// Pattern returns the pattern at index and true, or (nil, false) if d is nil or index is out of range.
func (d *Descriptor) Pattern(index int) (*Pattern, bool) {
	if d == nil || index < 0 || index >= len(d.patterns) {
		return nil, false
	}
	return d.patterns[index], true
}

// PrimaryPattern returns the first pattern in d and true, or (nil, false) if d is nil.
func (d *Descriptor) PrimaryPattern() (*Pattern, bool) {
	return d.Pattern(0)
}

// Patterns returns an iterator over d's patterns in declaration order.
func (d *Descriptor) Patterns() iter.Seq[*Pattern] {
	return func(yield func(*Pattern) bool) {
		if d == nil {
			return
		}
		for _, p := range d.patterns {
			if !yield(p) {
				return
			}
		}
	}
}

// NumParentPatterns returns the number of unique parent patterns derived from d's patterns, or 0 if d is nil.
func (d *Descriptor) NumParentPatterns() int {
	if d == nil {
		return 0
	}
	return len(d.parentPatterns)
}

// ParentPatterns returns an iterator over d's deduplicated parent patterns in declaration order.
func (d *Descriptor) ParentPatterns() iter.Seq[*Pattern] {
	return func(yield func(*Pattern) bool) {
		if d == nil {
			return
		}
		for _, p := range d.parentPatterns {
			if !yield(p) {
				return
			}
		}
	}
}

func validateWildcardVarsAcrossPatterns(patterns []*Pattern, cfg *parseConfig) error {
	for _, v := range cfg.wildcardVars {
		foundValid := false
		foundComplex := false
		for _, p := range patterns {
			idx, ok := p.varIndex(v)
			if !ok {
				continue
			}
			if p.varComplex[idx] {
				foundComplex = true
				continue
			}
			foundValid = true
			break
		}
		if !foundValid {
			if foundComplex {
				return fmt.Errorf("%w: WildcardVariables cannot target complex segment variable %q", ErrInvalidOption, v)
			}
			return fmt.Errorf("%w: unknown variable %q in WildcardVariables", ErrInvalidOption, v)
		}
	}
	return nil
}

// ParseDescriptor parses raw against desc's patterns in order according to np
// and returns the matching [Name] with [Name.Descriptor] and [Name.PatternIndex]
// populated.
//
// When [NameParser.AllowFullName] or [NameParser.RequireFullName] is true without
// [NameParser.Service], the expected service defaults to desc.Type().Service().
// Passing a nil or zero-value desc wraps [ErrInvalidDescriptor]; invalid parser
// configuration wraps [ErrInvalidOption]; input failures return [*aipstatus.Error].
func (np NameParser) ParseDescriptor(desc *Descriptor, raw string) (Name, error) {
	if desc == nil || len(desc.patterns) == 0 {
		return Name{}, fmt.Errorf("%w: nil or uninitialized descriptor", ErrInvalidDescriptor)
	}
	cfg, err := np.buildConfig()
	if err != nil {
		return Name{}, err
	}
	if err := validateWildcardVarsAcrossPatterns(desc.patterns, &cfg); err != nil {
		return Name{}, err
	}
	if (cfg.allowFullName || cfg.requireFullName) && cfg.service == "" {
		cfg.service = desc.resourceType.Service()
	}

	relStart, err := prepareRawForParse(raw, &cfg, true)
	if err != nil {
		return Name{}, err
	}

	for i, p := range desc.patterns {
		name, matched, err := p.parseRelative(raw, relStart, &cfg, desc, i, true)
		if err != nil {
			return Name{}, err
		}
		if matched {
			return name, nil
		}
	}

	return Name{}, newNameFormatError(constraintPatternMismatch, "Resource name does not match any pattern for this resource.")
}

// MatchDescriptor reports whether raw matches any pattern in desc under np.
// When [NameParser.AllowFullName] or [NameParser.RequireFullName] is true without
// [NameParser.Service], the expected service defaults to desc.Type().Service().
// Returns false if desc is nil, zero-valued, or np is misconfigured.
func (np NameParser) MatchDescriptor(desc *Descriptor, raw string) bool {
	if desc == nil || len(desc.patterns) == 0 {
		return false
	}
	cfg, err := np.buildConfig()
	if err != nil {
		return false
	}
	if err := validateWildcardVarsAcrossPatterns(desc.patterns, &cfg); err != nil {
		return false
	}
	if (cfg.allowFullName || cfg.requireFullName) && cfg.service == "" {
		cfg.service = desc.resourceType.Service()
	}

	relStart, err := prepareRawForParse(raw, &cfg, false)
	if err != nil {
		return false
	}

	for i, p := range desc.patterns {
		_, matched, err := p.parseRelative(raw, relStart, &cfg, desc, i, false)
		if matched {
			return err == nil
		}
	}
	return false
}

// ParseParent parses raw against desc's deduplicated parent patterns according to np.
// The returned [Name] has a nil [Name.Descriptor] and [Name.PatternIndex] of -1.
//
// Unlike [NameParser.ParseDescriptor], full-name settings do not default the
// service to desc.Type().Service() because parent resources may belong to another
// service; set [NameParser.Service] to require a specific parent service.
func (np NameParser) ParseParent(desc *Descriptor, raw string) (Name, error) {
	if desc == nil || len(desc.patterns) == 0 {
		return Name{}, fmt.Errorf("%w: nil or uninitialized descriptor", ErrInvalidDescriptor)
	}
	cfg, err := np.buildConfig()
	if err != nil {
		return Name{}, err
	}
	if err := validateWildcardVarsAcrossPatterns(desc.parentPatterns, &cfg); err != nil {
		return Name{}, err
	}

	relStart, err := prepareRawForParse(raw, &cfg, true)
	if err != nil {
		return Name{}, err
	}

	for _, p := range desc.parentPatterns {
		name, matched, err := p.parseRelative(raw, relStart, &cfg, nil, -1, true)
		if err != nil {
			return Name{}, err
		}
		if matched {
			return name, nil
		}
	}

	return Name{}, newNameFormatError(constraintPatternMismatch, "Resource name does not match any parent pattern for this resource.")
}

// MatchParent reports whether raw matches any parent pattern in desc under np.
// Unlike [NameParser.MatchDescriptor], full names are not constrained to
// desc.Type().Service() unless [NameParser.Service] is set.
func (np NameParser) MatchParent(desc *Descriptor, raw string) bool {
	if desc == nil || len(desc.patterns) == 0 {
		return false
	}
	cfg, err := np.buildConfig()
	if err != nil {
		return false
	}
	if err := validateWildcardVarsAcrossPatterns(desc.parentPatterns, &cfg); err != nil {
		return false
	}

	relStart, err := prepareRawForParse(raw, &cfg, false)
	if err != nil {
		return false
	}

	for _, p := range desc.parentPatterns {
		_, matched, err := p.parseRelative(raw, relStart, &cfg, nil, -1, false)
		if matched {
			return err == nil
		}
	}
	return false
}

// Parse parses a relative resource name raw against d's patterns in order using
// the default [NameParser].
func (d *Descriptor) Parse(raw string) (Name, error) {
	return (NameParser{}).ParseDescriptor(d, raw)
}

// Match reports whether raw matches any pattern in d using the default [NameParser].
func (d *Descriptor) Match(raw string) bool {
	return (NameParser{}).MatchDescriptor(d, raw)
}

// ParseParent parses a relative resource name raw against d's deduplicated parent
// patterns using the default [NameParser].
func (d *Descriptor) ParseParent(raw string) (Name, error) {
	return (NameParser{}).ParseParent(d, raw)
}

// MatchParent reports whether raw matches any parent pattern in d using the
// default [NameParser].
func (d *Descriptor) MatchParent(raw string) bool {
	return (NameParser{}).MatchParent(d, raw)
}
