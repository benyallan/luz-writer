package preflight

import (
	"cmp"
	"slices"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// Input is the material a Rule analyzes.
//
// Later rules extend it (AST documents, composition scope); the fields below
// are the ones shared by every rule.
type Input struct {
	// EngineID is the TeX engine of the profile being checked
	// ("lualatex", "xelatex" or "pdflatex").
	EngineID string
	// FilePath is the project-relative path reported in diagnostics.
	FilePath string
	// Source is the TeX source to analyze.
	Source string
	// SearchDirs are the project folders, besides the project directory, where TeX also looks for
	// the files that Source names: those of the import package (see TexInput.Dirs).
	SearchDirs []string
	// files looks up the project files for a whole run. A rule makes its own when it is nil.
	files *assetResolver
	// ProjectRoot is the absolute project directory, used to resolve and
	// confine referenced files.
	ProjectRoot string
	// Docs are the AST documents in the scope being checked (rules that
	// read the project content, such as PF-AST-004, walk them).
	Docs []ast.Document
	// ScopeNodeIDs are the ids of the nodes compiled into the artifact being
	// checked: the whole composition when merged, one root's subtree for
	// each split_per_node unit. PF-REF-005 treats Docs outside this set as
	// excluded from the composition; nil means every document in Docs is
	// in scope.
	ScopeNodeIDs []string
	// TeX is true when the profile goes through TeX (pdf, tex-bundle).
	TeX bool
	// CustomPreamble is true when the author's own TeX file is the preamble (custom_file).
	CustomPreamble bool
}

// Rule is one preflight check (PF-*). Implementations must be pure,
// deterministic and safe for concurrent use.
type Rule interface {
	// Code returns the rule code, e.g. "PF-SYN-003".
	Code() string
	// Check analyzes in and returns its findings (nil when clean).
	Check(in Input) []PreFlightDiagnostic
}

// SortDiagnostics orders d in place by FilePath, Line, Column and RuleCode.
// The sort is stable: diagnostics equal on all four keys keep their
// relative order.
func SortDiagnostics(d []PreFlightDiagnostic) {
	slices.SortStableFunc(d, func(a, b PreFlightDiagnostic) int {
		return cmp.Or(
			cmp.Compare(a.FilePath, b.FilePath),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Column, b.Column),
			cmp.Compare(a.RuleCode, b.RuleCode),
		)
	})
}
