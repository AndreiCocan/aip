package fields

import (
	"fmt"
	"slices"
	"strconv"
	"unicode/utf8"
)

// View identifies a partial-response projection level. Custom views may be
// defined as positive integers beyond [ViewFull].
type View int32

const (
	// ViewUnspecified selects the registry's configured default view.
	ViewUnspecified View = 0
	// ViewBasic selects the standard compact partial-response view.
	ViewBasic View = 1
	// ViewFull selects the standard complete response view.
	ViewFull View = 2
)

// String returns the canonical name for built-in views ("UNSPECIFIED", "BASIC", "FULL"),
// or "VIEW(n)" for custom or unknown numeric values.
func (v View) String() string {
	switch v {
	case ViewUnspecified:
		return "UNSPECIFIED"
	case ViewBasic:
		return "BASIC"
	case ViewFull:
		return "FULL"
	default:
		return "VIEW(" + strconv.FormatInt(int64(v), 10) + ")"
	}
}

// ViewSpec defines a single concrete view entry for [NewViewRegistry].
// Either All must be true or Paths must be non-empty (mutually exclusive).
type ViewSpec struct {
	View  View
	Name  string
	Paths []string
	All   bool
}

// ViewRegistryConfig configures [NewViewRegistry] and [MustNewViewRegistry].
type ViewRegistryConfig struct {
	// Schema is the resource schema against which views are validated and projected.
	Schema *Schema
	// Views lists the concrete views to register. Must be non-empty.
	Views []ViewSpec
	// DefaultView overrides the concrete fallback [View] used when
	// [ViewUnspecified] is resolved (defaults to [ViewBasic]).
	DefaultView View
}

type viewEntry struct {
	view View
	name string
	plan *ReadPlan
}

// ViewRegistry holds pre-computed, immutable [ReadPlan] values for a fixed set
// of response views bound to a [Schema].
//
// ViewRegistry values are safe for concurrent read access, and read methods handle
// nil receivers safely.
type ViewRegistry struct {
	schema      *Schema
	defaultView View
	entries     []viewEntry
	byView      map[View]*ReadPlan
	byName      map[string]View
}

// NewViewRegistry validates cfg and pre-computes an immutable [ReadPlan] for
// each registered view. Unless overridden with [ViewRegistryConfig.DefaultView],
// [ViewUnspecified] resolves to [ViewBasic] (which must be registered).
//
// Returns an error wrapping [ErrInvalidSchema] if cfg.Schema is nil, or
// [ErrInvalidViewSpec] for negative DefaultView, invalid, duplicate, empty,
// unknown-field, or input-only view specifications.
func NewViewRegistry(cfg ViewRegistryConfig) (*ViewRegistry, error) {
	if cfg.Schema == nil {
		return nil, fmt.Errorf("%w: schema must not be nil", ErrInvalidSchema)
	}
	if cfg.DefaultView < ViewUnspecified {
		return nil, fmt.Errorf("%w: default view must be a concrete view, got %s", ErrInvalidViewSpec, cfg.DefaultView)
	}
	if len(cfg.Views) == 0 {
		return nil, fmt.Errorf("%w: view registry must define at least one view", ErrInvalidViewSpec)
	}

	entries := make([]viewEntry, 0, len(cfg.Views))
	seenViews := make(map[View]struct{}, len(cfg.Views))
	seenNames := make(map[string]struct{}, len(cfg.Views))

	for _, spec := range cfg.Views {
		entry, err := buildViewEntry(cfg.Schema, spec, seenViews, seenNames)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}

	defaultView := ViewBasic
	if cfg.DefaultView > ViewUnspecified {
		defaultView = cfg.DefaultView
	}
	if _, ok := seenViews[defaultView]; !ok {
		return nil, fmt.Errorf("%w: default view %s is not registered", ErrInvalidViewSpec, defaultView)
	}

	var byView map[View]*ReadPlan
	var byName map[string]View
	if len(entries) > linearScanThreshold {
		byView = make(map[View]*ReadPlan, len(entries))
		byName = make(map[string]View, len(entries))
		for _, e := range entries {
			byView[e.view] = e.plan
			byName[e.name] = e.view
		}
	}

	return &ViewRegistry{
		schema:      cfg.Schema,
		defaultView: defaultView,
		entries:     entries,
		byView:      byView,
		byName:      byName,
	}, nil
}

// MustNewViewRegistry calls [NewViewRegistry] and panics if construction fails.
func MustNewViewRegistry(cfg ViewRegistryConfig) *ViewRegistry {
	reg, err := NewViewRegistry(cfg)
	if err != nil {
		panic(err)
	}
	return reg
}

func buildViewEntry(
	schema *Schema,
	spec ViewSpec,
	seenViews map[View]struct{},
	seenNames map[string]struct{},
) (viewEntry, error) {
	if spec.View <= ViewUnspecified {
		return viewEntry{}, fmt.Errorf("%w: view value %s must be greater than UNSPECIFIED", ErrInvalidViewSpec, spec.View)
	}
	if _, dup := seenViews[spec.View]; dup {
		return viewEntry{}, fmt.Errorf("%w: duplicate view %s", ErrInvalidViewSpec, spec.View)
	}
	seenViews[spec.View] = struct{}{}

	name := spec.Name
	if name == "" {
		switch spec.View {
		case ViewBasic:
			name = "BASIC"
		case ViewFull:
			name = "FULL"
		default:
			return viewEntry{}, fmt.Errorf("%w: custom view %s must specify a non-empty name", ErrInvalidViewSpec, spec.View)
		}
	}
	if !isFieldIdentifier(name) || name == "UNSPECIFIED" {
		return viewEntry{}, fmt.Errorf("%w: invalid view name %q", ErrInvalidViewSpec, name)
	}
	if _, dup := seenNames[name]; dup {
		return viewEntry{}, fmt.Errorf("%w: duplicate view name %q", ErrInvalidViewSpec, name)
	}
	seenNames[name] = struct{}{}

	if spec.All && len(spec.Paths) > 0 {
		return viewEntry{}, fmt.Errorf("%w: view %q cannot set both All and Paths", ErrInvalidViewSpec, name)
	}
	if !spec.All && len(spec.Paths) == 0 {
		return viewEntry{}, fmt.Errorf("%w: view %q must set either All or non-empty Paths", ErrInvalidViewSpec, name)
	}

	if spec.All {
		return viewEntry{
			view: spec.View,
			name: name,
			plan: buildAllReadablePlan(schema, spec.View),
		}, nil
	}

	mask, err := ParsePaths(spec.Paths)
	if err != nil {
		return viewEntry{}, fmt.Errorf("%w: view %q has invalid paths: %w", ErrInvalidViewSpec, name, err)
	}
	if mask.IsWildcard() {
		return viewEntry{}, fmt.Errorf("%w: view %q must use All instead of wildcard '*'", ErrInvalidViewSpec, name)
	}

	var entries []Entry
	var ignoredFields []*Field
	ignoredSet := make(map[*Field]struct{})
	addIgnored := func(f *Field) {
		if _, exists := ignoredSet[f]; !exists {
			ignoredSet[f] = struct{}{}
			ignoredFields = append(ignoredFields, f)
		}
	}

	for _, p := range mask.paths {
		vp, err := validatePathAgainstSchema(schema, p, false, false)
		if err != nil {
			return viewEntry{}, fmt.Errorf("%w: view %q: %w", ErrInvalidViewSpec, name, err)
		}
		if hasInputOnlyOnPath(schema, vp.path) {
			return viewEntry{}, fmt.Errorf("%w: view %q cannot include INPUT_ONLY field %q", ErrInvalidViewSpec, name, vp.path.String())
		}
		expandReadEntry(vp.path, vp.field, vp.targetsElement, &entries, addIgnored)
	}

	entries = deduplicateAndSubsumeEntries(entries)
	return viewEntry{
		view: spec.View,
		name: name,
		plan: &ReadPlan{
			schema:        schema,
			view:          spec.View,
			isAll:         coversAllReadable(schema.roots, entries),
			entries:       entries,
			ignoredFields: ignoredFields,
		},
	}, nil
}

// Schema returns the [Schema] bound to r, or nil if r is nil.
func (r *ViewRegistry) Schema() *Schema {
	if r == nil {
		return nil
	}
	return r.schema
}

// DefaultView returns the concrete [View] selected when [ViewUnspecified] is resolved,
// or [ViewUnspecified] if r is nil.
func (r *ViewRegistry) DefaultView() View {
	if r == nil {
		return ViewUnspecified
	}
	return r.defaultView
}

func (r *ViewRegistry) lookupPlan(v View) (*ReadPlan, bool) {
	if r == nil {
		return nil, false
	}
	if r.byView != nil {
		p, ok := r.byView[v]
		return p, ok
	}
	for i := range r.entries {
		if r.entries[i].view == v {
			return r.entries[i].plan, true
		}
	}
	return nil, false
}

func (r *ViewRegistry) lookupName(name string) (View, bool) {
	if r == nil {
		return ViewUnspecified, false
	}
	if r.byName != nil {
		v, ok := r.byName[name]
		return v, ok
	}
	for i := range r.entries {
		if r.entries[i].name == name {
			return r.entries[i].view, true
		}
	}
	return ViewUnspecified, false
}

// HasView reports whether concrete view v is registered in r.
func (r *ViewRegistry) HasView(v View) bool {
	_, ok := r.lookupPlan(v)
	return ok
}

// ParseView parses "UNSPECIFIED" or a registered view name into its [View] value.
// Returns [ErrInvalidViewSpec] if r is nil, or an [*aipstatus.Error] wrapping
// [ErrInvalidUTF8] or [ErrInvalidView] on failure.
func (r *ViewRegistry) ParseView(name string) (View, error) {
	if r == nil {
		return ViewUnspecified, fmt.Errorf("%w: view registry must not be nil", ErrInvalidViewSpec)
	}

	if !utf8.ValidString(name) {
		return ViewUnspecified, newFieldsError(ReasonInvalidUTF8, ErrInvalidUTF8, "View name must be valid UTF-8.", nil)
	}
	if name == "UNSPECIFIED" {
		return ViewUnspecified, nil
	}
	if v, ok := r.lookupName(name); ok {
		return v, nil
	}
	return ViewUnspecified, newFieldsError(
		ReasonInvalidView,
		ErrInvalidView,
		fmt.Sprintf("Unknown view %q.", name),
		map[string]string{"view": name},
	)
}

// ResolveView returns the pre-computed immutable [ReadPlan] for v without allocating.
// [ViewUnspecified] resolves to [ViewRegistry.DefaultView].
// Returns [ErrInvalidViewSpec] if r is nil or an [*aipstatus.Error] wrapping [ErrInvalidView]
// if v is not registered.
func (r *ViewRegistry) ResolveView(v View) (*ReadPlan, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: view registry must not be nil", ErrInvalidViewSpec)
	}
	effective := v
	if effective == ViewUnspecified {
		effective = r.defaultView
	}
	if plan, ok := r.lookupPlan(effective); ok {
		return plan, nil
	}
	return nil, newFieldsError(
		ReasonInvalidView,
		ErrInvalidView,
		fmt.Sprintf("Unknown view %s.", v),
		map[string]string{"view": v.String()},
	)
}

// Resolve validates mask against r's [Schema] (using its configured read policy)
// and intersects the resulting readable fields with the pre-computed plan for
// view v (using [ViewRegistry.DefaultView] when v is [ViewUnspecified]).
// Input-only fields are never included.
//
// Returns [ErrInvalidViewSpec] if r is nil, or an [*aipstatus.Error] with
// [aipstatus.CodeInvalidArgument] on unknown view or mask validation errors.
func (r *ViewRegistry) Resolve(v View, mask Mask) (*ReadPlan, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: view registry must not be nil", ErrInvalidViewSpec)
	}

	effective := v
	if effective == ViewUnspecified {
		effective = r.defaultView
	}
	basePlan, ok := r.lookupPlan(effective)
	if !ok {
		return nil, newFieldsError(
			ReasonInvalidView,
			ErrInvalidView,
			fmt.Sprintf("Unknown view %s.", v),
			map[string]string{"view": v.String()},
		)
	}

	if mask.IsOmitted() {
		return basePlan, nil
	}
	if mask.IsEmpty() {
		if !r.schema.emptyReadMaskIsEmpty {
			return basePlan, nil
		}
		return &ReadPlan{
			schema: r.schema,
			view:   basePlan.view,
		}, nil
	}
	if mask.IsWildcard() {
		if !r.schema.allowReadWildcard {
			return nil, newFieldsError(
				ReasonWildcardNotAllowed,
				ErrWildcardNotAllowed,
				"Wildcard '*' is not allowed in read masks.",
				nil,
			)
		}
		return basePlan, nil
	}

	maskPlan, err := resolveRead(r.schema, mask)
	if err != nil {
		return nil, err
	}

	return intersectReadPlans(r.schema, basePlan, maskPlan), nil
}

func intersectReadPlans(schema *Schema, basePlan, maskPlan *ReadPlan) *ReadPlan {
	var entries []Entry
	ignoredPaths := slices.Clone(maskPlan.ignoredPaths)
	ignoredFields := make([]*Field, 0, len(maskPlan.ignoredFields))
	ignoredSet := make(map[*Field]struct{}, len(maskPlan.ignoredFields))
	for _, f := range maskPlan.ignoredFields {
		ignoredSet[f] = struct{}{}
		ignoredFields = append(ignoredFields, f)
	}
	addIgnoredField := func(f *Field) {
		if _, exists := ignoredSet[f]; !exists {
			ignoredSet[f] = struct{}{}
			ignoredFields = append(ignoredFields, f)
		}
	}

	for _, me := range maskPlan.entries {
		if entriesCoverPath(basePlan.entries, me.path) {
			entries = append(entries, me)
			continue
		}
		matchedDescendant := false
		for _, be := range basePlan.entries {
			if me.path.Covers(be.path) {
				entries = append(entries, be)
				matchedDescendant = true
			}
		}
		if !matchedDescendant {
			ignoredPaths = append(ignoredPaths, me.path)
			addIgnoredField(me.field)
		}
	}

	entries = deduplicateAndSubsumeEntries(entries)
	return &ReadPlan{
		schema:        schema,
		view:          basePlan.view,
		isAll:         coversAllReadable(schema.roots, entries),
		entries:       entries,
		ignoredPaths:  ignoredPaths,
		ignoredFields: ignoredFields,
	}
}
