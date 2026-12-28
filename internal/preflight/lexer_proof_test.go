package preflight_test

import (
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/preflight"
)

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
	fixed := len(inputs)
	for range 200 {
		inputs = append(inputs, proofInput(r))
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
				doc := "\\documentclass{article}\n" + defs.String() + "\\begin{document}\n" + src + "\n\\end{document}\n"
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
