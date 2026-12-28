package preflight

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

const astTestNode = "01JAAAAAAAAAAAAAAAAAAAAAAA"

// astProject creates a project directory holding files (project-relative,
// slash separated; a trailing "/" makes a directory) and returns its path.
func astProject(t *testing.T, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if strings.HasSuffix(f, "/") {
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// astSymlink creates the link name (project-relative) to target, skipping
// the test where symlinks are not available.
func astSymlink(t *testing.T, root, name, target string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// astOutsideFile creates a file outside every project and returns its path.
func astOutsideFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(p, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// astDoc builds a document whose root holds a paragraph and one bookImage
// per asset path.
func astDoc(assets ...string) ast.Document {
	d := ast.NewEmptyDocument(astTestNode)
	for _, a := range assets {
		d.Doc.Content = append(d.Doc.Content, ast.Node{
			Type:  ast.NodeBookImage,
			Attrs: map[string]any{"assetPath": a},
		})
	}
	return d
}

func checkAstTex(root, src string) []PreFlightDiagnostic {
	return AssetRule{}.Check(Input{EngineID: "lualatex", FilePath: "preambles/custom.tex", Source: src, ProjectRoot: root})
}

type astHit struct {
	file      string
	line, col int
	msgPart   string
}

func assertAst(t *testing.T, got []PreFlightDiagnostic, want []astHit) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d diagnostics, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.RuleCode != "PF-AST-004" || g.Severity != SeverityError {
			t.Errorf("[%d] header = %q %q", i, g.RuleCode, g.Severity)
		}
		if g.FilePath != w.file {
			t.Errorf("[%d] file = %q, want %q", i, g.FilePath, w.file)
		}
		if g.Line != w.line || g.Column != w.col {
			t.Errorf("[%d] position = %d:%d, want %d:%d (%s)", i, g.Line, g.Column, w.line, w.col, g.Message)
		}
		if !strings.Contains(g.Message, w.msgPart) {
			t.Errorf("[%d] message = %q, want it to contain %q", i, g.Message, w.msgPart)
		}
		if g.Suggestion == "" {
			t.Errorf("[%d] empty suggestion", i)
		}
	}
}

const (
	astTex  = "preambles/custom.tex"
	astNode = "nodes/" + astTestNode + ".ast.json"
)

func TestAssetRule_Code(t *testing.T) {
	if got := (AssetRule{}).Code(); got != "PF-AST-004" {
		t.Fatalf("Code() = %q", got)
	}
	var _ Rule = AssetRule{}
}

// Acceptance criterion 1.
func TestAssetRule_NotFound(t *testing.T) {
	root := astProject(t, "assets/present.png", "fig.gif")
	got := AssetRule{}.Check(Input{
		FilePath:    astTex,
		Source:      `\includegraphics{fig}`,
		ProjectRoot: root,
		Docs:        []ast.Document{astDoc("assets/present.png", "assets/missing.png")},
	})
	assertAst(t, got, []astHit{
		{astNode, 0, 0, `bookImage at doc.content[2] references "assets/missing.png", which is not found`},
		{astTex, 1, 1, `\includegraphics file "fig" not found (tried "fig.pdf", "fig.png", "fig.jpg")`},
	})
}

func TestAssetRule_CleanReferences(t *testing.T) {
	root := astProject(t,
		"assets/a.png", "assets/sub/b.jpg",
		"figs/fig.png", "logo.pdf", "fig.v2.png", "bb.eps",
		"chapters/one.tex", "two.tex", "notes.cfg", "plain.tex",
		"refs.bib",
	)
	src := strings.Join([]string{
		`\includegraphics{figs/fig}`,
		`\includegraphics[width=\linewidth, trim={1 2 3 4}]{logo.pdf}`,
		`\includegraphics*[0,0][10,10]{bb.eps}`,
		`\includegraphics{{fig.v2}.png}`,
		`\includegraphics [scale=2] % note`,
		`  {logo}`,
		`\input{chapters/one}`,
		`\input{two.tex}`,
		`\input{notes.cfg}`,
		`\input plain.tex\relax`,
		`\include{two}`,
		`\addbibresource[location=local]{refs.bib}`,
	}, "\n")
	got := AssetRule{}.Check(Input{
		FilePath:    astTex,
		Source:      src,
		ProjectRoot: root,
		Docs:        []ast.Document{astDoc("assets/a.png", "assets/sub/b.jpg")},
	})
	if got != nil {
		t.Fatalf("got %+v, want nil", got)
	}
}

func TestAssetRule_EmptyInput(t *testing.T) {
	if got := (AssetRule{}).Check(Input{}); got != nil {
		t.Fatalf("got %+v", got)
	}
	if got := (AssetRule{}).Check(Input{Docs: []ast.Document{ast.NewEmptyDocument(astTestNode)}}); got != nil {
		t.Fatalf("got %+v", got)
	}
}

// Acceptance criterion 2.
func TestAssetRule_OutsideProject(t *testing.T) {
	root := astProject(t, "assets/", "x.png")
	secret := astOutsideFile(t)
	astSymlink(t, root, "assets/link.png", secret)
	astSymlink(t, root, "link.png", secret)
	astSymlink(t, root, "dangling.png", filepath.Join(filepath.Dir(secret), "nope.png"))
	astSymlink(t, root, "escape", filepath.Dir(secret))

	src := strings.Join([]string{
		`\includegraphics{../secret.png}`,
		`\input{/etc/passwd}`,
		`\includegraphics{link.png}`,
		`\includegraphics{dangling.png}`,
		`\addbibresource{escape/secret.png}`,
		`\includegraphics{C:/Windows/x.png}`,
		`\include{a/../x}`,
		`\input /etc/passwd`,
	}, "\n")
	got := AssetRule{}.Check(Input{
		FilePath:    astTex,
		Source:      src,
		ProjectRoot: root,
		Docs: []ast.Document{astDoc(
			"../secret.png", "/etc/passwd", "assets/link.png", "assets/../x.png",
			"assets/a\x00.png", `C:\x.png`, `\\server\share\x.png`,
		)},
	})
	assertAst(t, got, []astHit{
		{astNode, 0, 0, `doc.content[1] references "../secret.png", which is outside project`},
		{astNode, 0, 0, `doc.content[2] references "/etc/passwd", which is outside project`},
		{astNode, 0, 0, `doc.content[3] references "assets/link.png", which is outside project`},
		{astNode, 0, 0, `doc.content[4] references "assets/../x.png", which is outside project`},
		{astNode, 0, 0, `doc.content[5] references "assets/a\x00.png", which is outside project`},
		{astNode, 0, 0, `doc.content[6] references "C:\\x.png", which is outside project`},
		{astNode, 0, 0, `doc.content[7] references "\\\\server\\share\\x.png", which is outside project`},
		{astTex, 1, 1, `\includegraphics file "../secret.png" is outside project`},
		{astTex, 2, 1, `\input file "/etc/passwd.tex" is outside project`},
		{astTex, 3, 1, `\includegraphics file "link.png" is outside project`},
		{astTex, 4, 1, `\includegraphics file "dangling.png" is outside project`},
		{astTex, 5, 1, `\addbibresource file "escape/secret.png" is outside project`},
		{astTex, 6, 1, `\includegraphics file "C:/Windows/x.png" is outside project`},
		{astTex, 7, 1, `\include file "a/../x.tex" goes through ".."`},
		{astTex, 8, 1, `\input file "/etc/passwd.tex" is outside project`},
	})
}

// TeX opens the first candidate that exists, so an escaping candidate is
// reported even when a later one is a valid project file.
func TestAssetRule_FirstCandidateDecides(t *testing.T) {
	root := astProject(t, "fig.png", "chap")
	secret := astOutsideFile(t)
	astSymlink(t, root, "fig.pdf", secret)
	astSymlink(t, root, "chap.tex", secret)
	got := checkAstTex(root, "\\includegraphics{fig}\n\\input{chap}")
	assertAst(t, got, []astHit{
		{astTex, 1, 1, `\includegraphics file "fig.pdf" is outside project`},
		{astTex, 2, 1, `\input file "chap.tex" is outside project`},
	})
}

func TestAssetRule_SymlinkInsideProjectIsFine(t *testing.T) {
	root := astProject(t, "real/fig.png", "assets/real.png")
	astSymlink(t, root, "fig.png", "real/fig.png")
	astSymlink(t, root, "assets/alias.png", "real.png")
	got := AssetRule{}.Check(Input{
		FilePath: astTex, Source: `\includegraphics{fig.png}`, ProjectRoot: root,
		Docs: []ast.Document{astDoc("assets/alias.png")},
	})
	if got != nil {
		t.Fatalf("got %+v, want nil", got)
	}
}

func TestAssetRule_NotARegularFile(t *testing.T) {
	root := astProject(t, "assets/dir.png/", "chapters/", "file.png")
	got := AssetRule{}.Check(Input{
		FilePath: astTex, Source: "\\input{chapters}\n\\includegraphics{file.png/x.png}", ProjectRoot: root,
		Docs: []ast.Document{astDoc("assets/dir.png")},
	})
	assertAst(t, got, []astHit{
		{astNode, 0, 0, `"assets/dir.png", which is not found`},
		{astTex, 1, 1, `\input file "chapters" not found (tried "chapters.tex", "chapters")`},
		{astTex, 2, 1, `\includegraphics file "file.png/x.png" not found`},
	})
}

// The exporter copies only assets/ into the build workspace.
func TestAssetRule_BookImageOutsideAssets(t *testing.T) {
	root := astProject(t, "figs/a.png")
	got := AssetRule{}.Check(Input{ProjectRoot: root, Docs: []ast.Document{astDoc("figs/a.png", "assetsx/b.png")}})
	assertAst(t, got, []astHit{
		{astNode, 0, 0, `"figs/a.png", which is not under assets/`},
		{astNode, 0, 0, `"assetsx/b.png", which is not under assets/`},
	})
}

func TestAssetRule_BookImageNesting(t *testing.T) {
	root := astProject(t)
	d := ast.NewEmptyDocument(astTestNode)
	d.Doc.Content = append(d.Doc.Content, ast.Node{
		Type: ast.NodeSemanticContainer,
		Content: []ast.Node{
			{Type: ast.NodeParagraph},
			{Type: ast.NodeBookImage, Attrs: map[string]any{"assetPath": "assets/deep.png"}},
			{Type: ast.NodeBookImage, Attrs: map[string]any{"assetPath": ""}},
			{Type: ast.NodeBookImage, Attrs: map[string]any{"assetPath": 3}},
			{Type: ast.NodeBookImage},
		},
	})
	other := astDoc("assets/other.png")
	other.NodeID = "01JBBBBBBBBBBBBBBBBBBBBBBB"
	got := AssetRule{}.Check(Input{ProjectRoot: root, Docs: []ast.Document{other, d}})
	assertAst(t, got, []astHit{
		{astNode, 0, 0, `bookImage at doc.content[1].content[1] references "assets/deep.png"`},
		{"nodes/01JBBBBBBBBBBBBBBBBBBBBBBB.ast.json", 0, 0, `"assets/other.png", which is not found`},
	})
}

func TestAssetRule_IgnoredReferences(t *testing.T) {
	root := astProject(t)
	src := strings.Join([]string{
		`% \includegraphics{missing}`,
		`\begin{verbatim}`,
		`\input{missing}`,
		`\end{verbatim}`,
		`\begin{comment}`,
		`\include{missing}`,
		`\end{comment}`,
		`\verb|\input{missing}|`,
		`\newcommand{\logo}[1]{\includegraphics[width=#1]{#1}}`,
		`\includegraphics{\jobname-fig}`,
		`\input{\detokenize{/etc/passwd}}`,
		`\includegraphics`,
		`\include{}`,
		`\addbibresource x.bib`,
		`\input`,
	}, "\n")
	if got := checkAstTex(root, src); got != nil {
		t.Fatalf("got %+v, want nil", got)
	}
}

func TestAssetRule_CaretNotation(t *testing.T) {
	root := astProject(t)
	got := checkAstTex(root, "x \\input{^^2e^^2e/secret}")
	assertAst(t, got, []astHit{
		{astTex, 1, 3, `\input file argument "^^2e^^2e/secret" uses ^^ notation`},
	})
}

func TestAssetRule_NoProjectRoot(t *testing.T) {
	got := AssetRule{}.Check(Input{FilePath: astTex, Source: `\input{a}`, Docs: []ast.Document{astDoc("assets/a.png")}})
	assertAst(t, got, []astHit{
		{astNode, 0, 0, "cannot be checked: no project root"},
		{astTex, 1, 1, `\input file "a.tex" cannot be checked: no project root`},
	})
}

func TestAssetRule_MissingProjectRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "gone")
	got := AssetRule{}.Check(Input{FilePath: astTex, Source: `\includegraphics{a.png}`, ProjectRoot: root})
	assertAst(t, got, []astHit{{astTex, 1, 1, `\includegraphics file "a.png" cannot be checked: project root cannot be opened`}})
}

func TestAssetRule_Deterministic(t *testing.T) {
	root := astProject(t, "assets/a.png")
	in := Input{
		FilePath: astTex, ProjectRoot: root,
		Source: "\\includegraphics{x}\n\\input{../y}\n\\addbibresource{z.bib}",
		Docs:   []ast.Document{astDoc("assets/a.png", "assets/b.png", "../c.png")},
	}
	want := AssetRule{}.Check(in)
	if len(want) != 5 {
		t.Fatalf("got %d diagnostics: %+v", len(want), want)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := (AssetRule{}).Check(in); !reflect.DeepEqual(got, want) {
				t.Errorf("concurrent Check differs: %+v", got)
			}
		}()
	}
	wg.Wait()
}

func TestTexCandidates(t *testing.T) {
	tests := []struct {
		cmd, arg string
		want     []string
	}{
		{`\includegraphics`, "fig", []string{"fig.pdf", "fig.png", "fig.jpg"}},
		{`\includegraphics`, "fig.eps", []string{"fig.eps"}},
		{`\includegraphics`, "dir.v2/fig", []string{"dir.v2/fig.pdf", "dir.v2/fig.png", "dir.v2/fig.jpg"}},
		{`\input`, "a", []string{"a.tex", "a"}},
		{`\input`, "a.tex", []string{"a.tex"}},
		{`\input`, "a.cfg", []string{"a.cfg.tex", "a.cfg"}},
		{`\include`, "c", []string{"c.tex", "c"}},
		{`\addbibresource`, "refs.bib", []string{"refs.bib"}},
		{`\includepdf`, "doc", []string{"doc.pdf", "doc"}},
		{`\includepdf`, "doc.pdf", []string{"doc.pdf.pdf", "doc.pdf"}},
	}
	for _, tt := range tests {
		if got := texCandidates(tt.cmd, tt.arg); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("texCandidates(%s, %q) = %q, want %q", tt.cmd, tt.arg, got, tt.want)
		}
	}
}

// PF-AST-004 and exporter.BuildWorkspace.LinkAssets share
// fsutil.CheckAssetPath (LW-157): a bookImage assetPath passes preflight
// exactly when the exporter would copy it. Every file named below exists in
// the project (at its cleaned path), so a finding can only come from the
// path's form, not from a missing file.
func TestAssetRule_BookImageAgreesWithExporter(t *testing.T) {
	cases := []struct {
		rel string
		ok  bool
	}{
		{"assets/a.png", true},
		{"assets/fig/a.png", true},
		{"assets/deep/er/a b.png", true},
		{"assets/.hidden.png", true},
		{"assets/a..b.png", true},
		{"assets/ä ç.png", true},

		{"a.png", false},
		{"figs/a.png", false},
		{"assetsx/a.png", false},
		{"Assets/a.png", false},
		{"./assets/a.png", false},
		{"assets//a.png", false},
		{"assets/./a.png", false},
		{"assets/fig/../a.png", false},
		{"assets/fig/./a.png", false},
		{"assets/fig//a.png", false},
		{"assets/a.png/", false},
		{`assets\a.png`, false},
		{`assets/fig\a.png`, false},
		{"assets/a\x00.png", false},
		{"../assets/a.png", false},
		{"/etc/passwd", false},
		{"assets/../../a.png", false},
	}
	var files []string
	for _, c := range cases {
		if !strings.Contains(c.rel, "\x00") && filepath.IsLocal(c.rel) {
			files = append(files, filepath.ToSlash(filepath.Clean(c.rel)))
		}
	}
	root := astProject(t, files...)
	for _, c := range cases {
		if exp := fsutil.CheckAssetPath(c.rel) == nil; exp != c.ok {
			t.Errorf("fsutil.CheckAssetPath(%q) ok = %v, table says %v", c.rel, exp, c.ok)
		}
		got := AssetRule{}.Check(Input{ProjectRoot: root, Docs: []ast.Document{astDoc(c.rel)}})
		if c.ok && len(got) != 0 {
			t.Errorf("%q: exporter accepts it, but PF-AST-004 reports %+v", c.rel, got)
		}
		if !c.ok && len(got) != 1 {
			t.Errorf("%q: exporter refuses it, want one PF-AST-004 error, got %+v", c.rel, got)
		}
		for _, d := range got {
			if d.RuleCode != astRuleCode || d.Severity != SeverityError {
				t.Errorf("%q: header = %q %q", c.rel, d.RuleCode, d.Severity)
			}
		}
	}
}

func TestAssetRule_BookImageUncleanPath(t *testing.T) {
	root := astProject(t, "assets/fig.png")
	got := AssetRule{}.Check(Input{ProjectRoot: root, Docs: []ast.Document{astDoc("assets/./fig.png", "assets//fig.png")}})
	assertAst(t, got, []astHit{
		{astNode, 0, 0, `"assets/./fig.png", which is not a clean path under assets/`},
		{astNode, 0, 0, `"assets//fig.png", which is not a clean path under assets/`},
	})
}

// pdfpages \includepdf reads a file like \includegraphics: xelatex embeds an
// absolute path, so it is reported before TeX runs (LW-157, PR #67 review).
func TestAssetRule_IncludePDF(t *testing.T) {
	root := astProject(t, "docs/a.pdf", "docs/b.pdf", "docs/plain", "x.png")
	secret := filepath.ToSlash(astOutsideFile(t)) // a backslash starts a macro in TeX
	astSymlink(t, root, "docs/link.pdf", secret)
	astSymlink(t, root, "first.pdf", secret)
	if err := os.WriteFile(filepath.Join(root, "first"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	src := strings.Join([]string{
		`\includepdf{docs/a}`,                                          // found as docs/a.pdf
		`\includepdf[pages=-]{docs/b.pdf}`,                             // docs/b.pdf.pdf missing, docs/b.pdf found
		`\includepdf[pagecommand={\thispagestyle{empty}}]{docs/plain}`, // found without an extension
		`\includepdf{/etc/passwd}`,
		`\includepdf[pages=1]{../secret}`,
		`\includepdf { docs/link }`,
		`\includepdf{first}`, // first.pdf escapes, although first exists inside
		`\includepdf{missing}`,
		`\includepdf{^^2fetc/passwd}`,
		`\includepdf{\jobname}`, // not literal: skipped
		`% \includepdf{/etc/passwd}`,
		`\includepdf{` + secret + `}`,
	}, "\n")
	assertAst(t, checkAstTex(root, src), []astHit{
		{astTex, 4, 1, `\includepdf file "/etc/passwd.pdf" is outside project`},
		{astTex, 5, 1, `\includepdf file "../secret.pdf" is outside project`},
		{astTex, 6, 1, `\includepdf file "docs/link.pdf" is outside project`},
		{astTex, 7, 1, `\includepdf file "first.pdf" is outside project`},
		{astTex, 8, 1, `\includepdf file "missing" not found (tried "missing.pdf", "missing")`},
		{astTex, 9, 1, `\includepdf file argument "^^2fetc/passwd" uses ^^ notation`},
		{astTex, 12, 1, `\includepdf file "` + secret + `.pdf" is outside project`},
	})
}

// LW-171 acceptance 1 and 2: only the file entries of an \includepdfmerge
// list are checked, the page ranges are not.
func TestAssetRule_IncludePDFMerge(t *testing.T) {
	root := astProject(t, "assets/y.pdf", "assets/z.pdf")
	assertAst(t, checkAstTex(root, `\includepdfmerge{../x.pdf,1-2,assets/y.pdf}`), []astHit{
		{astTex, 1, 1, `\includepdfmerge file "../x.pdf.pdf" is outside project`},
	})
	clean := strings.Join([]string{
		`\includepdfmerge{assets/y.pdf}`,
		`\includepdfmerge[nup=2x1]{assets/y, 1-3, assets/z.pdf, last, -, 2-, last-1}`,
		`\includepdfmerge{assets/y.pdf,,assets/z}`, // an empty entry is a blank page
	}, "\n")
	if got := checkAstTex(root, clean); got != nil {
		t.Fatalf("clean merge lists: got %+v, want nil", got)
	}
}

// The edge cases of the \includepdfmerge list.
func TestAssetRule_IncludePDFMergeEntries(t *testing.T) {
	root := astProject(t, "assets/a.pdf", "assets/{b}.pdf", "3.pdf", "docs/c")
	secret := filepath.ToSlash(astOutsideFile(t)) // a backslash starts a macro in TeX

	src := strings.Join([]string{
		`\includepdfmerge {  assets/a , 2 ,  ../p.pdf , 1-2}`, // 1: spaces trimmed
		`\includepdfmerge{assets/a,../1-2}`,                   // 2: not a range, so a file
		`\includepdfmerge{3,1}`,                               // 3: the first entry is a file even when it looks like a page
		`\includepdfmerge{4}`,                                 // 4: likewise, and missing
		`\includepdfmerge{assets/a,1-2-3}`,                    // 5: not a range, so a file, missing
		`\includepdfmerge{docs/c,last}`,                       // 6: no extension: c.pdf, then c
		`\includepdfmerge{assets/{a},{1,2},` + secret + `}`,   // 7: {1,2} is the file "1,2"; pdfpages finds no file when only a part is in braces
		`\includepdfmerge{assets/a, \jobname, /etc/passwd}`,   // 8: a macro entry is skipped, not the next one
		`\includepdfmerge{/abs.pdf, \foo{x}, /etc/passwd}`,    // 9: likewise, before and after it
		`\includepdfmerge{assets/a,%`, `  ../q.pdf}`,          // 10-11: comments ignored, the list spans lines
		`\includepdfmerge{assets/a,^^2e^^2e/r.pdf,/etc/passwd}`,       // 12: ^^ is reported, then reading stops
		`\includepdfmerge{#1,/etc/passwd}`,                            // 13: a macro parameter stops the list
		`\includepdfmerge[pagecommand={\thispagestyle{empty}}]{../s}`, // 14: the optional argument is skipped
		`\includepdfmerge{,, 1}`,                                      // 15: empty entries skipped, then the first file
		`\includepdfmerge{../t.pdf`,                                   // 16: never closes: skipped
	}, "\n")
	assertAst(t, checkAstTex(root, src), []astHit{
		{astTex, 1, 1, `\includepdfmerge file "../p.pdf.pdf" is outside project`},
		{astTex, 2, 1, `\includepdfmerge file "../1-2.pdf" is outside project`},
		{astTex, 4, 1, `\includepdfmerge file "4" not found (tried "4.pdf", "4")`},
		{astTex, 5, 1, `\includepdfmerge file "1-2-3" not found`},
		{astTex, 7, 1, `\includepdfmerge file "assets/{a}" not found`},
		{astTex, 7, 1, `\includepdfmerge file "1,2" not found (tried "1,2.pdf", "1,2")`},
		{astTex, 7, 1, `\includepdfmerge file "` + secret + `.pdf" is outside project`},
		{astTex, 8, 1, `\includepdfmerge file "/etc/passwd.pdf" is outside project`},
		{astTex, 9, 1, `\includepdfmerge file "/abs.pdf.pdf" is outside project`},
		{astTex, 9, 1, `\includepdfmerge file "/etc/passwd.pdf" is outside project`},
		{astTex, 10, 1, `\includepdfmerge file "../q.pdf.pdf" is outside project`},
		{astTex, 12, 1, `\includepdfmerge file argument "^^2e^^2e/r.pdf" uses ^^ notation`},
		{astTex, 14, 1, `\includepdfmerge file "../s.pdf" is outside project`},
		{astTex, 15, 1, `\includepdfmerge file "1" not found`},
	})
}

func TestMergeEntries(t *testing.T) {
	cases := []struct {
		src  string
		want []string
	}{
		{`\includepdfmerge{a.pdf,1-2,b.pdf}`, []string{"a.pdf", "b.pdf"}},
		{`\includepdfmerge{ a , 3 , b }`, []string{"a", "b"}},
		{`\includepdfmerge{1,2,x}`, []string{"1", "x"}},
		{`\includepdfmerge{a,{1,2}}`, []string{"a", "1,2"}},
		{`\includepdfmerge{a,last-,-3,x/1-2}`, []string{"a", "x/1-2"}},
		{`\includepdfmerge{}`, nil},
		// LW-180: a macro hides its own entry, and whether a later "1" is a file or a page.
		{`\includepdfmerge{a.pdf,\empty,../x.pdf}`, []string{"a.pdf", "../x.pdf"}},
		{`\includepdfmerge{a\x,b}`, []string{"b"}},
		{`\includepdfmerge{\x,1,b,2}`, []string{"b"}},
		{`\includepdfmerge{\x{p,q},b}`, []string{"b"}},
		{`\includepdfmerge{a,{\x},b}`, []string{"a", "b"}},
		{`\includepdfmerge{a,#1,b}`, []string{"a"}},
		{`\includepdfmerge{a,\x#1,b}`, []string{"a"}},
		{`\includepdfmerge{a,\x^^2cb,c}`, []string{"a", "^^2cb"}},
		// LW-180: spaces as TeX reads them. An entry ends at the first one.
		{"\\includepdfmerge{a,\n  b\t,\r\nc\n}", []string{"a", "b", "c"}},
		{"\\includepdfmerge{my file.pdf,a\nb,1\n2}", []string{"my", "a"}},
		{"\\includepdfmerge{a \\x,b}", []string{"a", "b"}},
		{"\\includepdfmerge{\\x a,b}", []string{"b"}},
		{"\\includepdfmerge{{a \\x},b}", []string{"a", "b"}},
		{"\\includepdfmerge{\u00a0a\u00a0,b}", []string{"\u00a0a\u00a0", "b"}},
		{"\\includepdfmerge{a%c\n  b,%\nc}", []string{"ab", "c"}},
		// LW-316: braces as pdfpages reads them.
		{`\includepdfmerge{{my f}, {my f}}`, []string{"my", "my"}},
		{`\includepdfmerge{{{my f.pdf}},{{{my f.pdf}}},{{{{my  f}}}}}`, []string{"my", "my f.pdf", "my f"}},
		{`\includepdfmerge{{{a} b},{{ a}},{ a}}`, []string{"a", "a", "a"}},
		{`\includepdfmerge{{my f}.pdf,{a}b,a{ }b,{{a}b},{}a}`, []string{"{my f}.pdf", "{a}b", "a{ }b", "{a}b", "{}a"}},
		{`\includepdfmerge{{a}{b c},{},{ },{{}}}`, []string{"{a}{b c}"}},
		{`\includepdfmerge{{{ }},1,b}`, []string{"b"}},
		{`\includepdfmerge{a,{1},{{1-2}},{1}-{2},{{last}-},1-{2}}`, []string{"a"}},
		{`\includepdfmerge{a,{1}2,{{1 2}},1-{ 2},{1-2}-3}`, []string{"a", "{1}2", "1", "1-{ 2}", "{1-2}-3"}},
		{`\includepdfmerge{a,{\x}b,{{\x}},{a#1},b}`, []string{"a"}},
		{`\includepdfmerge x`, nil},
		{`\includepdfmerge[nup=2x2]{a}`, []string{"a"}},
	}
	for _, c := range cases {
		got := mergeEntries(Lex(c.src), 1)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.src, got, c.want)
		}
	}
}

// LW-171 acceptance 3: a symlink whose target is an absolute path inside
// the project is refused by the build; the message says so and asks for a
// relative symlink or a copy instead of "path escapes from parent".
func TestAssetRule_AbsoluteSymlinkInsideProject(t *testing.T) {
	root := astProject(t, "real/fig.png", "real/sub/doc.pdf")
	astSymlink(t, root, "assets/abs.png", filepath.Join(root, "real", "fig.png"))
	astSymlink(t, root, "assets/dir", filepath.Join(root, "real", "sub"))
	got := AssetRule{}.Check(Input{
		FilePath: astTex, ProjectRoot: root,
		Source: "\\includegraphics{assets/abs.png}\n\\includepdfmerge{assets/dir/doc.pdf}",
		Docs:   []ast.Document{astDoc("assets/abs.png")},
	})
	assertAst(t, got, []astHit{
		{astNode, 0, 0, `"assets/abs.png", which goes through the symlink "assets/abs.png", whose target is an absolute path`},
		{astTex, 1, 1, `\includegraphics file "assets/abs.png" goes through the symlink "assets/abs.png", whose target is an absolute path`},
		{astTex, 2, 1, `\includepdfmerge file "assets/dir/doc.pdf.pdf" goes through the symlink "assets/dir", whose target is an absolute path`},
	})
	for _, d := range got {
		if strings.Contains(d.Message, "escapes") || d.Suggestion != astAbsLinkSuggestion {
			t.Errorf("message %q, suggestion %q", d.Message, d.Suggestion)
		}
	}
}

// LW-180: a relative symlink on the way to an absolute one gets the same message, which names the
// absolute one.
func TestAssetRule_RelativeSymlinkToAnAbsoluteOne(t *testing.T) {
	root := astProject(t, "real/sub/fig.png", "assets/")
	astSymlink(t, root, "links/abs", filepath.Join(root, "real"))
	astSymlink(t, root, "assets/rel", "../links/./abs")
	astSymlink(t, root, "assets/again", "rel/sub")
	astSymlink(t, root, "assets/plain", "../real/sub")
	astSymlink(t, root, "real/sub/abs.png", filepath.Join(root, "real", "sub", "fig.png"))
	assertAst(t, checkAstTex(root, "\\includegraphics{assets/again/fig.png}\n\\includegraphics{assets/plain/abs.png}"), []astHit{
		{astTex, 1, 1, `\includegraphics file "assets/again/fig.png" goes through the symlink "links/abs", whose target is an absolute path`},
		{astTex, 2, 1, `\includegraphics file "assets/plain/abs.png" goes through the symlink "real/sub/abs.png", whose target is an absolute path`},
	})

	// A loop ends. SafeJoin refuses one before, unless it appears in between.
	astSymlink(t, root, "assets/loop.png", "loop.png")
	r := &assetResolver{rootPath: root}
	defer r.close()
	if _, err := r.resolve("real/sub/fig.png"); err != nil {
		t.Fatal(err)
	}
	if link, ok := r.absoluteLink(filepath.Join("assets", "loop.png")); ok {
		t.Errorf("a loop has the absolute link %q", link)
	}
}

// A file that cannot be checked is reported by its project-relative path only: the absolute
// project path must not reach the UI (I-01, LW-257).
func TestAssetRule_UncheckableFileHidesTheProjectPath(t *testing.T) {
	root := astProject(t, "assets/")
	astSymlink(t, root, "assets/loop.png", "loop.png")
	long := "assets/" + strings.Repeat("a", 300) + ".png"
	got := AssetRule{}.Check(Input{
		FilePath: astTex, ProjectRoot: root,
		Source: "\\includegraphics{assets/loop.png}\n\\input{" + long + "}",
		Docs:   []ast.Document{astDoc("assets/loop.png", long)},
	})
	if len(got) != 4 {
		t.Fatalf("got %d diagnostics, want 4: %+v", len(got), got)
	}
	for _, d := range got {
		if !strings.Contains(d.Message, "cannot be checked: ") {
			t.Errorf("message %q does not say the file cannot be checked", d.Message)
		}
		if strings.Contains(d.Message+d.Suggestion+d.FilePath, root) {
			t.Errorf("the message holds the project path: %q", d.Message)
		}
	}
}

// LW-293: a name that Windows reserves or changes is not a path that leaves the project.
func TestAssetRule_NamesThatWindowsRefuses(t *testing.T) {
	t.Parallel()
	root := astProject(t, "assets/a.png")
	got := AssetRule{}.Check(Input{
		ProjectRoot: root,
		EngineID:    "lualatex",
		FilePath:    astTex,
		Source:      `\input{chapters/nul.tex}`,
		Docs:        []ast.Document{astDoc("assets/com1.png", "assets/a:b.png", "assets/dir./a.png", "assets/../com1.png")},
	})
	assertAst(t, got, []astHit{
		{astNode, 0, 0, `bookImage at doc.content[1] references "assets/com1.png", which uses the reserved device name "com1", so it does not work on Windows`},
		{astNode, 0, 0, `references "assets/a:b.png", which has a ":" in a segment, so it does not work on Windows`},
		{astNode, 0, 0, `references "assets/dir./a.png", which has a segment ending in a dot or a space, so it does not work on Windows`},
		{astNode, 0, 0, `references "assets/../com1.png", which is outside project`},
		{astTex, 1, 1, `\input file "chapters/nul.tex" uses the reserved device name "nul", so it does not work on Windows`},
	})
	for i, d := range got {
		if want := i != 3; (d.Suggestion == astNameSuggestion) != want {
			t.Errorf("[%d] suggestion = %q", i, d.Suggestion)
		}
	}
}
