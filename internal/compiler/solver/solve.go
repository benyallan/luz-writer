package solver

import (
	"fmt"
	"slices"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// SolveMode says what the solver does when stage 3 finds conflicts.
type SolveMode int

const (
	// Interactive reports conflicts as issues and still renders the preamble
	// (the preamble editor UI).
	Interactive SolveMode = iota
	// Batch aborts with ErrPreambleConflict and renders nothing (export).
	Batch
)

// IssueInvalidValue: a user value does not fit its option's control (D-33
// normalisation). The option falls back to its DefaultValue. OptionA is the
// option. Severity is SeverityWarning.
const IssueInvalidValue = "INVALID_VALUE"

// SolveInput is the input of one solver run.
//
// EngineID is an engine of the registry; "" selects the default engine.
// UserValues are the persisted or edited option values; values of Hidden
// options are ignored (hidden options are driven only by their defaults,
// Forced, Requires and, for core.geometry, the export profile). Forced holds
// the options the document needs (DetectFeatures); a true entry activates the
// option before stage 2. Language is the project's defaultLanguage (BCP 47):
// it sets the default of core.babel (D-43), which a core.babel entry in
// UserValues still overrides; "" keeps the catalog default.
type SolveInput struct {
	EngineID   string
	UserValues map[string]any
	Forced     map[string]bool
	Mode       SolveMode
	Language   string
}

// SolveResult is the outcome of a solver run (D-06). Options, Issues and
// OrderedIDs are never nil, so they encode as JSON arrays.
type SolveResult struct {
	EngineID    string            `json:"engineId"`
	Options     []OptionState     `json:"options"`
	Issues      []ValidationIssue `json:"issues"`
	OrderedIDs  []string          `json:"orderedIds"`
	PreambleTex string            `json:"preambleTex"`
}

// Solver runs the four solver stages over a catalog and renders
// preamble.generated.tex. It holds no mutable state of its own and is safe
// for concurrent use.
type Solver struct {
	cat *Catalog
	reg *engines.Registry
}

// NewSolver returns a solver over cat and reg. A nil cat is an empty catalog
// and a nil reg is engines.DefaultRegistry().
func NewSolver(cat *Catalog, reg *engines.Registry) *Solver {
	if cat == nil {
		cat = NewCatalog()
	}
	if reg == nil {
		reg = engines.DefaultRegistry()
	}
	return &Solver{cat: cat, reg: reg}
}

// Solve runs stage 1 (engine filter), Forced activation, stage 2 (requires),
// stage 3 (conflicts) and stage 4 (topological order), then renders the
// preamble of the ordered active options (D-33). core.geometry stays at its
// default (inactive) because SolveInput carries no export profile; exports use
// SolveWithPageGeometry.
//
// Errors:
//   - an unknown EngineID wraps engines.ErrEngineNotFound;
//   - in Batch mode, a conflict returns an error wrapping ErrPreambleConflict
//     together with the result (options and issues, empty OrderedIDs and
//     PreambleTex);
//   - a dependency cycle returns an error wrapping
//     *ErrCyclicPreambleDependency together with the result (empty
//     OrderedIDs and PreambleTex);
//   - a template that fails to render wraps ErrRenderOption.
func (s *Solver) Solve(in SolveInput) (SolveResult, error) {
	return s.solve(in, nil)
}

// SolveWithPageGeometry is Solve for an export: the core.geometry value is
// computed from g with CoreAGeometryValue, which activates it. It is the only
// way a value reaches core.geometry; a core.geometry entry in UserValues is
// ignored like every other hidden option value. An invalid g returns the
// CoreAGeometryValue error (wrapping workspace.ErrInvalidPageGeometry).
func (s *Solver) SolveWithPageGeometry(in SolveInput, g workspace.PageGeometry) (SolveResult, error) {
	gv, err := CoreAGeometryValue(g)
	if err != nil {
		return emptyResult(in.EngineID), err
	}
	return s.solve(in, &gv)
}

func emptyResult(engineID string) SolveResult {
	return SolveResult{
		EngineID:   engineID,
		Options:    []OptionState{},
		Issues:     []ValidationIssue{},
		OrderedIDs: []string{},
	}
}

func (s *Solver) solve(in SolveInput, geometry *string) (SolveResult, error) {
	var (
		eng engines.Engine
		err error
	)
	if in.EngineID == "" {
		eng = s.reg.Default()
	} else if eng, err = s.reg.Get(in.EngineID); err != nil {
		return emptyResult(in.EngineID), fmt.Errorf("solver: %w", err)
	}
	res := emptyResult(eng.ID)

	opts := s.cat.All() // sorted by (Weight, ID): independent of registration order
	langIssues := applyLanguage(opts, in.Language)
	cat := make(map[string]PreambleOption, len(opts))
	for _, o := range opts {
		cat[o.ID] = o
	}

	user, issues := sanitizeUserValues(cat, in.UserValues)
	if _, chosen := user[CoreBabelID]; !chosen {
		issues = append(issues, langIssues...)
	}
	if geometry != nil {
		if _, ok := cat[CoreGeometryID]; ok {
			user[CoreGeometryID] = *geometry
		}
	}

	// Stage 1, then Forced (AST auto-activation) before stage 2.
	st := filterByEngine(eng, opts, user)
	applyForced(cat, st, in.Forced)

	issues = append(issues, resolveRequires(eng.ID, cat, st)...)
	conflicts := detectConflicts(cat, st)
	issues = append(issues, conflicts...)

	for _, o := range opts {
		res.Options = append(res.Options, *st[o.ID])
	}
	res.Issues = append(res.Issues, issues...)

	if in.Mode == Batch && len(conflicts) > 0 {
		return res, fmt.Errorf("solver: %w: %d conflicting option pair(s)", ErrPreambleConflict, len(conflicts))
	}

	var active []PreambleOption
	for _, o := range opts {
		if x := st[o.ID]; x.Active && !x.DisabledByEngine {
			active = append(active, o)
		}
	}
	order, err := topoOrder(active)
	if err != nil {
		return res, fmt.Errorf("solver: %w", err)
	}

	tex, err := renderPreamble(cat, st, order, eng.ID)
	if err != nil {
		return res, err
	}
	res.OrderedIDs = append(res.OrderedIDs, order...)
	res.PreambleTex = tex
	return res, nil
}

// sanitizeUserValues returns the user values stage 1 may use:
//   - values of IDs not in cat are dropped (stage 1 ignores them anyway);
//   - values of Hidden options are dropped, so a hand-edited project file
//     cannot reach a hidden template (e.g. inject keys into core.geometry);
//   - nil values are kept: they switch the option off;
//   - any other value must pass NormalizeValue, otherwise it is dropped (the
//     option keeps its DefaultValue) and an IssueInvalidValue warning is
//     reported.
//
// Issues are sorted by option ID.
func sanitizeUserValues(cat map[string]PreambleOption, in map[string]any) (map[string]any, []ValidationIssue) {
	ids := make([]string, 0, len(in))
	for id := range in {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	out := make(map[string]any, len(in))
	var issues []ValidationIssue
	for _, id := range ids {
		o, ok := cat[id]
		if !ok || o.Hidden {
			continue
		}
		v := in[id]
		if v != nil {
			if _, err := NormalizeValue(o, v); err != nil {
				issues = append(issues, ValidationIssue{
					Severity: SeverityWarning,
					Code:     IssueInvalidValue,
					Message:  fmt.Sprintf("option %q: invalid value %#v ignored, default used", id, v),
					OptionA:  id,
				})
				continue
			}
		}
		out[id] = copyValue(v)
	}
	return out, issues
}

// applyForced activates every option with a true Forced entry that is in the
// catalog and not disabled by the engine. A toggle gets Value=true; another
// control keeps its value when that is active, else takes a copy of its
// DefaultValue, and stays off when that is inactive too (there is nothing to
// render). Unknown IDs and false entries are ignored.
func applyForced(cat map[string]PreambleOption, st map[string]*OptionState, forced map[string]bool) {
	for id, on := range forced {
		s, ok := st[id]
		if !on || !ok || s.DisabledByEngine {
			continue
		}
		switch {
		case cat[id].Control == ControlToggle:
			s.Value = true
		case !isActiveValue(s.Value):
			def := cat[id].DefaultValue
			if !isActiveValue(def) {
				continue
			}
			s.Value = copyValue(def)
		}
		s.Active = true
	}
}
