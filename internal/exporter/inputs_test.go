package exporter

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/preflight"
)

// inputProject is a project whose custom preamble reads files outside assets/ (LW-158). png is
// the logo.
func inputProject(png string) map[string]string {
	return map[string]string{
		"preambles/custom.tex": "\\usepackage{graphicx}\n\\input{macros/style.tex}\n",
		"macros/style.tex":     "\\input{macros/deep}\n\\AtBeginDocument{\\luzlogo}\n",
		"macros/deep.tex":      "\\newcommand{\\luzlogo}{\\includegraphics[width=1cm]{logo.png}}\n",
		"logo.png":             png,
		"unused.tex":           "not referenced",
	}
}

var wantInputs = []string{"logo.png", "macros/deep.tex", "macros/style.tex"}

func TestPDFPipeline_PlacesTheFilesACustomPreambleReads(t *testing.T) {
	s, dir := plProject(t, inputProject("png"))
	tex := &fakeTex{}
	tex.seen = func(ws *BuildWorkspace) {
		for _, name := range wantInputs {
			p := filepath.Join(ws.Dir, filepath.FromSlash(name))
			if got, want := readFile(t, p), readFile(t, filepath.Join(dir, filepath.FromSlash(name))); got != want {
				t.Errorf("%s = %q, want %q", name, got, want)
			}
			if info, err := os.Lstat(p); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o222 != 0 {
				t.Errorf("%s: %v, %v; want a read-only regular file", name, info, err)
			}
		}
		if _, err := os.Lstat(filepath.Join(ws.Dir, "unused.tex")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("unused.tex: %v, want it left out", err)
		}
	}
	res := plPipeline(t, s, tex, 1).Run(context.Background(), plCustom(plProfile(plCompMerged)), nil)
	if res.Err != nil || len(tex.mains()) != 1 {
		t.Fatalf("Err = %v, runs %v", res.Err, tex.mains())
	}
}

// Lua in a file the preamble reads stops the export before TeX, as it does in the preamble, and
// so does reading as TeX a file placed as something else.
func TestPDFPipeline_UnsafeInputNeverRunsTeX(t *testing.T) {
	for name, edit := range map[string]map[string]string{
		"input":        {"macros/deep.tex": `\directlua{os.exit()}`},
		"image":        {"evil.pdf": `\directlua{os.exit()}`, "preambles/custom.tex": `\newcommand\x{\includegraphics{evil.pdf}}\InputIfFileExists{evil.pdf}{}{}`},
		"bibliography": {"evil.bib": `\directlua{os.exit()}`, "preambles/custom.tex": `\newcommand\x{\addbibresource{evil.bib}}\makeatletter\@@input evil.bib `},
	} {
		t.Run(name, func(t *testing.T) {
			files := inputProject("png")
			for k, v := range edit {
				files[k] = v
			}
			s, dir := plProject(t, files)
			tex := &fakeTex{}
			res := plPipeline(t, s, tex, 1).Run(context.Background(), plCustom(plProfile(plCompMerged)), nil)
			if !errors.Is(res.Err, ErrPreflightBlocked) || len(tex.mains()) != 0 || len(buildEntries(t, dir)) != 0 {
				t.Errorf("Err = %v, runs %v, build %v", res.Err, tex.mains(), buildEntries(t, dir))
			}
		})
	}
}

func TestTexBundle_HoldsTheFilesACustomPreambleReads(t *testing.T) {
	s, dir := plProject(t, inputProject("png"))
	res := tbPipeline(t, s).Run(context.Background(), plCustom(tbProfile(plCompMerged, "exports/custom.zip")), nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	names, _ := zipEntries(t, filepath.Join(dir, "exports", "custom.zip"))
	want := append([]string{"custom.tex", "main.tex"}, wantInputs...)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Errorf("entries = %v, want %v", names, want)
	}
}

// An image used both by a node and by the preamble is written once, in the bundle of a unit that
// uses it and in the bundle of one that does not.
func TestBundleFiles_InputThatIsAlsoAnAsset(t *testing.T) {
	t.Parallel()
	asm := &TexAssembly{
		PreambleFile: "custom.tex",
		Assets:       []string{"assets/a.png"},
		Inputs:       []preflight.TexInput{{Path: "assets/a.png"}},
	}
	for _, assets := range [][]string{asm.Assets, nil} {
		files, err := bundleFiles(TexUnit{FileName: "main.tex"}, asm, assets)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 3 || files[0].name != "assets/a.png" || files[0].asset != "assets/a.png" {
			t.Errorf("assets %v: files = %+v", assets, files)
		}
	}
	asm.Inputs = []preflight.TexInput{{Path: "Main.tex", TeX: true}}
	if _, err := bundleFiles(TexUnit{FileName: "main.tex"}, asm, nil); !errors.Is(err, ErrInvalidAssembly) {
		t.Errorf("clash: err = %v, want ErrInvalidAssembly", err)
	}
}

func TestBuildWorkspace_PlaceInputsStaysInside(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	root := filepath.Join(parent, "book")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(parent, "secret.tex"), "secret")
	writeTestFile(t, filepath.Join(root, "ok.tex"), "ok")
	bad := []string{"../secret.tex", filepath.ToSlash(filepath.Join(parent, "secret.tex")), "a/../ok.tex"}
	if runtime.GOOS != "windows" {
		plSymlink(t, filepath.Join(parent, "secret.tex"), filepath.Join(root, "link.tex"))
		bad = append(bad, "link.tex")
	}
	ws, err := NewBuildWorkspace(root, "p")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Cleanup() })
	for _, rel := range bad {
		err := ws.PlaceInputs(root, []preflight.TexInput{{Path: "ok.tex"}, {Path: rel}})
		if !errors.Is(err, fsutil.ErrPathTraversal) {
			t.Errorf("%s: err = %v, want ErrPathTraversal", rel, err)
		}
		if ents, _ := os.ReadDir(ws.Dir); len(ents) != 0 {
			t.Errorf("%s: placed %v before the refusal", rel, ents)
		}
	}
	if err := ws.WriteFile("ok.tex", []byte("generated")); err != nil {
		t.Fatal(err)
	}
	if err := ws.PlaceInputs(root, []preflight.TexInput{{Path: "ok.tex", TeX: true}}); !errors.Is(err, fs.ErrExist) {
		t.Errorf("existing entry: err = %v, want ErrExist", err)
	}
	if got := readFile(t, filepath.Join(ws.Dir, "ok.tex")); got != "generated" {
		t.Errorf("existing entry changed to %q", got)
	}
}

// The acceptance of LW-158: such a profile compiles to a PDF, and its bundle compiles outside the
// app.
func TestPreambleInputsSmoke_Lualatex(t *testing.T) {
	bin := texSmoke(t, "lualatex")
	s, _ := plProject(t, inputProject(string(tinyPNG(t))))
	pp := NewPDFPipeline(PDFDeps{
		Workspace:      s,
		Solver:         coreSolver(t),
		Runner:         engines.ExecRunner{},
		EngineBinary:   func(context.Context, string) (string, error) { return bin, nil },
		TexOptions:     TexRunOptions{LuaCache: smokeLuaCache(t)},
		TrustConfirmed: func(string) bool { return true },
	})
	for _, p := range []workspace.ExportProfile{plCustom(plProfile(plCompMerged)), plCustom(plSplit(plProfile(plCompSplit)))} {
		if res := pp.Run(context.Background(), p, nil); res.Err != nil {
			t.Fatalf("Err = %v\npreflight: %+v", res.Err, res.Preflight.Diagnostics)
		}
	}

	res := tbPipeline(t, s).Run(context.Background(), plCustom(tbProfile(plCompMerged, "exports/custom.zip")), nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	out := t.TempDir()
	tbUnzip(t, res.Artifacts[0].OutputPath, out)
	cmd := exec.Command(bin, "-no-shell-escape", "-interaction=nonstopmode", "-halt-on-error", "main.tex")
	cmd.Dir = out
	cmd.Env = append(os.Environ(), "TEXMFVAR="+filepath.Join(out, ".texmf-var"))
	if b, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(b), "logo.png") {
		t.Fatalf("lualatex: %v\n%s", err, tail(string(b), 3000))
	}
}

// The acceptance of LW-295: a preamble split with the import package compiles, and the files find
// their neighbours.
func TestPreambleImportSmoke_Lualatex(t *testing.T) {
	bin := texSmoke(t, "lualatex")
	png := string(tinyPNG(t))
	s, _ := plProject(t, map[string]string{
		"preambles/custom.tex": "\\usepackage{graphicx,import}\n\\import{macros/}{style}\n",
		"macros/style.tex":     "\\subimport{deep/}{logo}\n\\input{near}\n\\AtBeginDocument{\\usebox\\luzouter\\usebox\\luzlogo}\n",
		"macros/near.tex":      "\\newsavebox\\luzouter\\sbox\\luzouter{\\includegraphics[width=1cm]{outer}}\n",
		"macros/outer.png":     png,
		"macros/deep/logo.tex": "\\newsavebox\\luzlogo\\sbox\\luzlogo{\\includegraphics[width=1cm]{logo}}\n",
		"macros/deep/logo.png": png,
	})
	res := NewPDFPipeline(PDFDeps{
		Workspace:      s,
		Solver:         coreSolver(t),
		Runner:         engines.ExecRunner{},
		EngineBinary:   func(context.Context, string) (string, error) { return bin, nil },
		TexOptions:     TexRunOptions{LuaCache: smokeLuaCache(t)},
		TrustConfirmed: func(string) bool { return true },
	}).Run(context.Background(), plCustom(plProfile(plCompMerged)), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v\npreflight: %+v", res.Err, res.Preflight.Diagnostics)
	}
}
