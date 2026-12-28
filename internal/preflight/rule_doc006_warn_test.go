package preflight

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func docWarningsOf(src string) []PreFlightDiagnostic {
	return bySeverity(checkDocAll(src), SeverityWarning)
}

// TestDocumentBoundaryRule_Warnings covers each construct that the errors
// cannot follow: a warning at each position. A bare `\input` or `\write` in
// some of them is an error too, at its own position.
func TestDocumentBoundaryRule_Warnings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want []docPos
		msg  string // substring of the first message
	}{
		{"catcode", "x\n  \\catcode`\\|=0 ", []docPos{{2, 3}}, "`\\catcode`"},
		{"catcode table", `\catcodetable3 `, []docPos{{1, 1}}, "`\\catcodetable`"},
		{"expl3 catcode", `\char_set_catcode_escape:N \Q`, []docPos{{1, 1}}, "`\\char_set_catcode_escape:N`"},
		{"expl3 rescan", `\tl_set_rescan:Nnn\l_x_tl{}{a}\tl_rescan:nn{}{a}`, []docPos{{1, 1}, {1, 31}}, "changes how TeX reads"},
		{"scantokens", `\scantokens{a}\scantextokens{a}`, []docPos{{1, 1}, {1, 15}}, "`\\scantokens`"},
		{"csname", `\csname foo\endcsname\begincsname bar\endcsname`, []docPos{{1, 1}, {1, 22}}, "`\\csname`"},
		{"name wrappers", `\UseName{foo}\@nameuse{bar}\use:c{foo}\cs:w foo\cs_end:`, []docPos{{1, 1}, {1, 14}, {1, 28}, {1, 39}}, "`\\UseName`"},
		{"let", `\let\x\input\let\y=\write`, []docPos{{1, 1}, {1, 13}}, "`\\let`"},
		{"let target", `\let\immediate\relax`, []docPos{{1, 1}}, "`\\let`"},
		{"let at name", `\makeatletter\let\x\@@input`, []docPos{{1, 14}}, "`\\let`"},
		{"def body", `\def\x#1{a{\openin3=a }}`, []docPos{{1, 1}}, "`\\def`"},
		{"def target", `\gdef\input{x}\xdef\x{\immediate}\edef\y{\input a }`, []docPos{{1, 1}, {1, 15}, {1, 34}}, "`\\gdef`"},
		{"newcommand", `\newcommand*{\x}[1]{\input{a}}`, []docPos{{1, 1}}, "`\\newcommand`"},
		{"document command", `\NewDocumentCommand\x{m}{\input{a}}`, []docPos{{1, 1}}, "`\\NewDocumentCommand`"},
		{"expl3 alias", `\cs_set_eq:NN\x\input\cs_new:Npn\x_y:n#1{\input{a}}`, []docPos{{1, 1}, {1, 22}}, "`\\cs_set_eq:NN`"},
		{"expansion", `\romannumeral0 \number1\the\x\numexpr1\relax\unexpanded{a}\detokenize{a}\chardef\x=1`,
			[]docPos{{1, 1}, {1, 16}, {1, 24}, {1, 30}, {1, 45}, {1, 59}, {1, 73}}, "`\\romannumeral`"},
		{"conditionals", `\ifnum1=1 a\else b\fi\ifx\a\b\fi`, []docPos{{1, 1}, {1, 22}}, "`\\ifnum`"},
		{"write body", `\write3{a\foo}\immediate\write3{\@backslashchar x}`, []docPos{{1, 1}, {1, 15}}, "control sequence"},
		{"expl3 writers", `\iow_open:Nn\a{x}\__iow_open_stream:Nn\a{x}\__kernel_iow_open:Nn\a{x}\iow_now:Nn\a{x}`,
			[]docPos{{1, 1}, {1, 18}, {1, 44}, {1, 70}}, "opens or writes a file"},
		{"expl3 inputs", `\file_input:n{a}\file_if_exist_input:n{a}\__file_input:n{a}`, []docPos{{1, 1}, {1, 17}, {1, 42}}, "reads a file"},
		{"passed options", `\PassOptionsToPackage{\x}{a}\PassOptionsToClass{a}{\x}\PassOptionsToPackage\x{a}`,
			[]docPos{{1, 1}, {1, 29}, {1, 55}}, "`\\PassOptionsToPackage`"},
		{"package date", "\\usepackage{a}[\\x]\\RequirePackage[b]{a}%\n [\\x]", []docPos{{1, 1}, {1, 19}}, "date argument"},
		{"token register", `\toks0{\let}\toks1={\input}\toks\x{a\pdf@x\def}\toks\my@x{\let}`, []docPos{{1, 1}, {1, 13}, {1, 28}, {1, 48}}, "stores a command"},
		{"after group", `{\aftergroup\let}\afterassignment\input`, []docPos{{1, 2}, {1, 18}}, "stores a command"},
		{"token list", `\tl_set:Nn\l_x_tl{\let}\l_x_tl\tl_gput_right:Nn \l_x_tl {\input}`, []docPos{{1, 1}, {1, 31}}, "stores a command"},
		{"c argument", `\exp_args:Nc\x{foo\y}\cs_set:cpn{\x}{a}\exp_args:Nc\x\y`, []docPos{{1, 1}, {1, 22}, {1, 40}}, "not literal"},
		// LW-319.
		{"etoolbox names", `\csuse{foo}\letcs\x{foo}\csletcs{x}{y}\cslet{x}\y\csdef{x}{a}`, []docPos{{1, 1}, {1, 12}, {1, 25}, {1, 39}, {1, 50}}, "builds a command from its name"},
		{"ExpandArgs", `\ExpandArgs{Nc}\foo\x{bar}\ExpandArgs{\x}\foo{a}`, []docPos{{1, 1}, {1, 27}}, "`\\ExpandArgs`"},
		{"category code tables", `\cctab_select:N\x`, []docPos{{1, 1}}, "changes how TeX reads"},
		{"case codes", "\\lccode`\\~=`\\| \\lowercase{a}\\uccode`a=`b \\uppercase{a}", []docPos{{1, 1}, {1, 29}}, "`\\lccode`"},
		{"hooks", `\AtBeginDocument{a\let}\AddToHook{x}[y]{\let\a}\everypar={\input }\AtEndDocument\expandafter{\def\x}`,
			[]docPos{{1, 1}, {1, 24}, {1, 48}, {1, 67}}, "ends its code"},
		{"expl3 lists", `\seq_put_right:Nn\x{\let}\clist_put_left:Nn\x{\input}\prop_put:Nnn\x{a}{\let}`, []docPos{{1, 1}, {1, 26}, {1, 54}}, "stores a command"},
		{"expanded register", `\toks0\expandafter{\let}\toks\expandafter1{\let}`, []docPos{{1, 1}, {1, 25}}, "stores a command"},
		{"after carets", `\^^63atcode1=2`, []docPos{{1, 1}}, "`\\catcode`"},
		{"comment and verbatim", "% \\catcode1=2\n\\begin{verbatim}\\scantokens{}\\end{verbatim}", []docPos{{1, 3}, {2, 17}}, "`\\catcode`"},
		{"unclosed body", `\def\x{\input a `, []docPos{{1, 1}}, "`\\def`"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := docWarningsOf(tc.src)
			if fmt.Sprint(positions(got)) != fmt.Sprint(tc.want) {
				t.Fatalf("positions = %v, want %v\n%+v", positions(got), tc.want, got)
			}
			if !strings.Contains(got[0].Message, tc.msg) {
				t.Errorf("message %q does not contain %q", got[0].Message, tc.msg)
			}
			for _, d := range got {
				if d.RuleCode != "PF-DOC-006" || d.FilePath != "preambles/custom.tex" || d.Suggestion == "" {
					t.Errorf("bad diagnostic %+v", d)
				}
			}
			for _, d := range checkDoc(tc.src) {
				if d.Suggestion != suggestFile && d.Suggestion != suggestWrite {
					t.Errorf("unexpected error %+v", d)
				}
			}
		})
	}
}

// TestDocumentBoundaryRule_WarnedRepros runs the bypasses that the reviews
// of PRs #13, #17, #20 and #67 left to these warnings. The two that build
// `\write` from a literal name are errors since LW-159.
func TestDocumentBoundaryRule_WarnedRepros(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"\\catcode`\\|=0 |immediate|write18{ls}",
		`\immediate\csname write\endcsname18{ls}`,
		`\makeatletter\@nameuse{write}18{ls}`,
		`\edef\n{pdf obj}\csname\n\endcsname`,
		`\def\p{pdf}\csname\p obj\endcsname`,
		"\\catcode`\\Q=0 Qpdfobj file{/etc/hostname}",
		`\toks0{\let}\the\toks0\x\pdfobj`,
		`{\aftergroup\let}\x\input`,
		`\ExplSyntaxOn\tl_set:Nn\l_x_tl{\let}\l_x_tl\x\input`,
	} {
		literal := strings.Contains(src, "write\\endcsname") || strings.Contains(src, "{write}")
		if got := docWarningsOf(src); (len(got) == 0) != literal || (literal && checkDoc(src) == nil) {
			t.Errorf("%q: got %+v", src, checkDocAll(src))
		}
	}
}

// TestDocumentBoundaryRule_NoWarning checks ordinary preambles and forms
// near the warned ones.
func TestDocumentBoundaryRule_NoWarning(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"\\usepackage{fontspec}\n\\setmainfont{TeX Gyre Pagella}\n\\usepackage[a5paper,margin=2cm]{geometry}\n" +
			"\\newcommand{\\abs}[1]{\\left|#1\\right|}\n\\input{chapters/x}\n\\AtEndDocument{\\clearpage}\n",
		`\let\oldsection\section \renewcommand\section{\oldsection}`,
		`\makeatletter\renewcommand\@makefnmark{\hbox{x}}\makeatother`,
		`\newif\ifdraft \drafttrue \ifdraft a\fi \thepage \numberwithin{a}{b}`,
		`\newwrite\log \immediate\write3{hello}\immediate\closeout3`,
		`\PassOptionsToPackage{dvipsnames,a={b c}}{xcolor}\PassOptionsToClass {a4paper} {book}`,
		`\usepackage{x}[2020/01/01 v1.2]\usepackage[a]{b} [2020-01-01]\usepackage{x}\foo[\y]`,
		`{\let\x\PassOptionsToClass}\foo`,
		`\toks0{a\foo}\aftergroup\foo\aftergroup{\let}`,
		`\tl_set:Nn\l_x_tl{a\foo}\tl_set_eq:NN\l_x_tl\l_y_tl{\input{a}}`,
		`\exp_args:Nc\x{foo}{\y}\cs_new:Npn\my_a:n#1{#1}\file_if_exist:nTF{x}{}{}`,
		"\\lccode`a=`b \\uppercase{a}", "\\lowercase{a}\\uccode`a=`b",
		`\ExpandArgs{Nno}\foo\x{bar}{\y}`,
		`\AtBeginDocument{\let\a\b\input{x}\def\x{a}}\everypar{\setbox0\lastbox}\AtEndDocument{\clearpage}`,
		`\AddToHook{begindocument}{\foo}\AtBeginEnvironment{quote}{\small}{\let}`,
		`\AtBeginEnvironment{\let}{a}\tl_set:Nn{\let}{a}`,
		`\seq_put_right:Nn\x{a\foo}\seq_new:N\x{\let}`,
		`\def\x{a}{\input{b}}\let\a\b\input{c}`,
	} {
		if got := docWarningsOf(src); got != nil {
			t.Errorf("%q: unexpected warnings %+v", src, got)
		}
	}
}

// TestDocumentBoundaryRule_ErrorWins checks that a construct with an error
// gets no warning too, and that a warning next to it stays.
func TestDocumentBoundaryRule_ErrorWins(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		`\csname write18\endcsname`:                       "[error 1]",
		`\usepackage{\romannumeral0 x}`:                   "[error 1]",
		`\input{\the\x}`:                                  "[error 1]",
		`\use:c{pdfobj}`:                                  "[error 1]",
		`\csuse{write}18{\x}`:                             "[error 1]",
		`\ExpandArgs {c} \immediate {write}18{\x}`:        "[error 1]",
		`\letcs\x{write}`:                                 "[error 1]",
		`\csletcs{x}{input}`:                              "[error 1]",
		`\cslet{x}\y\csdef{write18}{a}`:                   "[warning 1 error 12]",
		`\ExpandArgs{c}\immediate{write}18{\x}`:           "[error 1]",
		`\ExpandArgs{Nc}\let\x{pdfobj}`:                   "[error 1 error 16]",
		`\file_input:n\x`:                                 "[error 1]",
		`\usepackage[\x]{a}[\y]`:                          "[error 1]",
		`\immediate\write18{\x}`:                          "[error 1]",
		`\number1\write18{\x}\the\x`:                      "[warning 1 error 9 warning 21]",
		`\input{\catcode1=2 }`:                            "[error 1 warning 8]",
		"\\catcode`\\|=0 \\directlua{x}\\scantokens{\\x}": "[warning 1 error 15 warning 28]",
	} {
		var got []string
		for _, d := range checkDocAll(src) {
			got = append(got, fmt.Sprint(d.Severity, " ", d.Column))
		}
		if fmt.Sprint(got) != want {
			t.Errorf("%q: got %v, want %s", src, got, want)
		}
	}
}

// TestDocumentBoundaryRule_WarningsLargeInputs checks that nested and
// repeated constructs finish quickly: a scan of every nested group would
// take minutes.
func TestDocumentBoundaryRule_WarningsLargeInputs(t *testing.T) {
	const n = 20_000
	for _, unit := range []string{
		`\def\x{`, `\let\x{`, `\write3{`, `\toks0{`, `\tl_set:Nn\x{`, `\exp_args:Ncccc{`, `\cs_set:cpn{`,
		`\PassOptionsToPackage{`, `\usepackage{a}[`, "%\\usepackage{a}\n", `\aftergroup`, `\toks`, `\the`, `\csname`,
		`\AtBeginDocument{`, `\AddToHook{a}[`, `\everypar{\let`, `\ExpandArgs{c}`, `\letcs\x{`, `\seq_put_right:Nn\x{`, `\let `, `{\def\x`,
	} {
		start := time.Now()
		_ = docWarningsOf(strings.Repeat(unit, n))
		_ = docWarningsOf(strings.Repeat(unit, n) + strings.Repeat("}", n))
		if d := time.Since(start); d > 20*time.Second {
			t.Errorf("%q: %v", unit, d)
		} else {
			t.Logf("%q: %v", unit, d)
		}
	}
}
