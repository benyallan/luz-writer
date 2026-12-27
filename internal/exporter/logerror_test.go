package exporter

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

func TestFirstLogError(t *testing.T) {
	t.Parallel()
	full := "! LaTeX Error: File `" + strings.Repeat("a", texLogLine-len("! LaTeX Error: File `"))
	cases := []struct{ name, log, want string }{
		{"none", "This is LuaHBTeX\n(main.tex)\nWow! It works\n", ""},
		{"empty", "", ""},
		{"undefined command", "(x.sty)\n! Undefined control sequence.\nl.4 a \\foo\n         b\n", `Undefined control sequence: \foo`},
		{"undefined command in an argument", "! Undefined control sequence.\n<argument> \\my@cmd \n                x\nl.4 }\n", `Undefined control sequence: \my@cmd`},
		{"undefined symbol command", "! Undefined control sequence.\nl.4 \\?\n", `Undefined control sequence: \?`},
		{"no command in the context", "! Undefined control sequence.\n\n", "Undefined control sequence."},
		{"only the first", "! LaTeX Error: File `zz.sty' not found.\n\nType X\n! Emergency stop.\n", "LaTeX Error: File `zz.sty' not found."},
		{"package lines", "! Package geometry Error: One\n(geometry)                two\n(geometry)\n(geometry)                three.\n\nSee\n", "Package geometry Error: One two three."},
		{"broken line", full + "\nbbb.sty' not found.\n\n", strings.TrimPrefix(full, "! ") + "bbb.sty' not found."},
		{"broken early before an accent", "! Package x Error: " + strings.Repeat("a", 59) + "\nção.\n\n", "Package x Error: " + strings.Repeat("a", 59) + "ção."},
		{"a short line before an accent", "! Package x Error: " + strings.Repeat("a", 56) + "\nção.\n\n", "Package x Error: " + strings.Repeat("a", 56)},
		{"windows line ends", "x\r\n! Undefined control sequence.\r\nl.4 \\foo\r\n", `Undefined control sequence: \foo`},
		{"a frame of marks", "!!!!!!!!!!\n!\n! Real error.\n", "Real error."},
		{"ends at the error", "! Emergency stop.", "Emergency stop."},
		{"too long", "! Package x Error: a\n" + strings.Repeat("(x) "+strings.Repeat("é", 40)+"\n", 20), "Package x Error: a " + strings.Repeat(strings.Repeat("é", 40)+" ", 6) + strings.Repeat("é", 35) + "…"},
	}
	for _, c := range cases {
		if got := firstLogError(c.log); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTexErrorSmoke_NamesTheError(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to run the real TeX engines")
	}
	cache := smokeLuaCache(t)
	accents := "Título não encontrado na coleção: " + strings.Repeat("ação, coração, emoção, ", 6) + "fim"
	for _, engine := range []string{engines.EngineLuaLaTeX, engines.EngineXeLaTeX, engines.EnginePDFLaTeX} {
		for name, c := range map[string]struct{ tex, want string }{
			"command": {`\zzNoSuchCommand`, `Undefined control sequence: \zzNoSuchCommand`},
			"error":   {`\newcommand{\LaTeX}{x}`, `LaTeX Error: Command \LaTeX already defined.`},
			"accents": {`\errmessage{` + accents + `}`, accents + "."},
		} {
			if name == "accents" && engine == engines.EnginePDFLaTeX {
				continue // its log writes accents as ^^c3^^a7
			}
			t.Run(engine+"/"+name, func(t *testing.T) {
				bin, err := exec.LookPath(engine)
				if err != nil {
					t.Skipf("%s not installed", engine)
				}
				t.Parallel()
				s, _ := plProject(t, map[string]string{"preambles/custom.tex": plCustomPreamble + "\n" + c.tex + "\n"})
				p := plCustom(plProfile(plCompMerged))
				p.EngineID = engine
				res := NewPDFPipeline(PDFDeps{
					Workspace:    s,
					Solver:       coreSolver(t),
					Runner:       engines.ExecRunner{},
					EngineBinary: func(context.Context, string) (string, error) { return bin, nil },
					TexOptions:   TexRunOptions{LuaCache: cache},
				}).Run(context.Background(), p, nil)
				var te *TexError
				if !errors.As(res.Err, &te) || te.Diagnostic != c.want {
					t.Errorf("Err = %v, want the diagnostic %q", res.Err, c.want)
				}
			})
		}
	}
}
