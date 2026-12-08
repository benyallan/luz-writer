package solver

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"testing"
)

// s3Opt builds a minimal toggle option "core.<name>" with the given default
// and conflicts (each also "core.<name>").
func s3Opt(name string, def any, conflicts ...string) PreambleOption {
	cs := make([]string, len(conflicts))
	for i, c := range conflicts {
		cs[i] = "core." + c
	}
	return PreambleOption{
		ID: "core." + name, Namespace: "core", Control: ControlToggle,
		DefaultValue: def, Weight: 500, ConflictsWith: cs,
		EmitByEngine: map[string]string{EmitFallbackEngine: "%"},
	}
}

// s3Setup indexes opts by ID and builds states as stage 1 would for an
// engine that disables nothing, using each option's DefaultValue.
func s3Setup(opts []PreambleOption) (map[string]PreambleOption, map[string]*OptionState) {
	cat := make(map[string]PreambleOption, len(opts))
	st := make(map[string]*OptionState, len(opts))
	for _, o := range opts {
		cat[o.ID] = o
		st[o.ID] = &OptionState{ID: o.ID, Value: o.DefaultValue, Active: isActiveValue(o.DefaultValue)}
	}
	return cat, st
}

// s3Disable marks st[id] as disabled by the engine, as stage 1 would.
func s3Disable(st map[string]*OptionState, id string) {
	st[id].DisabledByEngine = true
	st[id].Active = false
	st[id].DisabledReason = reasonExcludedEngine + "test"
}

// s3Pairs returns the (OptionA, OptionB) pairs of issues as short names,
// after checking that every issue is a well-formed conflict.
func s3Pairs(t *testing.T, issues []ValidationIssue) [][2]string {
	t.Helper()
	out := make([][2]string, 0, len(issues))
	for _, is := range issues {
		if is.Severity != SeverityConflict || is.Code != IssueOptionConflict {
			t.Errorf("issue %+v: want severity %q code %q", is, SeverityConflict, IssueOptionConflict)
		}
		if is.Message == "" {
			t.Errorf("issue %+v: empty message", is)
		}
		if is.OptionA >= is.OptionB {
			t.Errorf("issue %+v: OptionA must sort before OptionB", is)
		}
		out = append(out, [2]string{is.OptionA[len("core."):], is.OptionB[len("core."):]})
	}
	return out
}

func s3Want(t *testing.T, issues []ValidationIssue, want ...[2]string) {
	t.Helper()
	got := s3Pairs(t, issues)
	if len(want) == 0 {
		want = [][2]string{}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("conflict pairs:\n got  %v\n want %v", got, want)
	}
}

func TestSolver_Stage3_OneSidedDeclarationYieldsOneSortedIssue(t *testing.T) {
	t.Parallel()
	// Only the higher ID lists the lower one: OptionA must still be the lower.
	cat, st := s3Setup([]PreambleOption{
		s3Opt("alpha", true),
		s3Opt("zeta", true, "alpha"),
	})
	issues := detectConflicts(cat, st)
	s3Want(t, issues, [2]string{"alpha", "zeta"})
	want := ValidationIssue{
		Severity: SeverityConflict, Code: "OPTION_CONFLICT",
		Message: `option "core.alpha" conflicts with option "core.zeta"`,
		OptionA: "core.alpha", OptionB: "core.zeta",
	}
	if !reflect.DeepEqual(issues[0], want) {
		t.Errorf("issue:\n got  %+v\n want %+v", issues[0], want)
	}
}

func TestSolver_Stage3_MutualDeclarationYieldsOneIssue(t *testing.T) {
	t.Parallel()
	cat, st := s3Setup([]PreambleOption{
		s3Opt("a", true, "b"),
		s3Opt("b", true, "a"),
	})
	s3Want(t, detectConflicts(cat, st), [2]string{"a", "b"})
}

func TestSolver_Stage3_RepeatedEntryYieldsOneIssue(t *testing.T) {
	t.Parallel()
	cat, st := s3Setup([]PreambleOption{
		s3Opt("a", true, "b", "b", "b"),
		s3Opt("b", true, "a", "a"),
	})
	s3Want(t, detectConflicts(cat, st), [2]string{"a", "b"})
}

func TestSolver_Stage3_SelfConflictIgnored(t *testing.T) {
	t.Parallel()
	cat, st := s3Setup([]PreambleOption{
		s3Opt("a", true, "a"),
		s3Opt("b", true, "b", "a"),
	})
	s3Want(t, detectConflicts(cat, st), [2]string{"a", "b"})

	cat, st = s3Setup([]PreambleOption{s3Opt("solo", true, "solo")})
	s3Want(t, detectConflicts(cat, st))
}

func TestSolver_Stage3_InactiveOrDisabledNeverConflicts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		prepare func(st map[string]*OptionState)
		defA    any
		defB    any
	}{
		{name: "declarer inactive", defA: false, defB: true},
		{name: "target inactive", defA: true, defB: false},
		{name: "both inactive", defA: false, defB: false},
		{name: "declarer disabled by engine", defA: true, defB: true,
			prepare: func(st map[string]*OptionState) { s3Disable(st, "core.a") }},
		{name: "target disabled by engine", defA: true, defB: true,
			prepare: func(st map[string]*OptionState) { s3Disable(st, "core.b") }},
		{name: "disabled but Active left true", defA: true, defB: true,
			prepare: func(st map[string]*OptionState) { st["core.b"].DisabledByEngine = true }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cat, st := s3Setup([]PreambleOption{
				s3Opt("a", tc.defA, "b"),
				s3Opt("b", tc.defB, "a"),
			})
			if tc.prepare != nil {
				tc.prepare(st)
			}
			s3Want(t, detectConflicts(cat, st))
		})
	}
}

func TestSolver_Stage3_UnknownAndStatelessIDsIgnored(t *testing.T) {
	t.Parallel()
	cat, st := s3Setup([]PreambleOption{
		s3Opt("a", true, "ghost"),
		s3Opt("b", true),
	})
	// core.c has a state but no catalog entry: it declares nothing but can
	// still be the target of another option's conflict.
	st["core.c"] = &OptionState{ID: "core.c", Value: true, Active: true}
	cat["core.b"] = s3Opt("b", true, "c")
	// core.d is in the catalog but has no state.
	cat["core.d"] = s3Opt("d", true, "a")
	s3Want(t, detectConflicts(cat, st), [2]string{"b", "c"})
}

func TestSolver_Stage3_NoConflictsReturnsEmpty(t *testing.T) {
	t.Parallel()
	cat, st := s3Setup([]PreambleOption{s3Opt("a", true), s3Opt("b", true)})
	if got := detectConflicts(cat, st); len(got) != 0 {
		t.Errorf("got %v, want no issues", got)
	}
	if got := detectConflicts(nil, nil); len(got) != 0 {
		t.Errorf("nil inputs: got %v, want no issues", got)
	}
}

func TestSolver_Stage3_DoesNotMutateState(t *testing.T) {
	t.Parallel()
	cat, st := s3Setup([]PreambleOption{
		s3Opt("a", true, "b"),
		s3Opt("b", true),
		s3Opt("c", false, "a"),
	})
	before := make(map[string]OptionState, len(st))
	for id, s := range st {
		before[id] = *s
	}
	detectConflicts(cat, st)
	for id, s := range st {
		if !reflect.DeepEqual(*s, before[id]) {
			t.Errorf("state %s changed:\n got  %+v\n want %+v", id, *s, before[id])
		}
	}
}

func TestSolver_Stage3_SortedAndStableAcrossShuffledInputs(t *testing.T) {
	t.Parallel()
	base := []PreambleOption{
		s3Opt("m", true, "a", "z"),
		s3Opt("a", true, "b", "m"),
		s3Opt("z", true, "b"),
		s3Opt("b", true, "a"),
		s3Opt("q", false, "a", "b"), // inactive
		s3Opt("x", true, "q", "x"),  // inactive target, self
	}
	want := [][2]string{{"a", "b"}, {"a", "m"}, {"b", "z"}, {"m", "z"}}

	cat, st := s3Setup(base)
	reference := detectConflicts(cat, st)
	s3Want(t, reference, want...)

	rng := rand.New(rand.NewPCG(33, 3))
	for range 50 {
		opts := make([]PreambleOption, len(base))
		for i, o := range base {
			o.ConflictsWith = append([]string(nil), o.ConflictsWith...)
			rng.Shuffle(len(o.ConflictsWith), func(i, j int) {
				o.ConflictsWith[i], o.ConflictsWith[j] = o.ConflictsWith[j], o.ConflictsWith[i]
			})
			opts[i] = o
		}
		rng.Shuffle(len(opts), func(i, j int) { opts[i], opts[j] = opts[j], opts[i] })
		cat, st := s3Setup(opts)
		if got := detectConflicts(cat, st); !reflect.DeepEqual(got, reference) {
			t.Fatalf("shuffled input changed output:\n got  %+v\n want %+v", got, reference)
		}
	}
}

func TestSolver_Stage3_ErrPreambleConflictIsSentinel(t *testing.T) {
	t.Parallel()
	if ErrPreambleConflict.Error() != "preamble conflict" {
		t.Errorf("message = %q", ErrPreambleConflict.Error())
	}
	wrapped := errors.Join(errors.New("profile pdf"), ErrPreambleConflict)
	if !errors.Is(wrapped, ErrPreambleConflict) {
		t.Error("errors.Is must match a wrapped ErrPreambleConflict")
	}
}
