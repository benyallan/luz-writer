package exporter

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/compiler/texgen"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

var updateAssemble = flag.Bool("update", false, "rewrite testdata/assemble/*.golden from the current output")

// *workspace.DocStore is the production DocLoader.
var _ DocLoader = (*wsvc.DocStore)(nil)

const (
	idOne   = "01J0000000000000000000000A"
	idChild = "01J0000000000000000000000B"
	idImage = "01J0000000000000000000000C"
	idThree = "01J0000000000000000000000D"
	layerEd = "editor"
	layerRs = "research"
)

// --- fixtures ---------------------------------------------------------------

func txtN(s string, marks ...ast.Mark) ast.Node {
	return ast.Node{Type: ast.NodeText, Text: s, Marks: marks}
}

func paraN(attrs map[string]any, inl ...ast.Node) ast.Node {
	return ast.Node{Type: ast.NodeParagraph, Attrs: attrs, Content: inl}
}

func anchorN(id string) ast.Node {
	return ast.Node{Type: ast.NodeAnnotationAnchor, Attrs: map[string]any{"id": id}}
}

func comment(id, layer, anchor, body string) ast.Annotation {
	return ast.Annotation{ID: id, Layer: layer, AnchorID: anchor, AuthorType: ast.AuthorTypeUser, AuthorID: "u1", Kind: ast.KindComment, Body: body}
}

func docN(id string, anns []ast.Annotation, blocks ...ast.Node) ast.NodeDocument {
	return ast.NodeDocument{SchemaVersion: ast.SchemaVersion, NodeID: id, Doc: ast.Node{Type: ast.NodeDoc, Content: blocks}, Annotations: anns}
}

// fixtureDocs: a chapter with an endnote (layer editor) and an underline; a child node
// whose chapter shifts to a section, with a margin note (layer research) in a table cell;
// an image node; and a plain third root.
func fixtureDocs() map[string]ast.NodeDocument {
	chapter := map[string]any{ast.AttrRole: ast.RoleChapter}
	return map[string]ast.NodeDocument{
		idOne: docN(idOne, []ast.Annotation{comment("A01", layerEd, "E1", "An endnote.")},
			paraN(chapter, txtN("Chapter one")),
			paraN(nil, txtN("Body"), anchorN("E1"), txtN(" and "), txtN("underlined", ast.Mark{Type: ast.MarkUnderline}), txtN(" text.")),
		),
		idChild: docN(idChild, []ast.Annotation{comment("A02", layerRs, "M1", "A margin note.")},
			paraN(chapter, txtN("Child chapter")),
			ast.Node{Type: ast.NodeTable, Content: []ast.Node{
				{Type: ast.NodeTableRow, Content: []ast.Node{{Type: ast.NodeTableHeader, Content: []ast.Node{paraN(nil, txtN("Head"))}}}},
				{Type: ast.NodeTableRow, Content: []ast.Node{{Type: ast.NodeTableCell, Content: []ast.Node{paraN(nil, txtN("Cell"), anchorN("M1"))}}}},
			}},
		),
		idImage: docN(idImage, nil,
			paraN(chapter, txtN("Pictures")),
			ast.Node{Type: ast.NodeBookImage, Attrs: map[string]any{"assetPath": "assets/img.png", "caption": "A dot", "widthPercent": 10}},
			paraN(nil, txtN(`Specials \ { } $ & # ^ _ % ~ stay text.`)),
		),
		idThree: docN(idThree, nil,
			paraN(chapter, txtN("Three")),
			paraN(nil, txtN("Last root.")),
		),
	}
}

type fakeLoader struct {
	docs  map[string]ast.NodeDocument
	calls map[string]int
}

func newFakeLoader() *fakeLoader {
	return &fakeLoader{docs: fixtureDocs(), calls: map[string]int{}}
}

func (f *fakeLoader) Load(id string) (ast.NodeDocument, error) {
	f.calls[id]++
	d, ok := f.docs[id]
	if !ok {
		return ast.NodeDocument{}, fmt.Errorf("node %s: %w", id, os.ErrNotExist)
	}
	return d, nil
}

func item(id, slug string) workspace.NodeItem {
	return workspace.NodeItem{ID: id, Slug: slug, HasContent: true}
}

// mergedUnits: the tree one > child, image, three in one unit.
func mergedUnits() []wsvc.ResolvedUnit {
	return []wsvc.ResolvedUnit{{
		Nodes:  []workspace.NodeItem{item(idOne, "one"), item(idChild, "child"), item(idImage, "pictures"), item(idThree, "three")},
		Depths: []int{0, 1, 0, 0},
	}}
}

// splitUnits: the same tree split per top-level node (3 roots).
func splitUnits() []wsvc.ResolvedUnit {
	return []wsvc.ResolvedUnit{
		{RootNodeID: idOne, RootSlug: "one", Nodes: []workspace.NodeItem{item(idOne, "one"), item(idChild, "child")}, Depths: []int{0, 1}},
		{RootNodeID: idImage, RootSlug: "pictures", Nodes: []workspace.NodeItem{item(idImage, "pictures")}, Depths: []int{0}},
		{RootNodeID: idThree, RootSlug: "three", Nodes: []workspace.NodeItem{item(idThree, "three")}, Depths: []int{0}},
	}
}

func testProfile() workspace.ExportProfile {
	return workspace.ExportProfile{
		ID:             "01J00000000000000000000PRF",
		Slug:           "print",
		TargetFormat:   workspace.FormatPDF,
		EngineID:       "lualatex",
		PreambleSource: workspace.PreambleSourceSolver,
		PageGeometry: workspace.PageGeometry{
			TrimWidthMm: 148, TrimHeightMm: 210, MarginTopMm: 20, MarginBottomMm: 20,
			MarginInnerMm: 20, MarginOuterMm: 30, MirrorMargins: true,
		},
		AnnotationLayers: map[string]string{layerEd: texgen.ModeEndnote, layerRs: texgen.ModeMargin},
	}
}

func coreSolver(t *testing.T) *solver.Solver {
	t.Helper()
	cat := solver.NewCatalog()
	if err := cat.Register(append(solver.CoreOptionsA(), solver.CoreOptionsB()...)...); err != nil {
		t.Fatal(err)
	}
	return solver.NewSolver(cat, nil)
}

// assemblyText renders an assembly as one text for golden files.
func assemblyText(a TexAssembly) string {
	var b strings.Builder
	fmt.Fprintf(&b, "=== assets: %s\n", strings.Join(a.Assets, ", "))
	fmt.Fprintf(&b, "=== %s\n%s", a.PreambleFile, a.Preamble)
	for _, u := range a.Units {
		fmt.Fprintf(&b, "=== %s (nodeSlug %q)\n%s", u.FileName, u.NodeSlug, u.Content)
	}
	return b.String()
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", "assemble", name+".golden")
	if *updateAssemble {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s mismatch\n--- got ---\n%s\n--- want ---\n%s", p, got, want)
	}
}

// projectRoot creates a temp project with the files (slash paths) and opens it.
func projectRoot(t *testing.T, files map[string]string) (string, *os.Root) {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return dir, r
}

// --- goldens ----------------------------------------------------------------

func TestAssembleTex_Golden(t *testing.T) {
	cases := []struct {
		name  string
		units func() []wsvc.ResolvedUnit
		files []string
	}{
		{"merged", mergedUnits, []string{"main.tex"}},
		{"split-per-node", splitUnits, []string{"main-one.tex", "main-pictures.tex", "main-three.tex"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ld := newFakeLoader()
			a, err := AssembleTex(context.Background(), testProfile(), nil, c.units(), ld, coreSolver(t), testBook)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, c.name, assemblyText(a))

			if a.PreambleFile != GeneratedPreambleFile {
				t.Errorf("PreambleFile = %q", a.PreambleFile)
			}
			if len(a.Units) != len(c.files) {
				t.Fatalf("got %d units, want %d", len(a.Units), len(c.files))
			}
			for i, u := range a.Units {
				if u.FileName != c.files[i] {
					t.Errorf("unit %d file = %q, want %q", i, u.FileName, c.files[i])
				}
				s := string(u.Content)
				if !strings.HasPrefix(s, `\input{preamble.generated.tex}`+"\n\\begin{document}\n") || !strings.HasSuffix(s, "\\end{document}\n") {
					t.Errorf("unit %s lacks \\input preamble or document env:\n%s", u.FileName, s)
				}
				// \theendnotes only where an endnote is emitted, right before \end{document}.
				wantEnd := strings.Contains(s, `\endnote{`)
				if got := strings.HasSuffix(s, "\\theendnotes\n\\end{document}\n"); got != wantEnd {
					t.Errorf("unit %s: \\theendnotes placed=%v, want %v", u.FileName, got, wantEnd)
				}
			}
			if got := strings.Join(a.Assets, ","); got != "assets/img.png" {
				t.Errorf("Assets = %q", got)
			}
			for id, n := range ld.calls {
				if n != 1 {
					t.Errorf("node %s loaded %d times", id, n)
				}
			}
			pre := string(a.Preamble)
			for _, pkg := range []string{`\usepackage{endnotes}`, `\usepackage{marginnote}`, `\usepackage[normalem]{ulem}`, `\usepackage{graphicx}`, `\usepackage{tabularx}`} {
				if !strings.Contains(pre, pkg) {
					t.Errorf("preamble lacks %s", pkg)
				}
			}
		})
	}
}

// The child node (depth 1) has its chapter emitted one level down.
func TestAssembleTex_NestedNodeHeadingsShift(t *testing.T) {
	t.Parallel()
	a, err := AssembleTex(context.Background(), testProfile(), nil, mergedUnits(), newFakeLoader(), coreSolver(t), testBook)
	if err != nil {
		t.Fatal(err)
	}
	s := string(a.Units[0].Content)
	if !strings.Contains(s, `\chapter*{Chapter one}`) || !strings.Contains(s, `\section*{Child chapter}`) || !strings.Contains(s, `\chapter*{Three}`) {
		t.Errorf("heading offsets not applied:\n%s", s)
	}
	// Split: the child keeps the offset relative to its unit root.
	b, err := AssembleTex(context.Background(), testProfile(), nil, []wsvc.ResolvedUnit{{
		RootNodeID: idChild, RootSlug: "child", Nodes: []workspace.NodeItem{item(idChild, "child")}, Depths: []int{3},
	}}, newFakeLoader(), coreSolver(t), testBook)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b.Units[0].Content); !strings.Contains(s, `\chapter*{Child chapter}`) {
		t.Errorf("unit root must have offset 0:\n%s", s)
	}
}

// Without endnote or margin layers the annotation packages stay out.
func TestAssembleTex_NoAnnotationFeatures(t *testing.T) {
	t.Parallel()
	p := testProfile()
	p.AnnotationLayers = nil
	a, err := AssembleTex(context.Background(), p, nil, mergedUnits(), newFakeLoader(), coreSolver(t), testBook)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(a.Preamble, []byte(`\usepackage{endnotes}`)) || bytes.Contains(a.Preamble, []byte(`\usepackage{marginnote}`)) {
		t.Error("annotation packages loaded without annotation layers")
	}
	if bytes.Contains(a.Units[0].Content, []byte(`\theendnotes`)) {
		t.Error("\\theendnotes without endnotes")
	}
}

func TestAssembleTex_Deterministic(t *testing.T) {
	t.Parallel()
	first, err := AssembleTex(context.Background(), testProfile(), nil, splitUnits(), newFakeLoader(), coreSolver(t), testBook)
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		again, err := AssembleTex(context.Background(), testProfile(), nil, splitUnits(), newFakeLoader(), coreSolver(t), testBook)
		if err != nil {
			t.Fatal(err)
		}
		if assemblyText(again) != assemblyText(first) {
			t.Fatal("output differs between runs")
		}
	}
}

func TestAssembleTex_PluginPresetUsesSolver(t *testing.T) {
	t.Parallel()
	p := testProfile()
	p.PreambleSource = workspace.PreambleSourcePluginPreset
	p.SourcePresetID = "com.example.preset"
	got, err := AssembleTex(context.Background(), p, nil, mergedUnits(), newFakeLoader(), coreSolver(t), testBook)
	if err != nil {
		t.Fatal(err)
	}
	want, err := AssembleTex(context.Background(), testProfile(), nil, mergedUnits(), newFakeLoader(), coreSolver(t), testBook)
	if err != nil {
		t.Fatal(err)
	}
	if assemblyText(got) != assemblyText(want) {
		t.Error("plugin_preset output differs from solver output")
	}
}

// --- custom preamble --------------------------------------------------------

const authorPreamble = "% author preamble, kept byte for byte \t\r\n\\usepackage{graphicx}\n"

func TestAssembleTex_CustomFile(t *testing.T) {
	t.Parallel()
	_, root := projectRoot(t, map[string]string{"preambles/my-book.tex": authorPreamble})
	p := testProfile()
	p.PreambleSource = workspace.PreambleSourceCustomFile
	p.CustomPreamblePath = "preambles/my-book.tex"
	p.AnnotationLayers = nil
	a, err := AssembleTex(context.Background(), p, root, mergedUnits(), newFakeLoader(), coreSolver(t), testBook)
	if err != nil {
		t.Fatal(err)
	}
	if string(a.Preamble) != authorPreamble {
		t.Errorf("preamble not verbatim: %q", a.Preamble)
	}
	if a.PreambleFile != "my-book.tex" {
		t.Errorf("PreambleFile = %q", a.PreambleFile)
	}
	golden(t, "custom-file", assemblyText(a))
}

// D-37: each unit of a custom_file profile starts with exactly one \documentclass line
// built from the class/global category of PreambleValues, then \inputs the author
// preamble.
func TestAssembleTex_CustomFileDocumentClass(t *testing.T) {
	t.Parallel()
	_, root := projectRoot(t, map[string]string{"preambles/my-book.tex": authorPreamble})
	cases := []struct {
		name   string
		engine string
		values map[string]any
		class  string
	}{
		{"unset", "lualatex", nil, "book"},
		{"chosen", "lualatex", map[string]any{solver.CoreDocumentClassID: "report"}, "report"},
		{"chosen pdflatex", "pdflatex", map[string]any{solver.CoreDocumentClassID: "memoir"}, "memoir"},
		{"switched off", "lualatex", map[string]any{solver.CoreDocumentClassID: nil}, defaultDocumentClass},
		{"invalid value", "xelatex", map[string]any{solver.CoreDocumentClassID: "beamer"}, "book"},
		// Other categories never reach a custom_file unit.
		{"other categories", "lualatex", map[string]any{solver.CoreDocumentClassID: "article", solver.CoreMainFontID: "Libertinus Serif"}, "article"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := testProfile()
			p.EngineID = c.engine
			p.PreambleSource = workspace.PreambleSourceCustomFile
			p.CustomPreamblePath = "preambles/my-book.tex"
			p.PreambleValues = c.values
			for name, units := range map[string][]wsvc.ResolvedUnit{"merged": mergedUnits(), "split": splitUnits()} {
				a, err := AssembleTex(context.Background(), p, root, units, newFakeLoader(), coreSolver(t), testBook)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				want := "\\documentclass{" + c.class + "}\n\\input{my-book.tex}\n\\begin{document}\n"
				for _, u := range a.Units {
					got := string(u.Content)
					if !strings.HasPrefix(got, want) {
						t.Errorf("%s %s starts %q, want %q", name, u.FileName, got[:min(len(got), len(want))], want)
					}
					if n := strings.Count(got, `\documentclass`); n != 1 {
						t.Errorf("%s %s: %d \\documentclass lines", name, u.FileName, n)
					}
				}
				if string(a.Preamble) != authorPreamble {
					t.Errorf("%s: preamble changed: %q", name, a.Preamble)
				}
			}
		})
	}
	if got := solver.CoreOptionsA()[0]; got.ID != solver.CoreDocumentClassID || got.DefaultValue != defaultDocumentClass {
		t.Errorf("defaultDocumentClass %q differs from %s default %v", defaultDocumentClass, got.ID, got.DefaultValue)
	}
}

// classSolver is the core catalog plus extra class/global options.
func classSolver(t *testing.T, extra ...solver.PreambleOption) *solver.Solver {
	t.Helper()
	cat := solver.NewCatalog()
	if err := cat.Register(append(append(solver.CoreOptionsA(), solver.CoreOptionsB()...), extra...)...); err != nil {
		t.Fatal(err)
	}
	return solver.NewSolver(cat, nil)
}

func classOpt(id string, weight int, tex string) solver.PreambleOption {
	return solver.PreambleOption{
		ID: id, Namespace: "com.example", Category: "document", Label: id, Control: solver.ControlToggle,
		DefaultValue: true, Weight: weight, EmitByEngine: map[string]string{solver.EmitFallbackEngine: tex},
	}
}

func TestAssembleTex_CustomFileClassBandExtras(t *testing.T) {
	t.Parallel()
	_, root := projectRoot(t, map[string]string{"preambles/my-book.tex": authorPreamble})
	p := testProfile()
	p.PreambleSource = workspace.PreambleSourceCustomFile
	p.CustomPreamblePath = "preambles/my-book.tex"

	// A class/global option renders with the class, in solver order; other bands do not.
	s := classSolver(t, classOpt("com.example.global", 140, `\PassOptionsToPackage{hyphens}{url}`),
		classOpt("com.example.pkg", 500, `\usepackage{pkg}`))
	a, err := AssembleTex(context.Background(), p, root, mergedUnits(), newFakeLoader(), s, testBook)
	if err != nil {
		t.Fatal(err)
	}
	want := "\\documentclass{book}\n\\PassOptionsToPackage{hyphens}{url}\n\\input{my-book.tex}\n"
	if got := string(a.Units[0].Content); !strings.HasPrefix(got, want) || strings.Contains(got, "pkg") {
		t.Errorf("unit = %q, want prefix %q and no pkg", got, want)
	}

	// Switched-off class: the default class goes first, before the other class lines.
	p.PreambleValues = map[string]any{solver.CoreDocumentClassID: nil}
	if a, err = AssembleTex(context.Background(), p, root, mergedUnits(), newFakeLoader(), s, testBook); err != nil {
		t.Fatal(err)
	}
	want = "\\documentclass{book}\n\\PassOptionsToPackage{hyphens}{url}\n\\input{my-book.tex}\n"
	if got := string(a.Units[0].Content); !strings.HasPrefix(got, want) {
		t.Errorf("unit = %q, want prefix %q", got, want)
	}

	// Two \documentclass lines in the category.
	p.PreambleValues = nil
	two := classSolver(t, classOpt("com.example.cls", 120, `\documentclass{scrbook}`))
	if _, err := AssembleTex(context.Background(), p, root, mergedUnits(), newFakeLoader(), two, testBook); !errors.Is(err, ErrInvalidAssembly) {
		t.Errorf("two classes: err = %v, want ErrInvalidAssembly", err)
	}

	// A conflict inside the category aborts like a solver profile.
	c1 := classOpt("com.example.c1", 130, "% c1")
	c1.ConflictsWith = []string{"com.example.c2"}
	conflict := classSolver(t, c1, classOpt("com.example.c2", 131, "% c2"))
	if _, err := AssembleTex(context.Background(), p, root, mergedUnits(), newFakeLoader(), conflict, testBook); !errors.Is(err, solver.ErrPreambleConflict) {
		t.Errorf("conflict: err = %v, want ErrPreambleConflict", err)
	}

	// Unknown engine and nil solver.
	bad := p
	bad.EngineID = "nope"
	if _, err := AssembleTex(context.Background(), bad, root, mergedUnits(), newFakeLoader(), coreSolver(t), testBook); err == nil {
		t.Error("unknown engine: no error")
	}
	if _, err := AssembleTex(context.Background(), p, root, mergedUnits(), newFakeLoader(), nil, testBook); err == nil {
		t.Error("nil solver: no error")
	}
}

func TestAssembleTex_CustomFileEscapes(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "evil.tex"), []byte("\\documentclass{book}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, root := projectRoot(t, map[string]string{"preambles/ok.tex": authorPreamble, "preambles/bad name.tex": "x"})
	if err := os.Symlink(filepath.Join(outside, "evil.tex"), filepath.Join(dir, "preambles", "link.tex")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "outdir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "preambles", "dir.tex"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, rel string
		want      error // nil: any error
	}{
		{"dotdot", "../evil.tex", fsutil.ErrPathTraversal},
		{"inner dotdot", "preambles/../../evil.tex", fsutil.ErrPathTraversal},
		{"absolute", filepath.Join(outside, "evil.tex"), fsutil.ErrPathTraversal},
		{"backslash", `preambles\ok.tex`, fsutil.ErrPathTraversal},
		{"nul", "preambles/ok.tex\x00", fsutil.ErrPathTraversal},
		{"empty", "", fsutil.ErrPathTraversal},
		{"symlink file outside", "preambles/link.tex", nil},
		{"symlink dir outside", "outdir/evil.tex", nil},
		{"missing", "preambles/none.tex", os.ErrNotExist},
		{"directory", "preambles/dir.tex", nil},
		{"unsafe base name", "preambles/bad name.tex", ErrInvalidAssembly},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := testProfile()
			p.PreambleSource = workspace.PreambleSourceCustomFile
			p.CustomPreamblePath = c.rel
			a, err := AssembleTex(context.Background(), p, root, mergedUnits(), newFakeLoader(), nil, testBook)
			if err == nil {
				t.Fatalf("no error, preamble %q", a.Preamble)
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("err = %v, want %v", err, c.want)
			}
			if bytes.Contains(a.Preamble, []byte("documentclass")) {
				t.Error("returned preamble bytes on error")
			}
		})
	}
}

func TestAssembleTex_CustomFileNameCollidesWithUnit(t *testing.T) {
	t.Parallel()
	_, root := projectRoot(t, map[string]string{"preambles/main.tex": authorPreamble})
	p := testProfile()
	p.PreambleSource = workspace.PreambleSourceCustomFile
	p.CustomPreamblePath = "preambles/main.tex"
	if _, err := AssembleTex(context.Background(), p, root, mergedUnits(), newFakeLoader(), coreSolver(t), testBook); !errors.Is(err, ErrInvalidAssembly) {
		t.Errorf("err = %v, want ErrInvalidAssembly", err)
	}
}

// --- errors -----------------------------------------------------------------

func TestAssembleTex_SolverConflictPropagated(t *testing.T) {
	t.Parallel()
	cat := solver.NewCatalog()
	opt := func(id, other string) solver.PreambleOption {
		return solver.PreambleOption{
			ID: id, Namespace: "com.example", Category: "test", Label: id, Control: solver.ControlToggle,
			DefaultValue: false, Weight: 600, ConflictsWith: []string{other},
			EmitByEngine: map[string]string{solver.EmitFallbackEngine: "% " + id},
		}
	}
	opts := append(solver.CoreOptionsA(), solver.CoreOptionsB()...)
	opts = append(opts, opt("com.example.a", "com.example.b"), opt("com.example.b", "com.example.a"))
	if err := cat.Register(opts...); err != nil {
		t.Fatal(err)
	}
	p := testProfile()
	p.PreambleValues = map[string]any{"com.example.a": true, "com.example.b": true}
	_, err := AssembleTex(context.Background(), p, nil, mergedUnits(), newFakeLoader(), solver.NewSolver(cat, nil), testBook)
	if !errors.Is(err, solver.ErrPreambleConflict) {
		t.Errorf("err = %v, want ErrPreambleConflict", err)
	}
}

func TestAssembleTex_Errors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	badEngine := testProfile()
	badEngine.EngineID = "nope"
	badSource := testProfile()
	badSource.PreambleSource = "magic"
	badLayer := testProfile()
	badLayer.AnnotationLayers = map[string]string{layerEd: "sidebar"}
	missing := []wsvc.ResolvedUnit{{Nodes: []workspace.NodeItem{item("01J0000000000000000000000Z", "z")}, Depths: []int{0}}}
	dup := append(splitUnits(), splitUnits()[0])
	badSlug := []wsvc.ResolvedUnit{{RootNodeID: idOne, RootSlug: "../x", Nodes: []workspace.NodeItem{item(idOne, "x")}, Depths: []int{0}}}
	emptySlug := []wsvc.ResolvedUnit{{RootNodeID: idOne, Nodes: []workspace.NodeItem{item(idOne, "x")}, Depths: []int{0}}}
	cases := []struct {
		name  string
		ctx   context.Context
		p     workspace.ExportProfile
		units []wsvc.ResolvedUnit
		s     *solver.Solver
		want  error
	}{
		{"canceled", canceled, testProfile(), mergedUnits(), coreSolver(t), context.Canceled},
		{"unknown engine", ctx, badEngine, mergedUnits(), coreSolver(t), nil},
		{"unknown preamble source", ctx, badSource, mergedUnits(), coreSolver(t), ErrInvalidProfile},
		{"bad layer mode", ctx, badLayer, mergedUnits(), coreSolver(t), texgen.ErrInvalidOptions},
		{"missing node", ctx, testProfile(), missing, coreSolver(t), os.ErrNotExist},
		{"duplicate unit file", ctx, testProfile(), dup, coreSolver(t), ErrInvalidAssembly},
		{"unsafe slug", ctx, testProfile(), badSlug, coreSolver(t), ErrInvalidAssembly},
		{"empty split slug", ctx, testProfile(), emptySlug, coreSolver(t), ErrInvalidAssembly},
		{"nil solver", ctx, testProfile(), mergedUnits(), nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := AssembleTex(c.ctx, c.p, nil, c.units, newFakeLoader(), c.s, testBook)
			if err == nil {
				t.Fatal("no error")
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("err = %v, want %v", err, c.want)
			}
		})
	}
}

// --- feature table ----------------------------------------------------------

// Every option the feature table forces exists in the core catalog.
func TestFeatureOptions_ExistInCoreCatalog(t *testing.T) {
	t.Parallel()
	ids := map[string]bool{}
	for _, o := range append(solver.CoreOptionsA(), solver.CoreOptionsB()...) {
		ids[o.ID] = true
	}
	for f, id := range featureOptions {
		if !ids[id] {
			t.Errorf("feature %q maps to %q, not in the core catalog", f, id)
		}
	}
	for _, f := range []string{texgen.FeatureXcolor, texgen.FeatureUlem, texgen.FeatureHyperref, texgen.FeatureGraphicx,
		texgen.FeatureBooktabs, texgen.FeatureTabularx, texgen.FeatureEndnotes, texgen.FeatureMarginnote, texgen.FeatureLuzMacros} {
		if _, ok := featureOptions[f]; !ok {
			t.Errorf("texgen feature %q missing from the table", f)
		}
	}
}

func TestSolvePreamble_UnknownFeature(t *testing.T) {
	t.Parallel()
	_, _, err := solvePreamble(testProfile(), coreSolver(t), nil, texgen.FeatureSet{"brand_new": true}, "")
	if !errors.Is(err, ErrUnknownTexFeature) {
		t.Errorf("err = %v, want ErrUnknownTexFeature", err)
	}
}

// --- real engine ------------------------------------------------------------

// TestAssembleTex_TeXSmoke compiles the merged and split_per_node assemblies (with
// endnotes, margin notes in a table cell, an image and nested nodes) and a merged
// custom_file assembly (D-37: the export emits \documentclass) with lualatex.
// Opt-in:
//
//	LUZ_TEX_SMOKE=1 go test -run TeXSmoke ./internal/exporter/
func TestAssembleTex_TeXSmoke(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to compile the assemblies with lualatex")
	}
	bin, err := exec.LookPath("lualatex")
	if err != nil {
		t.Skip("lualatex not installed")
	}
	_, root := projectRoot(t, map[string]string{"preambles/custom.tex": smokeCustomPreamble})
	custom := testProfile()
	custom.PreambleSource = workspace.PreambleSourceCustomFile
	custom.CustomPreamblePath = "preambles/custom.tex"
	custom.AnnotationLayers = nil
	custom.PreambleValues = map[string]any{solver.CoreDocumentClassID: "report"}
	cases := map[string]struct {
		p     workspace.ExportProfile
		units func() []wsvc.ResolvedUnit
	}{
		"merged":         {testProfile(), mergedUnits},
		"split":          {testProfile(), splitUnits},
		"custom_file":    {custom, mergedUnits},
		"custom_default": {func() workspace.ExportProfile { c := custom; c.PreambleValues = nil; return c }(), splitUnits},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			a, err := AssembleTex(context.Background(), c.p, root, c.units(), newFakeLoader(), coreSolver(t), testBook)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			write := func(rel string, data []byte) {
				p := filepath.Join(dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write(a.PreambleFile, a.Preamble)
			for _, rel := range a.Assets {
				write(rel, tinyPNG(t))
			}
			for _, u := range a.Units {
				write(u.FileName, u.Content)
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				cmd := exec.CommandContext(ctx, bin, "-no-shell-escape", "-interaction=nonstopmode", "-halt-on-error", u.FileName)
				cmd.Dir = dir
				out, err := cmd.CombinedOutput()
				cancel()
				if err != nil {
					t.Fatalf("%s: %v\n%s", u.FileName, err, out)
				}
				pdf := filepath.Join(dir, strings.TrimSuffix(u.FileName, ".tex")+".pdf")
				if _, err := os.Stat(pdf); err != nil {
					t.Fatalf("%s: no PDF: %v", u.FileName, err)
				}
			}
		})
	}
}

// smokeCustomPreamble is an author preamble (no \documentclass, PF-DOC-006) loading
// what the fixture bodies use without annotation layers.
const smokeCustomPreamble = "\\usepackage{graphicx}\n\\usepackage{booktabs}\n\\usepackage{tabularx}\n" +
	"\\usepackage[normalem]{ulem}\n"

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for x := range 4 {
		for y := range 4 {
			img.Set(x, y, color.Black)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// LW-248: a node's headings move just below its parent's top heading, not by tree depth alone.
func TestHeadingLevels_PlaceRelativeToParent(t *testing.T) {
	t.Parallel()
	withRole := func(role string) ast.NodeDocument {
		d := ast.NewEmptyDocument("01J00000000000000000000001")
		if role != "" {
			d.Doc.Content = []ast.Node{{Type: ast.NodeParagraph, Attrs: map[string]any{ast.AttrRole: role}}}
		}
		return d
	}
	type node struct {
		depth int
		role  string // "" = no heading
	}
	cases := []struct {
		name  string
		nodes []node
		want  []int
	}{
		{"chapter under chapter", []node{{0, ast.RoleChapter}, {1, ast.RoleChapter}}, []int{0, 1}},
		{"section under chapter stays", []node{{0, ast.RoleChapter}, {1, ast.RoleSection}}, []int{0, 0}},
		{"chapters under a heading-less part", []node{{0, ""}, {1, ast.RoleChapter}, {1, ast.RoleChapter}}, []int{0, 0, 0}},
		{"three chapter levels", []node{{0, ast.RoleChapter}, {1, ast.RoleChapter}, {2, ast.RoleChapter}}, []int{0, 1, 2}},
		{"siblings return to the parent", []node{{0, ast.RoleChapter}, {1, ast.RoleChapter}, {2, ast.RoleChapter}, {1, ast.RoleChapter}}, []int{0, 1, 2, 1}},
		{"heading-less middle node passes its parent's level", []node{{0, ast.RoleChapter}, {1, ""}, {2, ast.RoleChapter}}, []int{0, 0, 1}},
		{"root section stays", []node{{3, ast.RoleSection}}, []int{0}},
		{"cap at 5", []node{{0, ast.RoleSubsection}, {1, ast.RoleSubsection}, {2, ast.RoleSubsection}, {3, ast.RoleChapter}, {4, ast.RoleChapter}}, []int{0, 1, 2, 5, 5}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var h headingLevels
			var got []int
			for _, n := range tc.nodes {
				got = append(got, h.place(n.depth, withRole(n.role)))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("offsets = %v, want %v", got, tc.want)
			}
		})
	}
}

// LW-248: under a generated preamble the endnotes heading becomes chapter-level, right before
// \theendnotes; an author preamble (custom_file, classTex set) keeps its own \enoteheading.
func TestUnitContent_EndnotesHeading(t *testing.T) {
	t.Parallel()
	gen := string(unitContent("", "preamble.generated.tex", "", []string{"x\n"}, true))
	if !strings.HasSuffix(gen, endnotesAsChapter+"\\theendnotes\n\\end{document}\n") {
		t.Errorf("generated preamble unit:\n%s", gen)
	}
	custom := string(unitContent("\\documentclass{book}\n", "mine.tex", "", []string{"x\n"}, true))
	if strings.Contains(custom, `\enoteheading`) || !strings.HasSuffix(custom, "\\theendnotes\n\\end{document}\n") {
		t.Errorf("custom preamble unit:\n%s", custom)
	}
	if none := string(unitContent("", "preamble.generated.tex", "", []string{"x\n"}, false)); strings.Contains(none, `\enoteheading`) {
		t.Errorf("unit without endnotes:\n%s", none)
	}
}

// testBook is the title page data of the assembler tests.
var testBook = BookInfo{Title: "The Harbour & the Sea", Authors: []string{"Ana Lima", "Rui_Costa"}}

// D-42: the title of each output, shared by the PDF title page and the EPUB metadata.
func TestUnitBookTitle(t *testing.T) {
	t.Parallel()
	titled := func(title string) workspace.NodeItem {
		n := item(idOne, "one")
		n.Title = title
		return n
	}
	cases := []struct {
		name, project string
		unit          wsvc.ResolvedUnit
		want          string
	}{
		{"merged", " Book ", wsvc.ResolvedUnit{Nodes: []workspace.NodeItem{titled("Ch")}}, "Book"},
		{"split", "Book", wsvc.ResolvedUnit{RootNodeID: idOne, Nodes: []workspace.NodeItem{titled(" Ch ")}}, "Book: Ch"},
		{"split untitled node", "Book", wsvc.ResolvedUnit{RootNodeID: idOne, Nodes: []workspace.NodeItem{titled("")}}, "Book"},
		{"split untitled project", "", wsvc.ResolvedUnit{RootNodeID: idOne, Nodes: []workspace.NodeItem{titled("Ch")}}, "Ch"},
		{"nothing", "  ", wsvc.ResolvedUnit{}, "Untitled"},
	}
	for _, c := range cases {
		if got := unitBookTitle(c.project, c.unit); got != c.want {
			t.Errorf("%s: unitBookTitle = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestBookInfoOf_TrimsAndDropsEmptyAuthors(t *testing.T) {
	t.Parallel()
	m := workspace.ProjectManifest{Title: "T", Authors: []workspace.Author{{Name: " A "}, {Name: " "}, {Name: "B"}}}
	got := BookInfoOf(m)
	if got.Title != "T" || !slices.Equal(got.Authors, []string{"A", "B"}) {
		t.Errorf("BookInfoOf = %+v", got)
	}
}

func TestTitleBlock(t *testing.T) {
	t.Parallel()
	want := "\\title{50\\% off}\n\\author{A\\&B \\and C}\n\\date{}\n\\ifdefined\\luzmaketitle\\luzmaketitle\\fi\n"
	if got := titleBlock("50% off", []string{"A&B", "C"}); got != want {
		t.Errorf("titleBlock:\n%s\nwant:\n%s", got, want)
	}
	if got := titleBlock("T", nil); !strings.Contains(got, "\\author{}\n") {
		t.Errorf("no authors:\n%s", got)
	}
}

// D-42: a custom author preamble gets no title block; a generated one gets it right after
// \begin{document}.
func TestUnitContent_TitleOnlyUnderAGeneratedPreamble(t *testing.T) {
	t.Parallel()
	block := titleBlock("T", nil)
	gen := string(unitContent("", "preamble.generated.tex", block, []string{"x\n"}, false))
	if !strings.Contains(gen, "\\begin{document}\n"+block+"\nx\n") {
		t.Errorf("generated:\n%s", gen)
	}
	custom := string(unitContent("\\documentclass{book}\n", "mine.tex", block, []string{"x\n"}, false))
	if strings.Contains(custom, "\\title{") {
		t.Errorf("custom:\n%s", custom)
	}
}

// LW-252: the chapter-level notes heading also sets both running heads.
func TestEndnotesAsChapter_SetsRunningHeads(t *testing.T) {
	t.Parallel()
	want := `\chapter*{\notesname}\markboth{\MakeUppercase{\notesname}}{\MakeUppercase{\notesname}}`
	if !strings.Contains(endnotesAsChapter, want) {
		t.Errorf("endnotesAsChapter = %q, want it to contain %q", endnotesAsChapter, want)
	}
}
