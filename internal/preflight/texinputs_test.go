package preflight

import (
	"os"
	"path/filepath"
	"reflect"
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
