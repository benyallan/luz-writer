package preflight_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/preflight"
)

// proofOptionals is the number of random inputs of each later generator.
const proofOptionals = 200

// proofArgs are the starts of the braced groups that the proof puts around
// verbatim forms.
var proofArgs = []string{`\textbf{`, `\mbox{`, `\footnote{`, `\emph{`, `\section{`, `\parbox{5cm}{`, `{`, `{\small `, `\textbf{\mbox{a}`}

// proofInput returns a random document body with verbatim forms at any brace
// depth. Its probes are \pa to \pz, each used once.
func proofInput(r *rand.Rand) string {
	var b strings.Builder
	depth := 0
	probe := byte('a')
	put := func(s string) { b.WriteString(s) }
	run := func() {
		if probe <= 'z' {
			put(`\p` + string(probe) + " ")
			probe++
		}
	}
	for range 3 + r.IntN(8) {
		switch r.IntN(8) {
		case 0, 1:
			if depth < 3 {
				a := proofArgs[r.IntN(len(proofArgs))]
				put(a)
				depth++
			}
		case 2:
			if depth > 0 {
				put("}")
				depth--
			}
		case 3, 4, 5:
			d := string(`|+!/"`[r.IntN(5)])
			put([]string{`\verb`, `\verb*`, `\verb `, "\\verb\t"}[r.IntN(4)] + d)
			run()
			if r.IntN(3) == 0 {
				put(`\write-1{x}`)
			}
			run()
			if r.IntN(6) > 0 {
				put(d)
			}
			put(" ")
		case 6:
			env := []string{"verbatim", "verbatim*"}[r.IntN(2)]
			put("\n\\begin{" + env + "}\n")
			run()
			put("\n\\end{" + env + "}\n")
		default:
			put(" a ")
			run()
		}
	}
	put(strings.Repeat("}", depth))
	return b.String()
}

// proofOptional returns a random document body with verbatim forms in and after
// `[...]` (LW-322). Its probes are \pa to \pz, each used once.
func proofOptional(r *rand.Rand) string {
	var b strings.Builder
	probe := byte('a')
	run := func() string {
		if probe > 'z' {
			return ""
		}
		probe++
		return `\p` + string(probe-1) + " "
	}
	pick := func(s ...string) string { return s[r.IntN(len(s))] }
	form := func() string {
		d := pick("|", "+", "!")
		verb := pick(`\verb`, `\verb*`, `\verb`, `\verb*`, `\lstinline`, `\Verb`, `\mintinline{tex}`)
		body := pick("", "", "]", "[", "x")
		if strings.HasPrefix(verb, `\verb`) {
			body = pick("", "", "]", "[", "%", "]%", "{}")
		} else if r.IntN(3) == 0 {
			body = "%"
		}
		return verb + d + body + run() + d
	}
	for range 2 + r.IntN(4) {
		inner := pick("", "a ", "{b]} ", "[", run()) + form() + pick("", " ", run(), form(), "% c\n")
		sep := pick("", "", " ", "\n", "%\n")
		switch r.IntN(8) {
		case 0, 1:
			b.WriteString(`\begin{itemize}\item` + sep + "[" + inner + `] x \end{itemize}`)
		case 2:
			b.WriteString(`\parbox` + pick("", "[t]", "[t][1cm]") + sep + "[" + inner + "]{5cm}{x}")
		case 3:
			b.WriteString(`\twocolumn` + sep + "[" + pick("", "x\n\n") + inner + "]")
		case 4:
			b.WriteString(`\begin{thm}` + sep + "[" + inner + `]x\end{thm}`)
		case 5, 6: // plain text
			b.WriteString(pick(`\LaTeX`, `\textbf{a}`, "a", `\%`) + sep + "[" + inner + pick("]", "", "\n\n"))
		default:
			b.WriteString(form())
		}
		b.WriteString(" " + run())
	}
	return b.String()
}

// proofPercent returns a random document body with a percent sign in inline
// verbatim forms, at depth 0, in groups and in arguments (LW-349).
func proofPercent(r *rand.Rand) string {
	var b strings.Builder
	probe := byte('a')
	pick := func(s ...string) string { return s[r.IntN(len(s))] }
	run := func() string {
		probe++
		return `\p` + string(probe-1) + " "
	}
	for range 2 + r.IntN(4) {
		open, end := "", ""
		switch r.IntN(6) {
		case 0:
			open, end = pick("{", `{\small `, `{}{`, `a {{\bfseries `), "}"
			end = strings.Repeat("}", strings.Count(open, "{")-strings.Count(open, "}"))
		case 1:
			open, end = pick(`\textbf{`, `\textcolor{red}{`, `\mbox{`, `\parbox{5cm}{`, `{\textbf{a}`), pick("}", "\n}")
		}
		d := pick("|", "+", "!")
		form := pick(`\verb`, `\verb*`, `\lstinline`, `\lstinline[]`, `\Verb`, `\Verb*`, `\mintinline{tex}`, `\url`, `\path`, `\nolinkurl`)
		arg := pick("%", "50%", "%a", "a%b") + pick("", run()) + d
		if strings.HasSuffix(form, "url") || strings.Contains(form, "l") && !strings.Contains(form, "verb") && r.IntN(2) == 0 { // hyperref wants braces
			arg, d = pick("%", "50%", "{%}")+"}", "{"
		}
		// A comment before the argument, and a percent sign as the delimiter.
		comment := pick("", " ") + "% " + pick("c", "{", "}", `\begin{verbatim}`, `\verb|`, "|", run()) + "\n"
		switch {
		case r.IntN(3) > 0:
		case strings.HasPrefix(form, `\lstinline`):
			form += comment + pick("", comment, "["+comment+"]", comment+"["+comment+"]"+comment)
		case strings.HasPrefix(form, `\mint`):
			form = `\mintinline` + comment + "{tex}"
		case d != "{":
			d, arg = "%", pick("a", "a ", `\begin{verbatim}`)+"%"
		}
		b.WriteString(open + form + d + arg + pick("", " ", run()) + end + " " + run() + pick("", "", "% c\n", "\n"))
		if probe > 'u' {
			break
		}
	}
	return b.String()
}

// TestLex_TeXProof compares Lex with real engines (LW-117): every probe that
// TeX runs, also before it stops at an error, must be a Command of Lex. It
// needs pdflatex and lualatex and runs only with LUZ_TEX_PROOF=1.
func TestLex_TeXProof(t *testing.T) {
	if os.Getenv("LUZ_TEX_PROOF") != "1" {
		t.Skip("set LUZ_TEX_PROOF=1 to run the real-engine proof")
	}
	r := rand.New(rand.NewPCG(117, 1))
	inputs := []string{
		`\textbf{\verb|\pa|}`, `\mbox{\verb|\pa|}`, `\footnote{\verb|\pa|}`,
		`\textbf{\verb*|\pa|}`, `\textbf{\mbox{\verb+\pa+}}`,
	}
	for _, tt := range slices.Concat(optionalRuns, percentRuns) {
		inputs = append(inputs, tt.src)
	}
	fixed := len(inputs)
	for range 200 {
		inputs = append(inputs, proofInput(r))
	}
	r = rand.New(rand.NewPCG(322, 1))
	for range proofOptionals {
		inputs = append(inputs, proofOptional(r))
	}
	r = rand.New(rand.NewPCG(349, 1))
	for range proofOptionals {
		inputs = append(inputs, proofPercent(r))
	}
	ranRe := regexp.MustCompile(`PROBE-([a-z])`)
	var defs strings.Builder
	for c := 'a'; c <= 'z'; c++ {
		fmt.Fprintf(&defs, "\\def\\p%c{\\immediate\\write-1{PROBE-%c}}\n", c, c)
	}
	for _, engine := range []string{"pdflatex", "lualatex"} {
		if _, err := exec.LookPath(engine); err != nil {
			t.Errorf("%s not installed", engine)
			continue
		}
		for i, src := range inputs {
			t.Run(fmt.Sprintf("%s_%d", engine, i), func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				doc := "\\documentclass{article}\n\\usepackage{listings,fancyvrb}\n\\usepackage[draft]{minted}\n\\usepackage{hyperref,xcolor}\n\\newtheorem{thm}{T}\n" + defs.String() + "\\begin{document}\n" + src + "\n\\end{document}\n"
				if err := os.WriteFile(filepath.Join(dir, "main.tex"), []byte(doc), 0o600); err != nil {
					t.Fatal(err)
				}
				c := exec.Command(engine, "-no-shell-escape", "-interaction=nonstopmode", "-halt-on-error", "main.tex")
				c.Dir = dir
				_ = c.Run() // many inputs are errors on purpose; the log says what ran
				log, err := os.ReadFile(filepath.Join(dir, "main.log"))
				if err != nil {
					t.Fatal(err)
				}
				seen := commandSet(preflight.Lex(src))
				ran := ranRe.FindAllStringSubmatch(string(log), -1)
				for _, m := range ran {
					if !seen[`\p`+m[1]] {
						t.Errorf("TeX runs \\p%s, which Lex hides, in %q", m[1], src)
					}
				}
				if i < fixed && len(ran) == 0 {
					t.Errorf("no probe ran in %q", src)
				}
				t.Logf("%d probes ran", len(ran))
			})
		}
	}
}
