package preflight

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
)

// LW-158: the files a custom preamble reads, directly or through another file.
func TestCollectTexInputs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for name, text := range map[string]string{
		"macros/style.tex":  `\input{macros/deep}\newcommand{\logo}{\includegraphics{logo}}`,
		"macros/deep.tex":   `\input{macros/style}\addbibresource{refs.bib}`, // a cycle ends
		"macros/deep":       "never read: deep.tex comes first",
		"logo.png":          "png",
		"logo.jpg":          "never read: logo.png comes first",
		"refs.bib":          `@book{a, title = {\input{macros/unused}}}`, // not read as TeX
		"macros/unused.tex": "",
		"empty.tex":         "",
		"evil.lua":          "os.exit()",
	} {
		writeFile(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	got, diags := CollectTexInputs(root, strings.Join([]string{
		`\input{./macros//style.tex}`, // placed under its clean path
		`\input{macros/style}`,
		`\input{empty}`,
		`% \input{macros/unused}`,
		`\input{evil.lua}`,
		`\addbibresource{evil.lua}`,
		`\input{../outside}`,
		`\input{missing}`,
		`\input{^^65mpty}`,
	}, "\n"))
	if diags != nil {
		t.Errorf("diagnostics = %+v", diags)
	}
	want := []TexInput{
		{Path: "empty.tex", TeX: true},
		{Path: "logo.png"},
		{Path: "macros/deep.tex", TeX: true, Source: `\input{macros/style}\addbibresource{refs.bib}`},
		{Path: "macros/style.tex", TeX: true, Source: `\input{macros/deep}\newcommand{\logo}{\includegraphics{logo}}`},
		{Path: "refs.bib"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("inputs:\n got  %+v\n want %+v", got, want)
	}
}

// A file is checked as TeX when any reference reads it as TeX, whichever comes first.
func TestCollectTexInputs_TeXWinsOverOtherReferences(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "plain"), "text")
	for _, src := range []string{`\includepdf{plain}\input{plain}`, `\input{plain}\includepdf{plain}`} {
		got, _ := CollectTexInputs(root, src)
		if want := []TexInput{{Path: "plain", TeX: true, Source: "text"}}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %+v, want %+v", src, got, want)
		}
	}
}

func TestCollectTexInputs_UnreadableFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	p := filepath.Join(root, "a.tex")
	writeFile(t, p, "x")
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(p); err == nil {
		t.Skip("this user or system reads a file without permission")
	}
	if _, diags := CollectTexInputs(root, `\input{a}`); len(diags) != 1 || diags[0].RuleCode != astRuleCode ||
		diags[0].Severity != SeverityError || diags[0].FilePath != "a.tex" {
		t.Errorf("diagnostics = %+v, want one PF-AST-004 error on a.tex", diags)
	}
}

func TestAssetRule_FileTypeTheBuildDoesNotCopy(t *testing.T) {
	t.Parallel()
	root := astProject(t, "luaotfload-main.lua", "fig.svg", "refs.txt", "FIG.PDF")
	assertAst(t, checkAstTex(root, strings.Join([]string{
		`\input{luaotfload-main.lua}`,
		`\addbibresource{luaotfload-main.lua}`,
		`\includegraphics{fig.svg}`,
		`\includegraphics{FIG.PDF}`, // the case of the extension does not matter
	}, "\n")), []astHit{
		{astTex, 1, 1, `\input file "luaotfload-main.lua" has a type the build does not copy`},
		{astTex, 2, 1, `\addbibresource file "luaotfload-main.lua" has a type`},
		{astTex, 3, 1, `\includegraphics file "fig.svg" has a type`},
	})
}

// Every command that reads a file as TeX (review of PR #249): a TeX file is collected and checked,
// and any other type is an error, so a file placed as an image or a bibliography cannot be run.
func TestOptionalReads(t *testing.T) {
	t.Parallel()
	root := astProject(t, "m/ok.tex", "evil.pdf", "evil.bib", "assets/evil.png")
	for _, cmd := range []string{
		`\InputIfFileExists{%s}{}{}`,
		`\makeatletter\@@input %s `,
		`\makeatletter\@input{%s}`,
		`\makeatletter\@iinput{%s}`,
		`\makeatletter\@input@{%s}`,
		`\openin3=%s `,
		`\openin 3 {%s}`,
		`\ExplSyntaxOn\file_input:n{%s}`,
		`\ExplSyntaxOn\file_if_exist_input:nTF{%s}{}{}`,
		`\ExplSyntaxOn\file_get:nnN{%s}{}\x`,
		`\ExplSyntaxOn\ior_open:Nn\g_my_ior{%s}`,
		"\\begin{verbatim}\n\\input{%s}\n\\end{verbatim}",
		`\ExplSyntaxOn\ior_open:cn{g_x}{%s}`,
		`\ExplSyntaxOn\ior_open:cnTF {g_x} {%s}{}{}`,
		"\\begin{verbatim}\n\\import* {./}{%s}\n\\end{verbatim}",
	} {
		read := func(file string) string { return strings.Replace(cmd, "%s", file, 1) }
		if got, _ := CollectTexInputs(root, read("m/ok")); len(got) != 1 || got[0].Path != "m/ok.tex" || !got[0].TeX {
			t.Errorf("%s: collected %+v, want m/ok.tex as TeX", cmd, got)
		}
		for _, file := range []string{"m/ok", "missing"} {
			if d := checkAstTex(root, read(file)); len(d) != 0 {
				t.Errorf("%s: %+v, want nothing", read(file), d)
			}
		}
		for _, file := range []string{"evil.pdf", "evil.bib", "assets/evil.png"} {
			d := checkAstTex(root, `\includegraphics{evil.pdf}\addbibresource{evil.bib}`+read(file))
			if len(d) != 1 || !strings.Contains(d[0].Message, "as TeX") || !strings.Contains(d[0].Message, file) {
				t.Errorf("%s: %+v, want one error", read(file), d)
			}
		}
		if d := checkAstTex(root, "% "+strings.ReplaceAll(read("evil.pdf"), "\n", "")); len(d) != 0 {
			t.Errorf("commented %s: %+v, want nothing", cmd, d)
		}
	}
	if d := checkAstTex(root, `\IfFileExists{evil.pdf}{}{}`); len(d) != 0 {
		t.Errorf("\\IfFileExists reads nothing: %+v", d)
	}
}

// LW-295: the commands of the import package, and the folders they add to the search.
func TestCollectTexInputs_Import(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const style = `\input{near}\subimport{deep/}{x}\newcommand\l{\includegraphics{logo}\includepdf{doc}}\addbibresource{r.bib}`
	const deep = `\input{deeper}\input{near}\subimport{./}{x}\import{other/}{y}`
	for name, text := range map[string]string{
		"macros/style.tex": style, "macros/near.tex": "n", "macros/logo.png": "", "macros/doc.pdf": "",
		"macros/r.bib": "", "macros/deep/x.tex": deep, "macros/deep/deeper.tex": "d",
		"deep/x.tex": "read when the folder is the project directory", "other/y.tex": `\input{../z}`,
	} {
		writeFile(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	paths := func(src string) (out []string) {
		got, diags := CollectTexInputs(root, src)
		if diags != nil {
			t.Errorf("%s: %+v", src, diags)
		}
		for _, in := range got {
			out = append(out, in.Path+" "+strings.Join(in.Dirs, ","))
		}
		return out
	}
	want := []string{
		"deep/x.tex deep,macros", "macros/deep/deeper.tex macros,macros/deep", "macros/deep/x.tex macros,macros/deep",
		"macros/doc.pdf ", "macros/logo.png ", "macros/near.tex macros,macros/deep", "macros/style.tex macros",
		"other/y.tex macros,macros/deep,other",
	}
	for _, src := range []string{
		`\import{macros/}{style}`, `\import{macros}{style.tex}`, `\import* {./macros/} {style}`,
		`\inputfrom{macros/}{style}`, `\subimport{macros/}{style}`, `\subinputfrom{macros/}{style}`,
		`\includefrom{macros/}{style}`, `\subincludefrom{macros/}{style}`,
	} {
		if got := paths(src); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got  %q\n want %q", src, got, want)
		}
	}
	for src, want := range map[string][]string{
		`\import{}{macros/near}`:                      {"macros/near.tex "},
		`\import{macros/}{near}\input{macros/near}`:   {"macros/near.tex macros"},
		`\input{macros/near}\import{macros/}{near}`:   {"macros/near.tex macros"},
		`% \import{macros/}{near}`:                    nil,
		`\import{\x}{near}\import{macros/}{\x}`:       nil,
		`\import{../}{near}\import{macros/}{missing}`: nil,
		`\newcommand\y[1]{\import{macros/}{#1}}`:      nil,
		`\import macros {near}`:                       nil,
	} {
		if got := paths(src); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %q, want %q", src, got, want)
		}
	}
}

// The folder of an import is searched before the project directory: real TeX reads a/a/f here. Both
// files are placed, and the type of both is checked.
func TestCollectTexInputs_ImportFolderFirst(t *testing.T) {
	t.Parallel()
	root := astProject(t, "a/f.tex", "a/a/f.tex", "a/a/g.tex", "a/b/a/h.tex", "a/e.tex", "a/a/e.tex.bib")
	for src, want := range map[string]string{
		`\import{a/}{f}`:    "a/a/f.tex a/f.tex",
		`\import*{a}{f}`:    "a/a/f.tex a/f.tex",
		`\subimport{a/}{f}`: "a/a/f.tex a/f.tex",
		`\import{a/}{g}`:    "a/a/g.tex",
		"\\begin{verbatim}\n\\import{a/}{g}\n\\end{verbatim}": "a/a/g.tex",
	} {
		got, _ := CollectTexInputs(root, src)
		var paths []string
		for _, in := range got {
			paths = append(paths, in.Path)
			if !slices.Equal(in.Dirs, []string{"a"}) {
				t.Errorf("%s: %s has folders %q, want a", src, in.Path, in.Dirs)
			}
		}
		if s := strings.Join(paths, " "); s != want {
			t.Errorf("%s: %s, want %s", src, s, want)
		}
		if d := checkAstTex(root, src); len(d) != 0 {
			t.Errorf("%s: %+v, want nothing", src, d)
		}
	}
	// In a file imported from a/b, its folder is searched for the whole path too.
	if d := (AssetRule{}).Check(Input{ProjectRoot: root, Source: `\import{a/}{h}`, SearchDirs: []string{"a/b"}}); len(d) != 0 {
		t.Errorf("nested: %+v, want nothing", d)
	}
}

// Files that all import each other: each ends with the folders of all.
func TestCollectTexInputs_AllImportEachOther(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const n = 30
	var all strings.Builder
	var dirs []string
	for i := range n {
		dirs = append(dirs, fmt.Sprintf("d%02d", i))
		fmt.Fprintf(&all, "\\import{%s/}{f}\n", dirs[i])
	}
	for _, d := range dirs {
		writeFile(t, filepath.Join(root, d, "f.tex"), all.String())
	}
	got, diags := CollectTexInputs(root, `\import{d00/}{f}`)
	if len(got) != n || diags != nil {
		t.Fatalf("%d inputs, diagnostics %+v; want %d and none", len(got), diags, n)
	}
	for _, in := range got {
		if !slices.Equal(in.Dirs, dirs) {
			t.Errorf("%s: folders %q, want all", in.Path, in.Dirs)
		}
	}
}

// A file that gets a folder after it was read is read again with it.
func TestCollectTexInputs_FolderFoundLater(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "a.tex"), `\input{b}`)
	writeFile(t, filepath.Join(root, "m", "b.tex"), "")
	writeFile(t, filepath.Join(root, "m", "c.tex"), `\input{a}`)
	got, _ := CollectTexInputs(root, `\input{a}\import{m/}{c}`)
	if len(got) != 3 || got[1].Path != "m/b.tex" {
		t.Errorf("inputs = %+v, want a.tex, m/b.tex and m/c.tex", got)
	}
}

// The folder is passed on through files that were already read, also when they do not find their own
// files in it.
func TestCollectTexInputs_FolderPassedOn(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for name, text := range map[string]string{
		"a.tex": `\input{b}`, "b.tex": `\input{c}`, "m/c.tex": "", "m/k.tex": `\input{a}`,
	} {
		writeFile(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	got, _ := CollectTexInputs(root, `\input{a}\import{m/}{k}`)
	if len(got) != 4 || got[2].Path != "m/c.tex" {
		t.Errorf("inputs = %+v, want a.tex, b.tex, m/c.tex and m/k.tex", got)
	}
}

// Each path is looked up once, and its message still names its own link.
func TestAssetRule_AbsoluteLinksSeenTwice(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	root := astProject(t, "real/x.tex")
	for _, l := range []string{"one", "two"} {
		if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, l)); err != nil {
			t.Fatal(err)
		}
	}
	assertAst(t, checkAstTex(root, "\\input{one/x}\n\\input{two/x}\n\\input{one/x}"), []astHit{
		{astTex, 1, 1, `through the symlink "one"`}, {astTex, 2, 1, `through the symlink "two"`}, {astTex, 3, 1, `through the symlink "one"`},
	})
}

func TestAssetRule_Import(t *testing.T) {
	t.Parallel()
	root := astProject(t, "m/ok.tex", "m/evil.bib", "m/evil.png", "ok.bib")
	check := func(src string, dirs ...string) []PreFlightDiagnostic {
		return AssetRule{}.Check(Input{ProjectRoot: root, FilePath: astTex, Source: src, SearchDirs: dirs})
	}
	assertAst(t, check(strings.Join([]string{
		`\import{m/}{ok}\subincludefrom{m}{ok}`,
		`\import{m/}{evil.bib}`,
		`\subimport{m}{evil.png}`,
		`\import{m/}{nope}`,
		`\import{../}{x}`,
		`\import{m^^2f}{ok}`,
		`\input{ok}`,
		`\newcommand\y[1]{\import{m/}{#1}}`,
		`\import* {m/} {nope}`,
	}, "\n")), []astHit{
		{astTex, 2, 1, `\import file "m/evil.bib" has a type the build does not copy`},
		{astTex, 3, 1, `\subimport file "m/evil.png" has a type`},
		{astTex, 4, 1, `\import file "m/nope" not found (tried "m/nope.tex", "m/nope")`},
		{astTex, 5, 1, `\import file "../x.tex" is outside project`},
		{astTex, 6, 1, `uses ^^ notation`},
		{astTex, 7, 1, `\input file "ok" not found`},
		{astTex, 9, 1, `\import file "m/nope" not found`},
	})
	// In a file imported from m.
	assertAst(t, check(strings.Join([]string{
		`\input{ok}\subimport{}{ok}\includegraphics{evil}\addbibresource{ok.bib}`,
		`\addbibresource{evil.bib}`,
		`\import{}{ok}`, // found in m, as TeX does
		`\input{evil.bib}`,
		`\InputIfFileExists{evil.png}{}{}`,
		`\input{nope}`,
		`\input{../x}`,
		`\subimport{../n/}{x}`,
		`\subimport{../../}{x}`,
		`\import{m/}{nope}`,
	}, "\n"), "m"), []astHit{
		{astTex, 2, 1, `\addbibresource file "evil.bib" not found`},
		{astTex, 4, 1, `\input file "m/evil.bib" has a type`},
		{astTex, 5, 1, `\InputIfFileExists reads "m/evil.png" as TeX`},
		{astTex, 6, 1, `\input file "nope" not found (tried "nope.tex", "nope", "m/nope.tex", "m/nope")`},
		{astTex, 7, 1, `\input file "m/../x.tex" goes through "..", which TeX refuses`},
		{astTex, 8, 1, `\subimport file "m/../n/x.tex" goes through ".."`},
		{astTex, 9, 1, `\subimport file "../../x.tex" is outside project`},
		{astTex, 10, 1, `\import file "m/nope" not found (tried "m/nope.tex", "m/nope")`},
	})
}

func TestInputClashes_NamesThatDifferOnlyInCase(t *testing.T) {
	t.Parallel()
	d := inputClashes([]TexInput{{Path: "macros/Style.tex"}, {Path: "macros/a.tex"}, {Path: "macros/style.tex"}}, nil)
	if len(d) != 1 || d[0].FilePath != "macros/style.tex" || d[0].Severity != SeverityError {
		t.Errorf("diagnostics = %+v, want one error on macros/style.tex", d)
	}
}

func TestInputNameClash(t *testing.T) {
	t.Parallel()
	gen := []string{"custom.tex", "main-one.tex"}
	for p, want := range map[string]string{
		"custom.tex":            "custom.tex",
		"Custom.TEX":            "custom.tex",
		"custom.tex/x.tex":      "custom.tex",
		"main-one.pdf":          "main-one.tex",
		"main-one.bib":          "",
		"macros/custom.tex":     "",
		"figs/main-one.pdf":     "",
		"preambles/custom2.tex": "",
	} {
		if got := InputNameClash(p, gen); got != want {
			t.Errorf("InputNameClash(%q) = %q, want %q", p, got, want)
		}
	}
}

// The files a custom preamble reads get the same rules as the preamble, on their own names.
func TestRunner_CustomPreamble_ChecksTheFilesItReads(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, preamble, deep string
		want                 []string
	}{
		{"clean", `\input{macros/style}`, `\newcommand{\x}{y}`, nil},
		{"lua", `\input{macros/style}`, `\directlua{os.exit()}`, []string{"macros/deep.tex|1:1|error|PF-DOC-006|"}},
		{"unbalanced", `\input{macros/style}`, `\newcommand{\x}{y`, []string{"macros/deep.tex|"}},
		{"import", `\import{macros/}{style}`, `\input{style}`, nil},
		{"import, missing file", `\import{macros/}{style}`, `\input{nope}`, []string{"macros/deep.tex|1:1|error|PF-AST-004|"}},
		{"missing file", `\input{macros/style}`, `\input{nope}`, []string{"macros/deep.tex|1:1|error|PF-AST-004|"}},
		{"outside", `\input{macros/style}`, `\includegraphics{../x.png}`, []string{"macros/deep.tex|1:1|error|PF-AST-004|"}},
		{"name of the unit", `\input{main}`, "", []string{"main.tex|0:0|error|PF-AST-004|"}},
		{"name of the preamble", `\input{custom}`, "", []string{"custom.tex|0:0|error|PF-AST-004|"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := openRunFixture(t, func(dir string) {
				for name, text := range map[string]string{
					"preambles/custom.tex": tc.preamble, "macros/style.tex": `\input{macros/deep}`,
					"macros/deep.tex": tc.deep, "main.tex": "x", "custom.tex": "x",
				} {
					writeFile(t, filepath.Join(dir, filepath.FromSlash(name)), text)
				}
			})
			asm := WithTexAssembler(fixedAssembler(GeneratedFile{Name: "custom.tex", Content: tc.preamble}, "x"))
			rep := mustRun(t, NewRunner(s, nil, asm), runProfile(domain.PreambleSourceCustomFile, runCompAll, "lualatex", "preambles/custom.tex"))
			got := render(rep.Diagnostics)
			if len(got) != len(tc.want) || rep.Blocked != (tc.want != nil) {
				t.Fatalf("blocked %v, diagnostics %q, want %q", rep.Blocked, got, tc.want)
			}
			for i, w := range tc.want {
				if !strings.HasPrefix(got[i], w) {
					t.Errorf("diagnostic %q, want prefix %q", got[i], w)
				}
			}
		})
	}
}
