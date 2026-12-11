package preflight

import (
	"fmt"
	"strings"
)

// SyntaxRule is PF-SYN-003: it reports unbalanced braces and mismatched
// environments in TeX source, so the export stops before TeX does.
//
//   - a `}` with no open `{`: an error at the `}`;
//   - a `{` still open at the end of the source: an error at the `{`;
//   - `\begin{x}` ended by `\end{y}`: an error at the `\end`, naming both
//     environments and where `\begin{x}` is;
//   - `\end{y}` with no environment open: an error at the `\end`;
//   - `\begin{x}` still open at the end of the source: an error at the
//     `\begin`.
//
// Braces and environments are balanced separately, so an environment may
// open in one macro argument and close in another, as in
// `\newenvironment{x}{\begin{center}}{\end{center}}`.
//
// When `\end{y}` does not end the innermost environment, the innermost one
// gets the mismatch error. If y is open further out, every environment
// above it is closed too, and those between the innermost one and y are
// reported as never ended; otherwise only the innermost one is closed. So
// `\begin{a}...\end{b}` gives exactly one error, as TeX's own
// "\begin{a} ended by \end{b}" does.
//
// The source is read with Lex, so `%` comments, `\verb` and the bodies of
// verbatim and `comment` environments are ignored, `\{` and `\}` are
// control symbols rather than braces, and `^^7b` / `^^7d` are braces, as
// TeX reads them. An environment name is the literal text of the
// `{...}` argument of `\begin`/`\end` (control sequences included, so
// `\begin{#1}` matches `\end{#1}`), compared byte for byte. A name that
// holds a brace group or a comment, or is longer than maxEnvNameLen bytes,
// cannot be matched: such a `\begin` or `\end` is skipped, while its braces
// still count. `\begin` and `\end` without a braced argument are skipped
// too. The diagnostics are ordered by position.
type SyntaxRule struct{}

// synRuleCode is the code of SyntaxRule.
const synRuleCode = "PF-SYN-003"

// Code returns "PF-SYN-003".
func (SyntaxRule) Code() string { return synRuleCode }

// synEnv is an open `\begin{name}`.
type synEnv struct {
	name      string
	line, col int
}

// Check reports every unbalanced brace and environment in in.Source. The
// result is nil when the source is clean.
func (SyntaxRule) Check(in Input) []PreFlightDiagnostic {
	toks := Lex(in.Source)

	var out []PreFlightDiagnostic
	report := func(line, col int, msg, sugg string) {
		out = append(out, PreFlightDiagnostic{
			RuleCode:   synRuleCode,
			Severity:   SeverityError,
			FilePath:   in.FilePath,
			Line:       line,
			Column:     col,
			Message:    msg,
			Suggestion: sugg,
		})
	}
	unclosed := func(e synEnv) {
		report(e.line, e.col,
			fmt.Sprintf(`\begin{%s} is never ended`, e.name),
			fmt.Sprintf(`add \end{%s}`, e.name))
	}

	var groups []Token // open `{`
	var envs []synEnv  // open `\begin{name}`
	open := map[string]int{}
	pop := func() synEnv {
		e := envs[len(envs)-1]
		envs = envs[:len(envs)-1]
		open[e.name]--
		return e
	}

	for i, t := range toks {
		switch t.Kind {
		case BeginGroup:
			groups = append(groups, t)
		case EndGroup:
			if len(groups) == 0 {
				report(t.Line, t.Column,
					"unmatched } with no open {",
					`remove the }, or write \} for a literal brace`)
				continue
			}
			groups = groups[:len(groups)-1]
		case Command:
			if t.Value != `\begin` && t.Value != `\end` {
				continue
			}
			name, ok := envNameArg(toks, i+1)
			if !ok {
				continue
			}
			if t.Value == `\begin` {
				envs = append(envs, synEnv{name: name, line: t.Line, col: t.Column})
				open[name]++
				continue
			}
			if len(envs) == 0 {
				report(t.Line, t.Column,
					fmt.Sprintf(`\end{%s} has no matching \begin{%s}`, name, name),
					fmt.Sprintf(`remove \end{%s}, or add \begin{%s} before it`, name, name))
				continue
			}
			top := pop()
			if top.name == name {
				continue
			}
			report(t.Line, t.Column,
				fmt.Sprintf(`\begin{%s} (line %d, column %d) is ended by \end{%s}`, top.name, top.line, top.col, name),
				fmt.Sprintf(`\end{%s}`, top.name))
			if open[name] > 0 {
				for e := pop(); e.name != name; e = pop() {
					unclosed(e)
				}
			}
		}
	}
	for _, g := range groups {
		report(g.Line, g.Column,
			"unclosed { with no matching } before the end of the file",
			`add the matching }, or write \{ for a literal brace`)
	}
	for _, e := range envs {
		unclosed(e)
	}

	if len(out) == 0 {
		return nil
	}
	SortDiagnostics(out)
	return out
}

// envNameArg reads the `{name}` argument of a `\begin` or `\end` whose
// argument starts at toks[i]. Spaces, comments and at most one line break
// may come before it. The name is the source text of the Text and Command
// tokens inside the braces. ok is false when there is no braced argument,
// or it holds a brace group or a comment, or it is longer than
// maxEnvNameLen bytes. The lookahead is bounded, so the caller stays
// linear.
func envNameArg(toks []Token, i int) (name string, ok bool) {
	i, rest := skipArgSpace(toks, i, "")
	if rest != "" || i >= len(toks) || toks[i].Kind != BeginGroup {
		return "", false
	}
	var b strings.Builder
	for i++; i < len(toks); i++ {
		switch t := toks[i]; t.Kind {
		case Text, Command:
			if b.Len()+len(t.Value) > maxEnvNameLen {
				return "", false
			}
			b.WriteString(t.Value)
		case EndGroup:
			return b.String(), true
		default:
			return "", false
		}
	}
	return "", false
}
