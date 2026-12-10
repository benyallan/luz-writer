package texgen_test

// The annotation smoke test is in the external test package for the same
// reason as nodes_extra_smoke_test.go: solver imports texgen.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/solver"
)

// annotationPreamble is the real core preamble of a body with annotation
// layers: the smokePreamble options plus core.endnotes and core.marginnotes
// (the options the endnotes and marginnote features need, D-10), in catalog
// weight order. With both packages loaded the core.luz_macros fallbacks for
// \endnote and \marginnote never run.
func annotationPreamble(t *testing.T, engine string) string {
	t.Helper()
	ids := []string{solver.CoreXcolor, solver.CoreGraphicx, solver.CoreBooktabs, solver.CoreTabularx, solver.CoreUlem,
		solver.CoreLuzMacros, solver.CoreEndnotes, solver.CoreMarginnotes, solver.CoreHyperref}
	byID := map[string]solver.PreambleOption{}
	for _, o := range solver.CoreOptionsB() {
		byID[o.ID] = o
	}
	var b strings.Builder
	b.WriteString("\\documentclass{book}\n")
	for _, id := range ids {
		o, ok := byID[id]
		if !ok {
			t.Fatalf("catalog has no %s", id)
		}
		s, ok := o.EmitByEngine[engine]
		if !ok {
			s = o.EmitByEngine[solver.EmitFallbackEngine]
		}
		b.WriteString(s + "\n")
	}
	return b.String()
}

// TestAnnotationGoldens_TeXSmoke compiles every testdata/annotations golden
// with lualatex, followed by \theendnotes (placed by the assembler, LW-049).
// Opt-in:
//
//	LUZ_TEX_SMOKE=1 go test -run TeXSmoke ./internal/compiler/texgen/
func TestAnnotationGoldens_TeXSmoke(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to compile the goldens with lualatex")
	}
	bin, err := exec.LookPath("lualatex")
	if err != nil {
		t.Skip("lualatex not installed")
	}
	goldens, err := filepath.Glob(filepath.Join("testdata", "annotations", "*.golden"))
	if err != nil || len(goldens) == 0 {
		t.Fatalf("no goldens: %v", err)
	}
	preamble := annotationPreamble(t, "lualatex")
	for _, g := range goldens {
		name := strings.TrimSuffix(filepath.Base(g), ".golden")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(g)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			src := preamble + "\\begin{document}\n" + string(raw) + "\\theendnotes\n\\end{document}\n"
			if err := os.WriteFile(filepath.Join(dir, "main.tex"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			for pass := 1; pass <= 2; pass++ {
				cmd := exec.CommandContext(ctx, bin, "-interaction=nonstopmode", "-halt-on-error", "-no-shell-escape", "main.tex")
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("lualatex pass %d: %v\n%s", pass, err, tail(string(out), 40))
				}
			}
			log, _ := os.ReadFile(filepath.Join(dir, "main.log"))
			for _, bad := range []string{"Token not allowed in a PDF string", "Undefined control sequence", "There's no line here to end", "Float(s) lost", "Missing \\item"} {
				if strings.Contains(string(log), bad) {
					t.Errorf("log reports %q", bad)
				}
			}
			// Every \endnote must reach the endnotes file that \theendnotes
			// prints (endnotes.sty writes one \@doanenote per note).
			if want := strings.Count(string(raw), `\endnote{`); want > 0 {
				ent, err := os.ReadFile(filepath.Join(dir, "main.ent"))
				if got := strings.Count(string(ent), `\@doanenote`); err != nil || got != want {
					t.Errorf("endnotes file has %d notes, want %d (%v)", got, want, err)
				}
			}
		})
	}
}
