package preflight

import (
	"fmt"
	"strings"
)

// PackageOrderRule is PF-ORD-002: it reports package loading mistakes in a
// custom preamble.
//
//   - hyperref loaded before float, geometry, setspace or titlesec: a
//     warning at the load of the later package, because hyperref patches
//     commands those packages redefine and must come after them;
//   - cleveref loaded before hyperref: an error at the load of hyperref,
//     because cleveref must be loaded after hyperref to work at all;
//   - ulem loaded without the normalem option: a warning, because ulem
//     otherwise turns every \emph into an underline.
//
// Both `\usepackage` and `\RequirePackage` count as loads, and a
// comma-separated list `\usepackage[opts]{a,b}` loads its packages in list
// order. Only the first load of a package matters, as LaTeX ignores later
// ones. The source is read with Lex, so loads inside `%` comments and
// verbatim material are ignored, and so are loads inside the body of a
// `comment` environment, which is never read by TeX. The diagnostics are
// ordered by position; at one position (a package list) the hyperref
// warnings come first, in the order float, geometry, setspace, titlesec,
// then the cleveref error, then the ulem warning.
type PackageOrderRule struct{}

// ordRuleCode is the code of PackageOrderRule.
const ordRuleCode = "PF-ORD-002"

// ordUlemSuggestion is the suggestion for ulem without normalem (card
// contract).
const ordUlemSuggestion = `\usepackage[normalem]{ulem}`

// ordBeforeHyperref are the packages that must be loaded before hyperref,
// in the order their diagnostics are built.
var ordBeforeHyperref = []string{"float", "geometry", "setspace", "titlesec"}

// Code returns "PF-ORD-002".
func (PackageOrderRule) Code() string { return ordRuleCode }

// pkgLoad is the first load of one package.
type pkgLoad struct {
	seq       int // load order across the whole source
	line, col int // position of the loading command
	opts      string
}

// Check reports every package ordering mistake in in.Source. The result is
// nil when the source is clean.
func (PackageOrderRule) Check(in Input) []PreFlightDiagnostic {
	loads := firstPackageLoads(Lex(in.Source), in.EngineID)

	var out []PreFlightDiagnostic
	report := func(sev DiagnosticSeverity, at pkgLoad, msg, sugg string) {
		out = append(out, PreFlightDiagnostic{
			RuleCode:   ordRuleCode,
			Severity:   sev,
			FilePath:   in.FilePath,
			Line:       at.line,
			Column:     at.col,
			Message:    msg,
			Suggestion: sugg,
		})
	}

	if h, ok := loads["hyperref"]; ok {
		for _, name := range ordBeforeHyperref {
			if p, ok := loads[name]; ok && p.seq > h.seq {
				report(SeverityWarning, p,
					fmt.Sprintf("package %s is loaded after hyperref; hyperref should be loaded after it", name),
					fmt.Sprintf("load %s before hyperref", name))
			}
		}
		if c, ok := loads["cleveref"]; ok && c.seq < h.seq {
			report(SeverityError, h,
				"package hyperref is loaded after cleveref; cleveref must be loaded after hyperref",
				"load cleveref after hyperref")
		}
	}
	if u, ok := loads["ulem"]; ok && !hasOption(u.opts, "normalem") {
		report(SeverityWarning, u,
			"package ulem is loaded without the normalem option, so it underlines every \\emph",
			ordUlemSuggestion)
	}

	if len(out) == 0 {
		return nil
	}
	SortDiagnostics(out)
	return out
}

// firstPackageLoads returns the first `\usepackage` / `\RequirePackage`
// load of every package in toks, skipping the bodies of `comment`
// environments. Loads whose package list is not literal text are ignored.
func firstPackageLoads(toks []Token, engineID string) map[string]pkgLoad {
	loads := map[string]pkgLoad{}
	seq := 0
	inComment := false
	for i, t := range toks {
		if t.Kind != Command {
			continue
		}
		switch t.Value {
		case `\begin`, `\end`:
			if _, names, ok := packageArgs(toks, i+1, engineID); ok && len(names) == 1 && names[0] == "comment" {
				inComment = t.Value == `\begin`
			}
		case `\usepackage`, `\RequirePackage`:
			if inComment {
				continue
			}
			opts, names, ok := packageArgs(toks, i+1, engineID)
			if !ok {
				continue
			}
			for _, name := range names {
				seq++
				if _, seen := loads[name]; !seen {
					loads[name] = pkgLoad{seq: seq, line: t.Line, col: t.Column, opts: opts}
				}
			}
		}
	}
	return loads
}

// hasOption reports whether the comma-separated option list opts contains
// want (surrounding spaces ignored).
func hasOption(opts, want string) bool {
	for _, o := range strings.Split(opts, ",") {
		if strings.TrimSpace(o) == want {
			return true
		}
	}
	return false
}
