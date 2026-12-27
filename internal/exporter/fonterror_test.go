package exporter

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// The logs are the ones TeX Live 2023 writes.
func TestExplainFontError(t *testing.T) {
	t.Parallel()
	const long = "Zz A Very Long Font Name That Nobody Has Ever Installed On Any Computer Anywhere At All"
	font := func(name string) workspace.ExportProfile {
		p := plProfile(plCompMerged)
		p.PreambleValues = map[string]any{solver.CoreMainFontID: name}
		return p
	}
	cases := []struct {
		name string
		p    workspace.ExportProfile
		log  string
		want string // start of the diagnostic; "" when the error is not about a font
	}{
		{"xelatex", font("Zz Font"), "(x.sty)\n\n! Package fontspec Error: The font \"Zz Font\" cannot be found.\n\nFor help\n",
			`the main font "Zz Font" was not found.`},
		{"lualatex drops the spaces", font("Zz Font"), "! Package fontspec Error: The font \"ZzFont\" cannot be found.\n",
			`the main font "Zz Font" was not found.`},
		{"font file", font("nofile.otf"), "! Package fontspec Error: The font \"nofile\" cannot be found.\n",
			`the main font "nofile.otf" was not found.`},
		{"wrapped by xelatex", font(long), "! Package fontspec Error: The font \"Zz A Very Long Font Name That Nobody Has\n" +
			"(fontspec)                Ever Installed On Any Computer Anywhere At All\"\n(fontspec)                cannot be found.\n",
			`the main font "` + long + `" was not found.`},
		{"wrapped by lualatex", font(long), "! Package fontspec Error: The font\n(fontspec)               \n" +
			"\"ZzAVeryLongFontNameThatNobodyHasEverInstalledOnAnyComputerAnywhereAtAll\"\n(fontspec)                cannot be found.\n",
			`the main font "` + long + `" was not found.`},
		{"windows line ends", font("Zz"), "! Package fontspec Error: The font\r\n(fontspec)                \"Zz\" cannot be found.\r\n",
			`the main font "Zz" was not found.`},
		{"another font", font("TeX Gyre Pagella"), "! Package fontspec Error: The font \"Other\" cannot be found.\n",
			`the font "Other" was not found.`},
		{"custom preamble ignores the main font", plCustom(font("Zz")), "! Package fontspec Error: The font \"Zz\" cannot be found.\n",
			`the font "Zz" was not found.`},
		{"type 1 font", font("DejaVu Sans"), "! error:  (file /usr/share/texlive/fonts/type1/public/dejavu/DejaVuSa\nns.pfb) (cff): could not unders\ntand Type1 font: /usr\n",
			`the main font "DejaVu Sans" is not in a format this engine can use.`},
		{"type 1 font of a custom preamble", plCustom(font("Zz")), "(cff): could not understand Type1 font: /usr\n",
			"a font is not in a format this engine can use."},
		{"another error", font("Zz"), "! Undefined control sequence.\nl.3 \\foo\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cause := errors.New("exit status 1")
			in := &TexError{Pass: 1, Diagnostic: "the engine stopped with exit code 1", LogTail: "tail", Err: cause}
			got := explainFontError(in, c.log, c.p)
			if c.want == "" {
				if got != error(in) {
					t.Fatalf("got %v, want the same error", got)
				}
				return
			}
			var te *TexError
			if !errors.As(got, &te) || !strings.HasPrefix(te.Diagnostic, c.want) {
				t.Fatalf("got %v, want a diagnostic starting with %q", got, c.want)
			}
			if !errors.Is(got, ErrTexFont) || !errors.Is(got, ErrTexFailed) || !errors.Is(got, cause) || te.Pass != 1 || te.LogTail != "tail" {
				t.Errorf("the rest of the error changed: %+v", te)
			}
			if in.Kind != nil {
				t.Error("the original error was changed")
			}
		})
	}

	// A run stopped for another known reason keeps it, whatever the log holds.
	timeout := &TexError{Kind: ErrTexTimeout}
	if got := explainFontError(timeout, cases[0].log, cases[0].p); got != error(timeout) {
		t.Errorf("timeout: got %v", got)
	}
}

func TestPDFPipeline_NamesTheMissingMainFont(t *testing.T) {
	s, _ := plProject(t, nil)
	tex := &fakeTex{fail: func(string) (TexRunResult, error) {
		return TexRunResult{Log: "! Package fontspec Error: The font \"Zz\" cannot be found.\n"},
			&TexError{Pass: 1, Diagnostic: "the engine stopped with exit code 1"}
	}}
	p := plProfile(plCompMerged)
	p.PreambleValues = map[string]any{solver.CoreMainFontID: "Zz"}
	res := plPipeline(t, s, tex, 1).Run(context.Background(), p, nil)
	if !errors.Is(res.Err, ErrTexFont) || !strings.Contains(res.Err.Error(), `the main font "Zz" was not found`) {
		t.Errorf("Err = %v", res.Err)
	}
}

func TestMainFontSmoke_NotFound(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to run the real TeX engines")
	}
	cache := smokeLuaCache(t)
	for _, engine := range []string{engines.EngineLuaLaTeX, engines.EngineXeLaTeX} {
		for _, font := range []string{"Zz No Such Font", "Zz A Very Long Font Name That Nobody Has Ever Installed On Any Computer"} {
			t.Run(engine+"/"+font, func(t *testing.T) {
				bin, err := exec.LookPath(engine)
				if err != nil {
					t.Skipf("%s not installed", engine)
				}
				t.Parallel()
				s, _ := plProject(t, nil)
				p := plProfile(plCompMerged)
				p.EngineID = engine
				p.PreambleValues = map[string]any{solver.CoreMainFontID: font}
				res := NewPDFPipeline(PDFDeps{
					Workspace:    s,
					Solver:       coreSolver(t),
					Runner:       engines.ExecRunner{},
					EngineBinary: func(context.Context, string) (string, error) { return bin, nil },
					TexOptions:   TexRunOptions{LuaCache: cache},
				}).Run(context.Background(), p, nil)
				if want := `the main font "` + font + `" was not found`; !errors.Is(res.Err, ErrTexFont) || !strings.Contains(res.Err.Error(), want) {
					t.Errorf("Err = %v, want %q", res.Err, want)
				}
			})
		}
	}
}
