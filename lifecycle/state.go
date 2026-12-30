package lifecycle

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Transition defines a single allowed directed state transition from From to To.
type Transition[S comparable] struct {
	// From is the source state of the transition.
	From S
	// To is the destination state of the transition.
	To S
}

// StateMachineConfig configures [NewStateMachine] and [MustNewStateMachine].
type StateMachineConfig[S comparable] struct {
	// Transitions lists the directed state transitions permitted by the state machine.
	Transitions []Transition[S]
	// ActiveStates marks transitional states that are expected to resolve to a resting state.
	// Cannot overlap with TerminalStates or contain the zero value unless AllowUnspecified is true.
	ActiveStates []S
	// TerminalStates marks terminal states that cannot have outgoing transitions.
	// Cannot overlap with ActiveStates or contain the zero value unless AllowUnspecified is true.
	TerminalStates []S
	// StateNames maps states to display names used in structured error messages and metadata.
	// Every provided name must be non-empty valid UTF-8.
	StateNames map[S]string
	// AllowUnspecified permits the zero value of S in transitions, active/terminal sets, and [StateMachine.ValidateOutput].
	AllowUnspecified bool
}

type stateMachineSpec[S comparable] struct {
	active           map[S]struct{}
	terminal         map[S]struct{}
	names            map[S]string
	allowUnspecified bool
}

// StateMachine is an immutable, validated directed graph of allowed resource lifecycle
// state transitions along with active, resting, and terminal state classification.
//
// StateMachine instances are safe for concurrent read access, and all query and validation
// methods are safe to call on a nil receiver.
type StateMachine[S comparable] struct {
	transitions      map[S]map[S]struct{}
	known            map[S]struct{}
	active           map[S]struct{}
	terminal         map[S]struct{}
	names            map[S]string
	allowUnspecified bool
}

func resolveStateMachineSpec[S comparable](cfg StateMachineConfig[S]) (stateMachineSpec[S], error) {
	spec := stateMachineSpec[S]{
		allowUnspecified: cfg.AllowUnspecified,
	}

	if len(cfg.ActiveStates) > 0 {
		spec.active = make(map[S]struct{}, len(cfg.ActiveStates))
		for _, s := range cfg.ActiveStates {
			spec.active[s] = struct{}{}
		}
	}
	if len(cfg.TerminalStates) > 0 {
		spec.terminal = make(map[S]struct{}, len(cfg.TerminalStates))
		for _, s := range cfg.TerminalStates {
			spec.terminal[s] = struct{}{}
		}
	}
	if len(cfg.StateNames) > 0 {
		spec.names = make(map[S]string, len(cfg.StateNames))
		for state, name := range cfg.StateNames {
			if !utf8.ValidString(name) || strings.TrimSpace(name) == "" {
				return stateMachineSpec[S]{}, fmt.Errorf("%w: state name must be non-empty valid UTF-8", ErrInvalidOption)
			}
			spec.names[state] = name
		}
	}
	return spec, nil
}

// NewStateMachine validates cfg and constructs an immutable [StateMachine].
//
// It returns an error wrapping [ErrInvalidOption] if any state name is empty or
// invalid UTF-8, if the zero state is used without
// [StateMachineConfig.AllowUnspecified], if any state is marked both active and
// terminal, or if any terminal state has an outgoing transition.
func NewStateMachine[S comparable](cfg StateMachineConfig[S]) (*StateMachine[S], error) {
	spec, err := resolveStateMachineSpec(cfg)
	if err != nil {
		return nil, err
	}

	if err := validateStateMachineSpec(spec); err != nil {
		return nil, err
	}

	adj, known, err := buildStateMachineGraph(cfg.Transitions, spec)
	if err != nil {
		return nil, err
	}

	return &StateMachine[S]{
		transitions:      adj,
		known:            known,
		active:           spec.active,
		terminal:         spec.terminal,
		names:            spec.names,
		allowUnspecified: spec.allowUnspecified,
	}, nil
}

func validateStateMachineSpec[S comparable](spec stateMachineSpec[S]) error {
	var zero S
	if !spec.allowUnspecified {
		if _, ok := spec.active[zero]; ok {
			return fmt.Errorf("%w: unspecified zero state cannot be active without AllowUnspecified", ErrInvalidOption)
		}
		if _, ok := spec.terminal[zero]; ok {
			return fmt.Errorf("%w: unspecified zero state cannot be terminal without AllowUnspecified", ErrInvalidOption)
		}
	}

	for s := range spec.active {
		if _, ok := spec.terminal[s]; ok {
			return fmt.Errorf("%w: state %v cannot be both active and terminal", ErrInvalidOption, s)
		}
	}
	return nil
}

func buildStateMachineGraph[S comparable](transitions []Transition[S], spec stateMachineSpec[S]) (map[S]map[S]struct{}, map[S]struct{}, error) {
	var zero S
	adj := make(map[S]map[S]struct{}, len(transitions))
	known := make(map[S]struct{}, len(transitions)+len(spec.active)+len(spec.terminal))

	for s := range spec.active {
		known[s] = struct{}{}
	}
	for s := range spec.terminal {
		known[s] = struct{}{}
	}
	for s := range spec.names {
		if s != zero || spec.allowUnspecified {
			known[s] = struct{}{}
		}
	}

	for _, tr := range transitions {
		if !spec.allowUnspecified && (tr.From == zero || tr.To == zero) {
			return nil, nil, fmt.Errorf("%w: transition cannot reference unspecified zero state without AllowUnspecified", ErrInvalidOption)
		}
		if _, isTerm := spec.terminal[tr.From]; isTerm {
			return nil, nil, fmt.Errorf("%w: terminal state %v cannot have outgoing transitions", ErrInvalidOption, tr.From)
		}
		if adj[tr.From] == nil {
			adj[tr.From] = make(map[S]struct{})
		}
		adj[tr.From][tr.To] = struct{}{}
		known[tr.From] = struct{}{}
		known[tr.To] = struct{}{}
	}
	return adj, known, nil
}

// MustNewStateMachine calls [NewStateMachine] and panics if construction fails.
func MustNewStateMachine[S comparable](cfg StateMachineConfig[S]) *StateMachine[S] {
	m, err := NewStateMachine(cfg)
	if err != nil {
		panic(err)
	}
	return m
}

func (m *StateMachine[S]) stateName(state S) string {
	if m != nil {
		if name, ok := m.names[state]; ok {
			return name
		}
	}
	s := fmt.Sprint(state)
	if !utf8.ValidString(s) {
		return "UNKNOWN"
	}
	return s
}

// CanTransition reports whether a transition between the given source and target states is permitted by m.
// Returns false on a nil receiver.
func (m *StateMachine[S]) CanTransition(from, to S) bool {
	if m == nil {
		return false
	}
	targets, ok := m.transitions[from]
	if !ok {
		return false
	}
	_, allowed := targets[to]
	return allowed
}

// ValidateTransition checks whether a transition between the given source and target states is permitted by m.
//
// Disallowed transitions (including on a nil receiver) return an [*aipstatus.Error]
// with [aipstatus.CodeFailedPrecondition] wrapping [ErrInvalidStateTransition] and
// carrying "from_state" and "to_state" metadata.
func (m *StateMachine[S]) ValidateTransition(from, to S) error {
	if m.CanTransition(from, to) {
		return nil
	}
	fromName := m.stateName(from)
	toName := m.stateName(to)
	return preconditionError(
		ReasonInvalidStateTransition,
		ErrInvalidStateTransition,
		fromName,
		fmt.Sprintf("State transition from %s to %s is not allowed.", fromName, toName),
		map[string]string{
			"from_state": fromName,
			"to_state":   toName,
		},
	)
}

// IsActive reports whether state was registered as an active (transitional) state in m.
// Returns false on a nil receiver.
func (m *StateMachine[S]) IsActive(state S) bool {
	if m == nil {
		return false
	}
	_, ok := m.active[state]
	return ok
}

// IsResting reports whether state is a known state in m that is not marked active.
// Returns false on a nil receiver or for unknown states.
func (m *StateMachine[S]) IsResting(state S) bool {
	return m.IsKnown(state) && !m.IsActive(state)
}

// IsTerminal reports whether state was registered as a terminal state in m.
// Returns false on a nil receiver.
func (m *StateMachine[S]) IsTerminal(state S) bool {
	if m == nil {
		return false
	}
	_, ok := m.terminal[state]
	return ok
}

// IsKnown reports whether state appears in m's transitions, active set, terminal set, or
// registered names (excluding the zero state unless [StateMachineConfig.AllowUnspecified] was set).
// Returns false on a nil receiver.
func (m *StateMachine[S]) IsKnown(state S) bool {
	if m == nil {
		return false
	}
	_, ok := m.known[state]
	return ok
}

// ValidateOutput checks that state is a valid non-unspecified state known to m for
// returning in a resource response.
//
// Zero states (unless [StateMachineConfig.AllowUnspecified] was configured) fail with
// [aipstatus.CodeInvalidArgument] wrapping [ErrUnspecifiedState]. Unrecognized states
// (including any non-zero state on a nil receiver) fail with [aipstatus.CodeInvalidArgument]
// wrapping [ErrInvalidStateName].
func (m *StateMachine[S]) ValidateOutput(state S) error {
	var zero S
	if state == zero && (m == nil || !m.allowUnspecified) {
		return invalidArgError(
			ReasonUnspecifiedState,
			ErrUnspecifiedState,
			"Resource output state must not be unspecified.",
			nil,
		)
	}
	if !m.IsKnown(state) {
		name := m.stateName(state)
		return invalidArgError(
			ReasonInvalidStateName,
			ErrInvalidStateName,
			fmt.Sprintf("Resource output state %s is not recognized.", name),
			map[string]string{"state": name},
		)
	}
	return nil
}

// ValidateStateNotDirectlyWritable rejects non-zero state values on create or update
// requests because lifecycle state fields are output-only by default.
//
// Non-zero values fail with [aipstatus.CodeInvalidArgument] wrapping [ErrStateNotWritable].
func ValidateStateNotDirectlyWritable[S comparable](state S) error {
	var zero S
	if state != zero {
		return invalidArgError(
			ReasonStateNotWritable,
			ErrStateNotWritable,
			"State field is output-only and cannot be set directly.",
			nil,
		)
	}
	return nil
}

// StateNameValidator validates canonical UPPER_SNAKE_CASE state enum names.
// The zero value rejects "STATE_" prefixes and "UNSPECIFIED"/"*_UNSPECIFIED"
// names and is safe for concurrent use.
type StateNameValidator struct {
	// AllowStatePrefix permits state names beginning with "STATE_".
	AllowStatePrefix bool
	// AllowUnspecified permits "UNSPECIFIED" and "*_UNSPECIFIED" names.
	AllowUnspecified bool
}

// ValidateStateName validates that name is a canonical UPPER_SNAKE_CASE state
// identifier using the default [StateNameValidator].
func ValidateStateName(name string) error {
	return (StateNameValidator{}).Validate(name)
}

// Validate checks that name is a canonical UPPER_SNAKE_CASE state identifier.
//
// By default, "UNSPECIFIED" and "*_UNSPECIFIED" fail with [aipstatus.CodeInvalidArgument]
// wrapping [ErrUnspecifiedState] (unless [StateNameValidator.AllowUnspecified] is true), and
// non-unspecified names prefixed with "STATE_" fail with [ErrInvalidStateName] (unless
// [StateNameValidator.AllowStatePrefix] is true).
func (v StateNameValidator) Validate(name string) error {
	if !isUpperSnakeIdent(name) {
		return invalidArgError(
			ReasonInvalidStateName,
			ErrInvalidStateName,
			"State name must be a non-empty UPPER_SNAKE_CASE identifier.",
			nil,
		)
	}

	isUnspecified := name == "UNSPECIFIED" || strings.HasSuffix(name, "_UNSPECIFIED")
	if isUnspecified {
		if !v.AllowUnspecified {
			return invalidArgError(
				ReasonUnspecifiedState,
				ErrUnspecifiedState,
				"Unspecified state name is not allowed.",
				nil,
			)
		}
		return nil
	}

	if !v.AllowStatePrefix && strings.HasPrefix(name, "STATE_") {
		return invalidArgError(
			ReasonInvalidStateName,
			ErrInvalidStateName,
			"State name must not use the 'STATE_' prefix.",
			nil,
		)
	}

	return nil
}

func isUpperSnakeIdent(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	if s[0] < 'A' || s[0] > 'Z' {
		return false
	}
	if s[len(s)-1] == '_' {
		return false
	}
	prevUnderscore := false
	for i := 1; i < len(s); i++ {
		b := s[i]
		if b == '_' {
			if prevUnderscore {
				return false
			}
			prevUnderscore = true
			continue
		}
		prevUnderscore = false
		if (b < 'A' || b > 'Z') && (b < '0' || b > '9') {
			return false
		}
	}
	return true
}

// ReconcilingForSoftDelete reports whether a soft-deleted resource should expose
// reconciling=true while asynchronous cleanup work is in progress.
func ReconcilingForSoftDelete(state SoftDeleteState, working bool) bool {
	return state.IsDeleted() && working
}

const effectiveFieldPrefix = "effective_"

// EffectiveFieldName returns the canonical output-only effective field name ("effective_" + field)
// for a mutable lower_snake_case field name.
//
// Invalid identifiers and names already prefixed with "effective_" fail with
// [aipstatus.CodeInvalidArgument] wrapping [ErrInvalidEffectiveField].
func EffectiveFieldName(field string) (string, error) {
	if !isLowerSnakeIdent(field) || strings.HasPrefix(field, effectiveFieldPrefix) {
		return "", invalidArgError(
			ReasonInvalidEffectiveField,
			ErrInvalidEffectiveField,
			"Field name must be a non-empty lower_snake_case identifier without an 'effective_' prefix.",
			nil,
		)
	}
	return effectiveFieldPrefix + field, nil
}

// IsEffectiveFieldName reports whether name has the canonical "effective_<lower_snake_case>"
// form without a double "effective_effective_" prefix.
func IsEffectiveFieldName(name string) bool {
	suffix, ok := strings.CutPrefix(name, effectiveFieldPrefix)
	if !ok {
		return false
	}
	return isLowerSnakeIdent(suffix) && !strings.HasPrefix(suffix, effectiveFieldPrefix)
}

func isLowerSnakeIdent(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	if s[len(s)-1] == '_' {
		return false
	}
	prevUnderscore := false
	for i := 1; i < len(s); i++ {
		b := s[i]
		if b == '_' {
			if prevUnderscore {
				return false
			}
			prevUnderscore = true
			continue
		}
		prevUnderscore = false
		if (b < 'a' || b > 'z') && (b < '0' || b > '9') {
			return false
		}
	}
	return true
}
