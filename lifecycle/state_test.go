package lifecycle

import (
	"errors"
	"testing"
	"time"

	"github.com/AndreiCocan/aip/aipstatus"
)

type sampleState uint8

const (
	sampleUnspecified sampleState = iota
	sampleCreating
	sampleActive
	sampleDeleting
	sampleDeleted
	sampleUnknown
)

func buildSampleStateMachine(t *testing.T) *StateMachine[sampleState] {
	t.Helper()
	sm, err := NewStateMachine(StateMachineConfig[sampleState]{
		Transitions: []Transition[sampleState]{
			{From: sampleCreating, To: sampleActive},
			{From: sampleActive, To: sampleDeleting},
			{From: sampleDeleting, To: sampleDeleted},
		},
		ActiveStates:   []sampleState{sampleCreating, sampleDeleting},
		TerminalStates: []sampleState{sampleDeleted},
		StateNames: map[sampleState]string{
			sampleUnspecified: "STATE_UNSPECIFIED",
			sampleCreating:    "CREATING",
			sampleActive:      "ACTIVE",
			sampleDeleting:    "DELETING",
			sampleDeleted:     "DELETED",
		},
	})
	if err != nil {
		t.Fatalf("NewStateMachine() unexpected error: %v", err)
	}
	return sm
}

func TestNewStateMachineInvariants(t *testing.T) {
	t.Run("config_isolation", func(t *testing.T) {
		active := []sampleState{sampleCreating, sampleDeleting}
		names := map[sampleState]string{sampleCreating: "CREATING", sampleActive: "ACTIVE"}
		sm := MustNewStateMachine(StateMachineConfig[sampleState]{
			Transitions:    []Transition[sampleState]{{From: sampleCreating, To: sampleActive}},
			ActiveStates:   active,
			TerminalStates: []sampleState{sampleDeleted},
			StateNames:     names,
		})
		active[0] = sampleDeleted
		names[sampleCreating] = "MUTATED"

		if !sm.IsActive(sampleCreating) || !sm.IsActive(sampleDeleting) {
			t.Errorf("expected creating and deleting to be active")
		}
		if sm.IsActive(sampleDeleted) || !sm.IsTerminal(sampleDeleted) {
			t.Errorf("expected deleted to be terminal and not active")
		}
		if got := sm.stateName(sampleCreating); got != "CREATING" {
			t.Errorf("stateName(creating) = %q, want CREATING", got)
		}
	})

	tests := []struct {
		name string
		cfg  StateMachineConfig[sampleState]
	}{
		{
			name: "zero_state_in_transition_from",
			cfg:  StateMachineConfig[sampleState]{Transitions: []Transition[sampleState]{{From: sampleUnspecified, To: sampleActive}}},
		},
		{
			name: "zero_state_in_transition_to",
			cfg:  StateMachineConfig[sampleState]{Transitions: []Transition[sampleState]{{From: sampleActive, To: sampleUnspecified}}},
		},
		{
			name: "zero_state_in_active",
			cfg:  StateMachineConfig[sampleState]{ActiveStates: []sampleState{sampleUnspecified}},
		},
		{
			name: "zero_state_in_terminal",
			cfg:  StateMachineConfig[sampleState]{TerminalStates: []sampleState{sampleUnspecified}},
		},
		{
			name: "overlap_active_and_terminal",
			cfg: StateMachineConfig[sampleState]{
				ActiveStates:   []sampleState{sampleActive},
				TerminalStates: []sampleState{sampleActive},
			},
		},
		{
			name: "terminal_state_has_outgoing_transition",
			cfg: StateMachineConfig[sampleState]{
				Transitions:    []Transition[sampleState]{{From: sampleDeleted, To: sampleActive}},
				TerminalStates: []sampleState{sampleDeleted},
			},
		},
		{
			name: "empty_state_name",
			cfg:  StateMachineConfig[sampleState]{StateNames: map[sampleState]string{sampleActive: "  "}},
		},
		{
			name: "invalid_utf8_state_name",
			cfg:  StateMachineConfig[sampleState]{StateNames: map[sampleState]string{sampleActive: "\xff"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewStateMachine(tc.cfg); !errors.Is(err, ErrInvalidOption) {
				t.Fatalf("NewStateMachine() err = %v, want %v", err, ErrInvalidOption)
			}
		})
	}

	t.Run("must_new_panics_on_invalid_config", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatalf("MustNewStateMachine() did not panic on invalid config")
			}
		}()
		MustNewStateMachine(StateMachineConfig[sampleState]{
			Transitions: []Transition[sampleState]{{From: sampleUnspecified, To: sampleActive}},
		})
	})

	t.Run("allow_unspecified_state", func(t *testing.T) {
		sm, err := NewStateMachine(StateMachineConfig[sampleState]{
			Transitions:      []Transition[sampleState]{{From: sampleUnspecified, To: sampleActive}},
			AllowUnspecified: true,
			ActiveStates:     []sampleState{sampleUnspecified},
		})
		if err != nil {
			t.Fatalf("NewStateMachine(AllowUnspecified) unexpected error: %v", err)
		}
		if !sm.CanTransition(sampleUnspecified, sampleActive) {
			t.Errorf("CanTransition(unspecified, active) = false, want true")
		}
		if err := sm.ValidateOutput(sampleUnspecified); err != nil {
			t.Errorf("ValidateOutput(unspecified) unexpected error: %v", err)
		}
	})
}

func TestStateMachineMethodsAndNilSafety(t *testing.T) {
	sm := buildSampleStateMachine(t)

	if !sm.CanTransition(sampleCreating, sampleActive) {
		t.Errorf("CanTransition(creating, active) = false, want true")
	}
	if sm.CanTransition(sampleActive, sampleCreating) {
		t.Errorf("CanTransition(active, creating) = true, want false")
	}
	if err := sm.ValidateTransition(sampleCreating, sampleActive); err != nil {
		t.Errorf("ValidateTransition(creating, active) unexpected error: %v", err)
	}

	err := sm.ValidateTransition(sampleDeleted, sampleActive)
	assertStatusError(t, err, statusExpectation{
		code:   aipstatus.CodeFailedPrecondition,
		reason: ReasonInvalidStateTransition,
		cause:  ErrInvalidStateTransition,
		metadata: map[string]string{
			"from_state": "DELETED",
			"to_state":   "ACTIVE",
		},
	})

	if !sm.IsActive(sampleCreating) || sm.IsResting(sampleCreating) {
		t.Errorf("creating should be active and not resting")
	}
	if sm.IsActive(sampleActive) || !sm.IsResting(sampleActive) {
		t.Errorf("active should be resting and not active")
	}
	if !sm.IsTerminal(sampleDeleted) || !sm.IsResting(sampleDeleted) {
		t.Errorf("deleted should be terminal and resting")
	}
	if sm.IsKnown(sampleUnspecified) || sm.IsKnown(sampleUnknown) || sm.IsResting(sampleUnknown) {
		t.Errorf("unspecified and unknown states must not be known or resting")
	}

	if err := sm.ValidateOutput(sampleActive); err != nil {
		t.Errorf("ValidateOutput(active) unexpected error: %v", err)
	}
	assertStatusError(t, sm.ValidateOutput(sampleUnspecified), statusExpectation{
		code:   aipstatus.CodeInvalidArgument,
		reason: ReasonUnspecifiedState,
		cause:  ErrUnspecifiedState,
	})
	assertStatusError(t, sm.ValidateOutput(sampleUnknown), statusExpectation{
		code:     aipstatus.CodeInvalidArgument,
		reason:   ReasonInvalidStateName,
		cause:    ErrInvalidStateName,
		metadata: map[string]string{"state": "5"},
	})

	t.Run("nil_receiver_safe", func(t *testing.T) {
		var nilSM *StateMachine[sampleState]
		if nilSM.CanTransition(sampleCreating, sampleActive) {
			t.Errorf("nil.CanTransition() = true, want false")
		}
		if nilSM.IsActive(sampleCreating) || nilSM.IsResting(sampleActive) || nilSM.IsTerminal(sampleDeleted) || nilSM.IsKnown(sampleActive) {
			t.Errorf("nil receiver classification methods must all return false")
		}
		assertStatusError(t, nilSM.ValidateTransition(sampleCreating, sampleActive), statusExpectation{
			code:   aipstatus.CodeFailedPrecondition,
			reason: ReasonInvalidStateTransition,
			cause:  ErrInvalidStateTransition,
		})
		assertStatusError(t, nilSM.ValidateOutput(sampleUnspecified), statusExpectation{
			code:   aipstatus.CodeInvalidArgument,
			reason: ReasonUnspecifiedState,
			cause:  ErrUnspecifiedState,
		})
		assertStatusError(t, nilSM.ValidateOutput(sampleActive), statusExpectation{
			code:   aipstatus.CodeInvalidArgument,
			reason: ReasonInvalidStateName,
			cause:  ErrInvalidStateName,
		})
	})

	t.Run("invalid_utf8_string_state_sanitized", func(t *testing.T) {
		strSM := MustNewStateMachine(StateMachineConfig[string]{
			Transitions: []Transition[string]{{From: "A", To: "B"}},
		})
		err := strSM.ValidateTransition("\xff", "B")
		assertStatusError(t, err, statusExpectation{
			code:     aipstatus.CodeFailedPrecondition,
			reason:   ReasonInvalidStateTransition,
			cause:    ErrInvalidStateTransition,
			metadata: map[string]string{"from_state": "UNKNOWN", "to_state": "B"},
		})
	})
}

func TestValidateStateNotDirectlyWritable(t *testing.T) {
	if err := ValidateStateNotDirectlyWritable(sampleUnspecified); err != nil {
		t.Fatalf("ValidateStateNotDirectlyWritable(zero) unexpected error: %v", err)
	}
	assertStatusError(t, ValidateStateNotDirectlyWritable(sampleActive), statusExpectation{
		code:   aipstatus.CodeInvalidArgument,
		reason: ReasonStateNotWritable,
		cause:  ErrStateNotWritable,
	})
}

func TestValidateStateName(t *testing.T) {
	tests := []struct {
		name       string
		input      string
		validator  StateNameValidator
		wantStatus *statusExpectation
	}{
		{name: "valid_simple", input: "ACTIVE"},
		{name: "valid_with_underscore_and_digit", input: "PHASE_2_READY"},
		{
			name:  "unspecified_rejected_by_default",
			input: "UNSPECIFIED",
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonUnspecifiedState,
				cause:  ErrUnspecifiedState,
			},
		},
		{
			name:  "state_unspecified_rejected_by_default",
			input: "STATE_UNSPECIFIED",
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonUnspecifiedState,
				cause:  ErrUnspecifiedState,
			},
		},
		{
			name:      "state_unspecified_allowed_with_opt_out",
			input:     "STATE_UNSPECIFIED",
			validator: StateNameValidator{AllowUnspecified: true},
		},
		{
			name:  "state_prefix_rejected_by_default",
			input: "STATE_ACTIVE",
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidStateName,
				cause:  ErrInvalidStateName,
			},
		},
		{
			name:      "state_prefix_allowed_with_opt_out",
			input:     "STATE_ACTIVE",
			validator: StateNameValidator{AllowStatePrefix: true},
		},
		{
			name:  "lowercase_rejected",
			input: "active",
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidStateName,
				cause:  ErrInvalidStateName,
			},
		},
		{
			name:  "empty_rejected",
			input: "",
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidStateName,
				cause:  ErrInvalidStateName,
			},
		},
		{
			name:  "leading_digit_rejected",
			input: "1_ACTIVE",
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidStateName,
				cause:  ErrInvalidStateName,
			},
		},
		{
			name:  "trailing_underscore_rejected",
			input: "ACTIVE_",
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidStateName,
				cause:  ErrInvalidStateName,
			},
		},
		{
			name:  "double_underscore_rejected",
			input: "ACTIVE__NOW",
			wantStatus: &statusExpectation{
				code:   aipstatus.CodeInvalidArgument,
				reason: ReasonInvalidStateName,
				cause:  ErrInvalidStateName,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.validator.Validate(tc.input)
			if tc.wantStatus != nil {
				assertStatusError(t, err, *tc.wantStatus)
				return
			}
			if err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
		})
	}

	if err := ValidateStateName("ACTIVE"); err != nil {
		t.Fatalf("ValidateStateName(ACTIVE) unexpected error: %v", err)
	}
}

func TestReconciliationAndEffectiveFieldNames(t *testing.T) {
	deleted := SoftDeleteState{DeleteTime: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)}
	if ReconcilingForSoftDelete(SoftDeleteState{}, true) {
		t.Errorf("ReconcilingForSoftDelete(live, true) = true, want false")
	}
	if ReconcilingForSoftDelete(deleted, false) {
		t.Errorf("ReconcilingForSoftDelete(deleted, false) = true, want false")
	}
	if !ReconcilingForSoftDelete(deleted, true) {
		t.Errorf("ReconcilingForSoftDelete(deleted, true) = false, want true")
	}

	t.Run("effective_field_name", func(t *testing.T) {
		tests := []struct {
			field      string
			want       string
			wantStatus *statusExpectation
		}{
			{field: "ip_address", want: "effective_ip_address"},
			{field: "tier2", want: "effective_tier2"},
			{
				field: "effective_ip_address",
				wantStatus: &statusExpectation{
					code:   aipstatus.CodeInvalidArgument,
					reason: ReasonInvalidEffectiveField,
					cause:  ErrInvalidEffectiveField,
				},
			},
			{
				field: "IPAddress",
				wantStatus: &statusExpectation{
					code:   aipstatus.CodeInvalidArgument,
					reason: ReasonInvalidEffectiveField,
					cause:  ErrInvalidEffectiveField,
				},
			},
			{
				field: "",
				wantStatus: &statusExpectation{
					code:   aipstatus.CodeInvalidArgument,
					reason: ReasonInvalidEffectiveField,
					cause:  ErrInvalidEffectiveField,
				},
			},
			{
				field: "bad__name",
				wantStatus: &statusExpectation{
					code:   aipstatus.CodeInvalidArgument,
					reason: ReasonInvalidEffectiveField,
					cause:  ErrInvalidEffectiveField,
				},
			},
			{
				field: "bad_",
				wantStatus: &statusExpectation{
					code:   aipstatus.CodeInvalidArgument,
					reason: ReasonInvalidEffectiveField,
					cause:  ErrInvalidEffectiveField,
				},
			},
		}

		for _, tc := range tests {
			got, err := EffectiveFieldName(tc.field)
			if tc.wantStatus != nil {
				assertStatusError(t, err, *tc.wantStatus)
				continue
			}
			if err != nil {
				t.Fatalf("EffectiveFieldName(%q) unexpected error: %v", tc.field, err)
			}
			if got != tc.want {
				t.Errorf("EffectiveFieldName(%q) = %q, want %q", tc.field, got, tc.want)
			}
			if !IsEffectiveFieldName(got) {
				t.Errorf("IsEffectiveFieldName(%q) = false, want true", got)
			}
		}

		if IsEffectiveFieldName("ip_address") {
			t.Errorf("IsEffectiveFieldName(ip_address) = true, want false")
		}
		if IsEffectiveFieldName("effective_") {
			t.Errorf("IsEffectiveFieldName(effective_) = true, want false")
		}
		if IsEffectiveFieldName("effective_effective_ip") {
			t.Errorf("IsEffectiveFieldName(effective_effective_ip) = true, want false")
		}
		if IsEffectiveFieldName("effective_Bad") {
			t.Errorf("IsEffectiveFieldName(effective_Bad) = true, want false")
		}
	})
}

func BenchmarkStateMachineValidateTransition(b *testing.B) {
	sm := MustNewStateMachine(StateMachineConfig[sampleState]{
		Transitions: []Transition[sampleState]{
			{From: sampleCreating, To: sampleActive},
			{From: sampleActive, To: sampleDeleting},
			{From: sampleDeleting, To: sampleDeleted},
		},
		ActiveStates:   []sampleState{sampleCreating, sampleDeleting},
		TerminalStates: []sampleState{sampleDeleted},
	})

	b.ReportAllocs()
	for b.Loop() {
		if err := sm.ValidateTransition(sampleCreating, sampleActive); err != nil {
			b.Fatalf("unexpected error: %v", err)
		}
	}
}
