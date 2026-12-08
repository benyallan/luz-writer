package solver

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
)

// ErrPreambleConflict is the error the orchestrator (LW-038) wraps when a
// batch export must abort because stage 3 reported conflicts. Stage 3 itself
// never returns it: deciding between warning and aborting is not its job.
var ErrPreambleConflict = errors.New("preamble conflict")

// IssueOptionConflict: two active options conflict. OptionA is the lower ID,
// OptionB the higher one. Severity is SeverityConflict.
const IssueOptionConflict = "OPTION_CONFLICT"

// detectConflicts is solver stage 3 (specs/03 §4). For every unordered pair
// of active options A, B where B is in A.ConflictsWith or A is in
// B.ConflictsWith, it reports exactly one ValidationIssue with Severity
// SeverityConflict, Code IssueOptionConflict, OptionA=min(A,B) and
// OptionB=max(A,B):
//   - an option counts only when Active and not DisabledByEngine;
//   - a declaration on both sides, or a repeated entry, still yields one issue;
//   - an option that lists itself is ignored;
//   - IDs that have no state are ignored, and an option in st that is
//     missing from cat declares no conflicts (it can still be listed by one).
//
// st is not modified. Issues are sorted by (OptionA, OptionB), so the result
// depends only on the inputs.
func detectConflicts(cat map[string]PreambleOption, st map[string]*OptionState) []ValidationIssue {
	active := func(id string) bool {
		s, ok := st[id]
		return ok && s != nil && s.Active && !s.DisabledByEngine
	}

	type pair struct{ a, b string }
	seen := make(map[pair]struct{})
	var issues []ValidationIssue

	for id := range st {
		if !active(id) {
			continue
		}
		for _, other := range cat[id].ConflictsWith {
			if other == id || !active(other) {
				continue
			}
			p := pair{min(id, other), max(id, other)}
			if _, dup := seen[p]; dup {
				continue
			}
			seen[p] = struct{}{}
			issues = append(issues, ValidationIssue{
				Severity: SeverityConflict,
				Code:     IssueOptionConflict,
				Message:  fmt.Sprintf("option %q conflicts with option %q", p.a, p.b),
				OptionA:  p.a,
				OptionB:  p.b,
			})
		}
	}

	slices.SortFunc(issues, func(x, y ValidationIssue) int {
		return cmp.Or(
			cmp.Compare(x.OptionA, y.OptionA),
			cmp.Compare(x.OptionB, y.OptionB),
		)
	})
	return issues
}
