package texgen_test

// The lualatex smoke test lives in the external test package: it builds the
// preamble from the solver catalog, and solver imports texgen (LW-038
// render.go), so an in-package test importing solver would be an import cycle.

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/solver"
)

// --- TeX smoke test -----------------------------------------------------------

// smokePreamble is the real core preamble for a body using every feature:
// the EmitByEngine strings of the solver catalog for xcolor, graphicx,
// booktabs, tabularx, ulem, luz_macros and hyperref, in catalog weight order.
func smokePreamble(t *testing.T, engine string) string {
	t.Helper()
	ids := []string{solver.CoreXcolor, solver.CoreGraphicx, solver.CoreBooktabs, solver.CoreTabularx, solver.CoreUlem, solver.CoreLuzMacros, solver.CoreHyperref}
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

var includeGraphicsRE = regexp.MustCompile(`\\includegraphics\[[^]]*\]\{([^}]*)\}`)

// TestExtraGoldens_TeXSmoke compiles every testdata/extra golden in a book
// document whose preamble is the real core catalog. Opt-in:
//
//	LUZ_TEX_SMOKE=1 go test -run TeXSmoke ./internal/compiler/texgen/
func TestExtraGoldens_TeXSmoke(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to compile the goldens with lualatex")
	}
	bin, err := exec.LookPath("lualatex")
	if err != nil {
		t.Skip("lualatex not installed")
	}
	goldens, err := filepath.Glob(filepath.Join("testdata", "extra", "*.golden"))
	if err != nil || len(goldens) == 0 {
		t.Fatalf("no goldens: %v", err)
	}
	preamble := smokePreamble(t, "lualatex")
	for _, g := range goldens {
		name := strings.TrimSuffix(filepath.Base(g), ".golden")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(g)
			if err != nil {
				t.Fatal(err)
			}
			body := string(raw)
			dir := t.TempDir()
			for _, m := range includeGraphicsRE.FindAllStringSubmatch(body, -1) {
				writeTestPNG(t, filepath.Join(dir, filepath.FromSlash(m[1])))
			}
			// Sectioning commands below chapter need a chapter to hang on
			// for the book class; the body is compiled as is.
			src := preamble + "\\begin{document}\n" + body + "\\end{document}\n"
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
			bads := []string{"Token not allowed in a PDF string", "Undefined control sequence", "There's no line here to end"}
			if strings.HasPrefix(name, "table-") {
				bads = append(bads, "Overfull \\hbox") // the table runs into the margin (LW-266)
			}
			for _, bad := range bads {
				if strings.Contains(string(log), bad) {
					t.Errorf("log reports %q", bad)
				}
			}
		})
	}
}

func writeTestPNG(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for x := range 8 {
		for y := range 6 {
			img.Set(x, y, color.RGBA{R: 200, G: uint8(30 * y), B: 40, A: 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func tail(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
