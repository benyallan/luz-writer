package preflight

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

type docPos struct{ line, col int }

// checkDocAll returns every finding on src, warnings included.
func checkDocAll(src string) []PreFlightDiagnostic {
	return DocumentBoundaryRule{}.Check(Input{EngineID: "lualatex", FilePath: "preambles/custom.tex", Source: src})
}

// checkDoc returns the errors on src; rule_doc006_warn_test.go covers the
// warnings.
func checkDoc(src string) []PreFlightDiagnostic { return bySeverity(checkDocAll(src), SeverityError) }

// bySeverity returns the diagnostics of severity s, or nil.
func bySeverity(ds []PreFlightDiagnostic, s DiagnosticSeverity) []PreFlightDiagnostic {
	var out []PreFlightDiagnostic
	for _, d := range ds {
		if d.Severity == s {
			out = append(out, d)
		}
	}
	return out
}

func positions(d []PreFlightDiagnostic) []docPos {
	var p []docPos
	for _, x := range d {
		p = append(p, docPos{x.Line, x.Column})
	}
	return p
}

func TestDocumentBoundaryRule_Code(t *testing.T) {
	var r Rule = DocumentBoundaryRule{}
	if r.Code() != "PF-DOC-006" {
		t.Fatalf("Code() = %q", r.Code())
	}
}

// TestDocumentBoundaryRule_Forbidden covers each construct outside the
// D-21 allowlist: each one is exactly one error at the given position
// (1-based line, UTF-16 column).
func TestDocumentBoundaryRule_Forbidden(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want []docPos
		msg  string // substring of the message
	}{
		{"begin document", `\begin{document}`, []docPos{{1, 1}}, "`\\begin{document}`"},
		{"end document", "x\n  \\end{document}", []docPos{{2, 3}}, "`\\end{document}`"},
		{"begin document spaced", `\begin  {document}`, []docPos{{1, 1}}, "`\\begin{document}`"},
		{"begin enddocument", `\begin{enddocument}`, []docPos{{1, 1}}, "enddocument"},
		{"env name with spaces", `\begin{ document }`, []docPos{{1, 1}}, "literal environment name"},
		{"env name not braced", `\def\x{document}\begin\x`, []docPos{{1, 17}}, "literal environment name"},
		{"env name with command", `\begin{docu\empty ment}`, []docPos{{1, 1}}, "literal environment name"},
		{"env name with comment", "\\begin{docu%\nment}", []docPos{{1, 1}}, "literal environment name"},
		{"env name hidden brace", "\\begin{docu%}\nment}", []docPos{{1, 1}}, "literal environment name"},
		{"documentclass", `\documentclass[a4paper]{article}`, []docPos{{1, 1}}, "`\\documentclass`"},
		{"documentstyle", `\documentstyle{article}`, []docPos{{1, 1}}, "`\\documentstyle`"},
		{"bare document macro", `\usepackage{x}\document`, []docPos{{1, 15}}, "`\\document`"},
		{"bare enddocument macro", `\enddocument`, []docPos{{1, 1}}, "`\\enddocument`"},
		{"write18", `\write18{rm -rf x}`, []docPos{{1, 1}}, "`\\write` stream"},
		{"immediate write18 is one error", `\immediate\write18{ls}`, []docPos{{1, 1}}, "`\\immediate``\\write` stream"},
		{"immediate spaced write18", "\\immediate \\write 18 {ls}", []docPos{{1, 1}}, "immediate"},
		{"write named stream", `\newwrite\myfile \immediate\write\myfile{x}`, []docPos{{1, 18}}, "`\\write` stream"},
		{"write stream 16", `\write16{x}`, []docPos{{1, 1}}, "`\\write` stream"},
		{"write without brace", `\write3 x`, []docPos{{1, 1}}, "`\\write` stream"},
		{"ShellEscape", `\ShellEscape{ls}`, []docPos{{1, 1}}, "`\\ShellEscape`"},
		{"DelayedShellEscape", `\DelayedShellEscape{ls}`, []docPos{{1, 1}}, "`\\DelayedShellEscape`"},
		{"directlua harmless", `\directlua{texio.write_nl("hi")}`, []docPos{{1, 1}}, "`\\directlua` runs Lua"},
		{"latelua", `\latelua{x()}`, []docPos{{1, 1}}, "Lua"},
		{"luaexec", `\luaexec{x()}`, []docPos{{1, 1}}, "Lua"},
		{"luadirect", `\luadirect{x()}`, []docPos{{1, 1}}, "Lua"},
		{"luacode env", "\\begin{luacode}\nlocal f = 1\n\\end{luacode}", []docPos{{1, 1}}, "`\\begin{luacode}` runs Lua"},
		{"luacode star env", "\\begin{luacode*}\nx()\n\\end{luacode*}", []docPos{{1, 1}}, "luacode*"},
		{"csname write18", `\csname write18\endcsname{ls}`, []docPos{{1, 1}}, "`\\csname write18\\endcsname`"},
		{"csname write then 18", `\csname write\endcsname18{ls}`, []docPos{{1, 1}}, "`\\csname write\\endcsname`"},
		{"csname documentclass", `\csname documentclass\endcsname{article}`, []docPos{{1, 1}}, "documentclass"},
		{"csname directlua", `\csname directlua\endcsname{x()}`, []docPos{{1, 1}}, "directlua"},
		{"input pipe", `\input|"ls"`, []docPos{{1, 1}}, "`\\input` must name a literal file"},
		{"input braced pipe", `\input{|"ls"}`, []docPos{{1, 1}}, "literal file"},
		{"input quoted pipe", `\input"|ls"`, []docPos{{1, 1}}, "literal file"},
		{"input macro", `\input{\jobname-x}`, []docPos{{1, 1}}, "literal file"},
		{"at-at-input pipe", `\makeatletter\@@input|"ls"`, []docPos{{1, 14}}, "`\\@@input`"},
		{"include pipe", `\include{|ls}`, []docPos{{1, 1}}, "`\\include`"},
		{"InputIfFileExists pipe", `\InputIfFileExists{|ls}{}{}`, []docPos{{1, 1}}, "InputIfFileExists"},
		{"IfFileExists pipe", `\IfFileExists{|ls}{}{}`, []docPos{{1, 1}}, "IfFileExists"},
		{"openin pipe", `\immediate\openin3=|"ls"`, []docPos{{1, 1}}, "`\\immediate``\\openin`"},
		{"openin pipe no equals", `\openin3 |ls`, []docPos{{1, 1}}, "`\\openin`"},
		{"openout pipe", `\immediate\openout5=|"cat > x"`, []docPos{{1, 1}}, "`\\openout`"},
		{"usepackage pipe", `\usepackage{a,|ls}`, []docPos{{1, 1}}, "`\\usepackage` must name literal packages"},
		{"pipe after active char", `\newcommand\x{~|ls}`, []docPos{{1, 16}}, "`|`"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := checkDoc(tc.src)
			if fmt.Sprint(positions(got)) != fmt.Sprint(tc.want) {
				t.Fatalf("positions = %v, want %v\n%+v", positions(got), tc.want, got)
			}
			for _, d := range got {
				if d.RuleCode != "PF-DOC-006" || d.Severity != SeverityError || d.FilePath != "preambles/custom.tex" || d.Suggestion == "" {
					t.Errorf("bad diagnostic %+v", d)
				}
				if !strings.Contains(d.Message, tc.msg) {
					t.Errorf("message %q does not contain %q", d.Message, tc.msg)
				}
			}
		})
	}
}

// expectOneError asserts that src yields exactly one PF-DOC-006 error.
func expectOneError(t *testing.T, src string) {
	t.Helper()
	if got := checkDoc(src); len(got) != 1 {
		t.Errorf("%q: %d findings, want 1: %+v", src, len(got), got)
	}
}

// TestDocumentBoundaryRule_ReviewF1 covers finding F1 of review 1 (PR #17):
// NUL and DEL, which TeX drops, must not separate characters.
func TestDocumentBoundaryRule_ReviewF1(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"\\immediate\\write1^^@8{x}", "\\immediate\\write^^@18{x}", "\\immediate\\write1^^?8{x}",
		"\\immediate\\write`^^@^^R{x}", "\\immediate\\write1\x008{x}", "\\immediate\\write1\x7f8{x}",
		"\\input^^@|x", "\\input\"^^@|x\"", "\\input{^^@|x}", "\\input^^?|x", "\\input\x00|x",
		"\\openin3=^^@|x", "\\openin3 ^^@|x", "\\openin3^^@|x", "\\immediate\\openout5=^^@|x",
		"\\begin{docu^^@ment}", "\\begin{^^@document}", "\\begin{document^^@}", "\\begin{docu^^?ment}",
		"\\begin{docu\x00ment}", "\\begin^^@{document}",
	} {
		expectOneError(t, src)
	}
	// NUL and DEL inside an allowed construct are dropped, not rejected.
	for _, src := range []string{"\\write3^^@{x}", "\\begin{cen^^@ter}", "\\input{chap^^?ters/x}"} {
		if got := checkDoc(src); got != nil {
			t.Errorf("%q: unexpected findings %+v", src, got)
		}
	}
}

// TestDocumentBoundaryRule_ReviewF2 covers F2: a pipe after a hex or
// alphabetic-constant stream number.
func TestDocumentBoundaryRule_ReviewF2(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`\immediate\openout"A|x`, "\\immediate\\openout`^^E|x", "\\immediate\\openout`^^@^^E|x",
		`\openin"A|x`, `\openin"F|x`, "\\openin`^^C|x", "\\openin`A|x", "\\openin`a|x", "\\openin`\\a|x",
		`\openin'7|x`, `\immediate\openout"B ^^@|x`, "\\immediate\\openout`\\^^E|x",
	} {
		expectOneError(t, src)
	}
}

// TestDocumentBoundaryRule_ReviewF3 covers F3: control sequences around a
// literal 18 in a \write stream.
func TestDocumentBoundaryRule_ReviewF3(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`\write\empty18{x}`, `\write1\empty8{x}`, `\write\expandafter18{x}`, `\write\noexpand18{x}`,
		`\write\string18{x}`, `\write\number18{x}`, `\write\romannumeral0 18{x}`, `\write\iftrue18\fi{x}`,
		`\write1\iftrue8\fi{x}`, `\write"1\empty2{x}`, `\write'2\empty2{x}`, "\\write\\string`^^R{x}",
		`\expandafter\immediate\expandafter\write\expandafter1\string8{x}`, `\write\numexpr18\relax{x}`,
		`\write\the\numexpr18\relax{x}`, `\write\ifnum1=1 18\fi{x}`, `\write\unexpanded{18}{x}`,
		`\write\detokenize{18}{x}`, `\write\numexpr 9+9\relax{x}`, `\chardef\s=18 \write\s{x}`,
		"\\write1%\n8{x}", `\write+18{x}`, `\write"12{x}`, `\write'22{x}`, "\\write`^^R{x}",
	} {
		expectOneError(t, src)
	}
}

// TestDocumentBoundaryRule_ReviewF6 covers F6: an active `~` before a pipe.
func TestDocumentBoundaryRule_ReviewF6(t *testing.T) {
	t.Parallel()
	for _, src := range []string{`\openin3 =~|x`, `\input~|x`, `\input{~|x}`, `\IfFileExists{~|x}{}{}`} {
		expectOneError(t, src)
	}
}

// reviewHarnessCases are every preamble of the review 1 harness
// (adv.py), with its kind: sh (\write18), pin (\input pipe), poi
// (\openin pipe), pout (\openout pipe), doc (document boundary) and lua.
// Each one is outside the D-21 allowlist, whether or not TeX ran it.
var reviewHarnessCases = []struct{ kind, src string }{
	{"sh", "\\immediate\\write18{echo HIT}"},
	{"sh", "\\immediate\\write\\empty18{echo HIT}"},
	{"sh", "\\immediate\\write1\\empty8{echo HIT}"},
	{"sh", "\\immediate\\write\\expandafter18{echo HIT}"},
	{"sh", "\\immediate\\write\\number18{echo HIT}"},
	{"sh", "\\immediate\\write\\romannumeral0 18{echo HIT}"},
	{"sh", "\\immediate\\write\\string18{echo HIT}"},
	{"sh", "\\immediate\\write\\noexpand18{echo HIT}"},
	{"sh", "\\immediate\\write1\\relax8{echo HIT}"},
	{"sh", "\\immediate\\write{18}{echo HIT}"},
	{"sh", "\\immediate\\write\\numexpr18\\relax{echo HIT}"},
	{"sh", "\\immediate\\write 1 8{echo HIT}"},
	{"sh", "\\immediate\\write\"0012{echo HIT}"},
	{"sh", "\\immediate\\write\"1\\empty2{echo HIT}"},
	{"sh", "\\immediate\\write'2\\empty2{echo HIT}"},
	{"sh", "\\immediate\\write+-+-18{echo HIT}"},
	{"sh", "\\immediate\\write1^^@8{echo HIT}"},
	{"sh", "\\immediate\\write1\u00008{echo HIT}"},
	{"sh", "\\immediate\\write^^@18{echo HIT}"},
	{"sh", "\\immediate\\write1^^?8{echo HIT}"},
	{"sh", "\\immediate\\write1\u007f8{echo HIT}"},
	{"sh", "\\immediate\\write^^M\n18{echo HIT}"},
	{"sh", "\\immediate\\write^^I18{echo HIT}"},
	{"sh", "\\immediate\\write`^^@^^R{echo HIT}"},
	{"sh", "\\immediate\\write`\\^^R{echo HIT}"},
	{"sh", "\\immediate\\write\\the\\numexpr18\\relax{echo HIT}"},
	{"sh", "\\immediate\\write\\ifnum1=1 18\\fi{echo HIT}"},
	{"sh", "\\immediate\\write\\iftrue18\\fi{echo HIT}"},
	{"sh", "\\immediate\\write1\\iftrue8\\fi{echo HIT}"},
	{"sh", "\\immediate\\write\\csname\\endcsname18{echo HIT}"},
	{"sh", "\\immediate\\write\\unexpanded{18}{echo HIT}"},
	{"sh", "\\immediate\\write\\detokenize{18}{echo HIT}"},
	{"sh", "\\expandafter\\immediate\\expandafter\\write\\expandafter1\\string8{echo HIT}"},
	{"sh", "\\immediate\\write^^^^0031^^^^0038{echo HIT}"},
	{"sh", "\\immediate\\write^^^^^^00003118{echo HIT}"},
	{"sh", "\\immediate\\write\\string`^^R{echo HIT}"},
	{"sh", "\\immediate\\write`^^R{echo HIT}"},
	{"sh", "\\immediate\\write ` ^^R{echo HIT}"},
	{"sh", "\\directlua{tex.sprint(\"\\\\immediate\\\\write18{echo HIT}\")}{echo HIT}"},
	{"pin", "\\input|x"},
	{"pin", "\\input^^@|x"},
	{"pin", "\\input\u0000|x"},
	{"pin", "\\input\"^^@|x\""},
	{"pin", "\\input{^^@|x}"},
	{"pin", "\\input{ |x}"},
	{"pin", "\\input\"\"|x"},
	{"pin", "\\InputIfFileExists{|x}{}{}"},
	{"pin", "\\expandafter\\input\\string|x"},
	{"pin", "\\input\\empty|x"},
	{"pin", "\\input\"\" |x"},
	{"pin", "\\input^^?|x"},
	{"poi", "\\openin3=|x"},
	{"poi", "\\openin\"A|x"},
	{"poi", "\\openin\"F|x"},
	{"poi", "\\openin`^^C|x"},
	{"poi", "\\openin`A|x"},
	{"poi", "\\openin`a|x"},
	{"poi", "\\openin3=^^@|x"},
	{"poi", "\\openin3 ^^@|x"},
	{"poi", "\\openin`\\a|x"},
	{"poi", "\\openin'7|x"},
	{"poi", "\\openin3^^@|x"},
	{"poi", "\\openin\\numexpr3\\relax|x"},
	{"poi", "\\openin3 =~|x"},
	{"pout", "\\immediate\\openout5=|x"},
	{"pout", "\\immediate\\openout\"A|x"},
	{"pout", "\\immediate\\openout`^^E|x"},
	{"pout", "\\immediate\\openout`\\^^E|x"},
	{"pout", "\\immediate\\openout5=^^@|x"},
	{"pout", "\\immediate\\openout\"B ^^@|x"},
	{"pout", "\\immediate\\openout`^^@^^E|x"},
	{"doc", "\\begin{document}"},
	{"doc", "\\begin{\\romannumeral0 document}"},
	{"doc", "\\begin{^^@document}"},
	{"doc", "\\begin{docu^^@ment}"},
	{"doc", "\\begin{docu\u0000ment}"},
	{"doc", "\\begin{docu^^?ment}"},
	{"doc", "\\begin{\\ifnum1=1 document\\fi}"},
	{"doc", "\\begin{documen\\string t}"},
	{"doc", "\\expandafter\\begin\\expandafter{\\romannumeral-`0document}"},
	{"doc", "\\begin{\\romannumeral-`0document}"},
	{"doc", "\\begin{document^^@}"},
	{"doc", "\\begin^^@{document}"},
	{"doc", "\\begin{\\iffalse x\\fi document}"},
	{"doc", "\\begin{\\ifcase0 document\\fi}"},
	{"doc", "\\begin{\\ifcat aa document\\fi}"},
	{"doc", "\\begin{\\if dd ocument\\fi}"},
	{"doc", "\\begin{\\if dddocument\\fi}"},
	{"lua", "\\directlua{texio.write_nl(\"PL=\" .. type(package.loadlib) .. \"/\" .. type(ffi) .. \"/\" .. type(os.kpsepopen) .. \"/\" .. tostring(status.shell_escape))}"},
}

func TestDocumentBoundaryRule_ReviewHarness(t *testing.T) {
	t.Parallel()
	for _, tc := range reviewHarnessCases {
		if got := checkDoc(tc.src); len(got) == 0 {
			t.Errorf("%s %q: no finding", tc.kind, tc.src)
		}
	}
}

// TestDocumentBoundaryRule_LW120 covers the amended D-21 errors added by
// LW-120: any \openout, expl3 Lua/shell/primitive names, and non-literal
// arguments of the package-loading commands and \@input@. Each construct
// yields exactly one error at its command.
func TestDocumentBoundaryRule_LW120(t *testing.T) {
	t.Parallel()
	cases := []struct {
		src string
		at  docPos
		msg string
	}{
		// \openout, with or without \immediate, whatever its file.
		{`\openout3=notes.txt`, docPos{1, 1}, "`\\openout` writes a file"},
		{`\immediate\openout3=notes.txt`, docPos{1, 1}, "`\\immediate``\\openout`"},
		{`\immediate \openout 3 = x.txt`, docPos{1, 1}, "`\\immediate``\\openout`"},
		{`\newwrite\f \immediate\openout\f=x.tex`, docPos{1, 13}, "`\\openout`"},
		{`\immediate\openout3={|x}`, docPos{1, 1}, "`\\openout`"},
		{`\immediate\openout3=\romannumeral0|x`, docPos{1, 1}, "`\\openout`"},
		{`\op^^65nout3=x`, docPos{1, 1}, "`\\openout`"},
		{"\\immediate\\openout1%\n5=|x", docPos{1, 1}, "`\\immediate``\\openout`"},
		{"\\openout3%\n=|x", docPos{1, 1}, "`\\openout`"},
		{`\makeatletter \immediate\openout3=stage.tex \immediate\write3{\@backslashchar immediate\@backslashchar write18{ls}}\immediate\closeout3 \input{stage}`,
			docPos{1, 15}, "`\\openout`"},
		// expl3 Lua, shell and primitive forms.
		{`\ExplSyntaxOn \lua_now:n{os.exit()}\ExplSyntaxOff`, docPos{1, 15}, "`\\lua_now:n`"},
		{`\lua_shipout_e:n{x}`, docPos{1, 1}, "`\\lua_shipout_e:n`"},
		{`\ExplSyntaxOn \sys_shell_now:n{ls}`, docPos{1, 15}, "`\\sys_shell_now:n`"},
		{`\sys_shell_get:nnN{ls}{}\l_x_tl`, docPos{1, 1}, "`\\sys_shell_get:nnN`"},
		{`\tex_write:D 18{ls}`, docPos{1, 1}, "`\\tex_write:D`"},
		{`\tex_immediate:D x`, docPos{1, 1}, "`\\tex_immediate:D`"},
		{`\lu^^61_now:n{x}`, docPos{1, 1}, "`\\lua_now:n`"},
		{`\lua^^5fnow:n{x}`, docPos{1, 1}, "`\\lua_now:n`"},
		{"\\lua_now:^^@n{x}", docPos{1, 1}, "`\\lua_now:n`"},
		{`\csname lua_now:n\endcsname{x}`, docPos{1, 1}, "lua_now:n"},
		// Internal expl3 names (review 1 of PR #20).
		{`\ExplSyntaxOn \__lua_now:n{x}`, docPos{1, 15}, "`\\__lua_now:n`"},
		{"\\__lua_now:n\n{x}", docPos{1, 1}, "`\\__lua_now:n`"},
		{`\__lua_shipout:n{x}`, docPos{1, 1}, "`\\__lua_shipout:n`"},
		{`\_^^5flua_now:n{x}`, docPos{1, 1}, "`\\__lua_now:n`"},
		{`\^^5f_lua_now:n{x}`, docPos{1, 1}, "`\\__lua_now:n`"},
		{`\__sys_shell_now:e{ls}`, docPos{1, 1}, "`\\__sys_shell_now:e`"},
		{`\__tex_write:D 18{ls}`, docPos{1, 1}, "`\\__tex_write:D`"},
		{`\cs_set_eq:NN \foo \__lua_now:n \foo{x}`, docPos{1, 20}, "`\\__lua_now:n`"},
		{`\exp_args:Nx \__lua_now:n{x}`, docPos{1, 14}, "`\\__lua_now:n`"},
		{`\csname tex_write:D\endcsname18{x}`, docPos{1, 1}, "tex_write:D"},
		// Package-loading commands and \@input@ need literal arguments.
		{`\usepackage{\romannumeral0|x}`, docPos{1, 1}, "`\\usepackage` must name literal packages"},
		{`\usepackage{\if aa|x\fi}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage{\ifnum0=0|x\fi}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage{|x}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage{a,"|x"}`, docPos{1, 1}, "`\\usepackage`"},
		{"\\usepackage{a,%\n|x}", docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage{a,^^7c x}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage{~x}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage{}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage x`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage\x`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage[\romannumeral0|x]{a}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage[opt=\jobname]{a}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage[a}{b}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage[a`, docPos{1, 1}, "`\\usepackage`"},
		{"\\usepackage[a%]\n]{\\romannumeral0|x}", docPos{1, 1}, "`\\usepackage`"},
		{"\\usepackage[a%{\n}]{b}", docPos{1, 1}, "`\\usepackage`"},
		{"\\usepackage[a%}\n]{b}", docPos{1, 1}, "`\\usepackage`"},
		{"\\usepackage[a,%\n|x]{b}", docPos{1, 1}, "`\\usepackage`"},
		{"\\usepackage[a,% \\x\n]{b}", docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage[pdftitle={Introdução}]{hyperref}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage[a~b]{c}`, docPos{1, 1}, "`\\usepackage`"},
		{`\usepackage[a"b]{c}`, docPos{1, 1}, "`\\usepackage`"},
		{`\RequirePackage{\romannumeral0|x}`, docPos{1, 1}, "`\\RequirePackage`"},
		{`\RequirePackage[|x]{a}`, docPos{1, 1}, "`\\RequirePackage`"},
		{`\LoadClass{\jobname}`, docPos{1, 1}, "`\\LoadClass`"},
		{`\LoadClass[\x]{book}`, docPos{1, 1}, "`\\LoadClass`"},
		{`\RequirePackageWithOptions{\romannumeral0|x}`, docPos{1, 1}, "`\\RequirePackageWithOptions`"},
		{`\LoadClassWithOptions{|x}`, docPos{1, 1}, "`\\LoadClassWithOptions`"},
		{`\makeatletter\@input@{\romannumeral0|x}`, docPos{1, 14}, "`\\@input@` must name a literal file"},
		{`\makeatletter\@input@{|x}`, docPos{1, 14}, "`\\@input@`"},
		{`\csname usepackage\endcsname{x}`, docPos{1, 1}, "usepackage"},
	}
	for _, tc := range cases {
		got := checkDoc(tc.src)
		if len(got) != 1 || (docPos{got[0].Line, got[0].Column}) != tc.at || !strings.Contains(got[0].Message, tc.msg) {
			t.Errorf("%q: got %+v, want one error at %v containing %q", tc.src, got, tc.at, tc.msg)
		}
	}
}

// TestDocumentBoundaryRule_LW129 checks that `%` continuations and column
// rules open no hole, and that a construct spread over lines is one error.
func TestDocumentBoundaryRule_LW129(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"\\usepackage{a,% {\nb}", "\\usepackage{a,% }\nb}", "\\usepackage{a,% |\nb}", "\\usepackage{a,% \\x\nb}",
		"\\usepackage{a,% ~\nb}", "\\usepackage{a,% é\nb}", "\\usepackage{a,%\n%\n|x}", "\\usepackage{a:b}",
		"\\usepackage{%a\n}", "\\usepackage{a%}", "\\usepackage{a,%^^M|x}",
		"\\usepackage{embed%\nfile}", "\\usepackage{a,embed% x\n  file}", "\\usepackage{a,%\nembedfile}", "\\usepackage{a,%embedfile\n}",
		"\\immediate\\openout1%\n%\n5=|x", "\\immediate\\openout1%\n5%\n=%\n |x", "\\openin1%\n%\n5=|x", "\\openin3=%\n%\n|x",
		"\\input%\n%\n|x", "\\input{%\n|x}",
		`\lstinputlisting{|x}`, `\includegraphics{|x}`, `\def\f{|x}`,
		`\newcolumntype{L}{l>{\lstinputlisting{|x}}}`, `\newcolumntype{L}{l\lstinputlisting|x}`, `\newcolumntype{L}{l@{|x}}`,
		"\\newcolumntype{L}{l%{\n}\\foo|x}", "\\newcolumntype{L}{l%{\n}|x}", `\newcolumntype{L}{"|x"}`, `\newcolumntype{L}{l\input{|x}}`,
		// Review 1 of PR #267: TeX skips the command or a brace, the rule must not trust it.
		"\\verbatiminput%\\begin{tabular}\n{|touch x}", "\\multicolumn{1%{\n}{l}{}\\verbatiminput%}\n{|touch x}",
		"\\verbatiminput% \\multicolumn{1}\n{|touch x}", "\\verbatiminput%\\newcolumntype{L}\n{|touch x}",
		"\\verbatiminput^^M\\begin{tabular}\n{|touch x}", "\\verbatiminput^^25\\begin{tabular}\n{|touch x}",
		`\newcolumntype{L}{l\lstinputlisting[a]|x}`,
		// LW-300: the text of a comment is not what stands before the `|`.
		"\\verbatiminput{%a\n|touch x}", "\\verbatiminput{%a\n  % b \\left\n\n %c\r\n \"|touch x}", "\\verbatiminput{^^25a\n|touch x}",
		"\\verbatiminput{50\\%%a\n|touch x}",
		"c%\n|c", // `%` may be an ordinary character, so both readings count
		// LW-299: TeX drops the rest of the line after an encoded end of line.
		"\\input^^M{a}\n{\\romannumeral0|x}", "\\usepackage^^M{a}\n{\\romannumeral0|x}", "\\usepackage[a^^M]{b}\n]{\\romannumeral0|x}",
		"\\usepackage{embed^^Mxx\nfile}", "\\usepackage{a4,^^M}\nembedfile}", "\\input^^0d{a}\n{b}", "\\verbatiminput^^A\\begin{tabular}\n{|touch x}",
		"\\verbatiminput\x01\\begin{tabular}\n{|touch x}",
		`\newcolumntype{|x}{l}`, `\multicolumn{1}{l}{|x}`, `\begin{tabular}{l}{|x}`, `\begin{center}{|x}`,
		`\begin{tabular*}{|x}{l}`, `\begin{tabular}[|x]{l}`, `\newcolumntype{L}{l\foo*{3}{|x}}`, `\end{tabular}{|x}`,
	} {
		expectOneError(t, src)
	}
}

// TestDocumentBoundaryRule_Allowlisted checks a realistic injectable
// preamble and other allowlisted forms: none is reported.
func TestDocumentBoundaryRule_Allowlisted(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"",
		"\\usepackage{fontspec}\n\\setmainfont{TeX Gyre Pagella}\n\\usepackage[a5paper,margin=2cm]{geometry}\n" +
			"\\usepackage{setspace}\\onehalfspacing\n\\usepackage{titlesec}\n\\usepackage[hidelinks]{hyperref}\n" +
			"\\hypersetup{pdftitle={A document about documents}}\n\\title{My document}\n" +
			"\\newcommand{\\abs}[1]{\\left|#1\\right|}\n\\newcommand{\\norm}[1]{\\big\\|#1\\big\\|}\n" +
			"\\renewcommand{\\chaptername}{Cap\\'itulo}\n\\newenvironment{note}{\\begin{center}\\itshape}{\\end{center}}\n" +
			"\\input{chapters/x}\n\\input{chapters/intro.tex}\n\\include{front-matter}\n" +
			"\\AtBeginDocument{\\raggedbottom}\n\\AtEndDocument{\\clearpage}\n",
		`\AtBeginEnvironment{document}{\sloppy}`,
		`\begin{filecontents*}{x}`,
		`\newwrite\log \immediate\write3{hello}\immediate\closeout3`,
		"\\usepackage[pdftitle={A B},\n  colorlinks=true, linkcolor=blue]{hyperref}",
		"\\usepackage{amsmath,\n  amssymb, amsthm}\\RequirePackage[T1]{fontenc}",
		`\usepackage [ utf8 ] { inputenc }`,
		`\usepackage{x}[2020/01/01]`,
		`\LoadClass[11pt]{book}`,
		`\usepackage[colorlinks=true,linkcolor=red!50!black]{hyperref}`,
		`\usepackage[pdftitle={Luz Writer: a guide}; (draft) it's]{hyperref}`,
		"\\usepackage[%\n  a4paper,%\n  margin=2cm% the margin\n]{geometry}",
		"\\usepackage[a,%\r\n  b]{c}",
		`\makeatletter\@input@{local-settings}\makeatother`,
		`\ExplSyntaxOn \tl_new:N \l_my_tl \cs_new:Npn \my_luaish:n #1 {#1} \ExplSyntaxOff`,
		`\texttt{x}\textsys_x \luatexversion`,
		`\immediate\write 15 {x}`,
		`\openin3 = data/table.csv`,
		`\InputIfFileExists{local-setup.tex}{}{}`,
		`\IfFileExists{logo.pdf}{\def\haslogo{}}{}`,
		`\input chapters/a `,
		`\input{ my file }`,
		`\usepackage{shellesc}`,
		`\ExecuteOptions{final}`,
		`\newcolumntype{L}{>{\raggedright}p{3cm}}`,
		`\newcolumntype{Y}{c|c||c}`,
		`\csname writer\endcsname`,
		// LW-129: `%` continuations in a name list.
		"\\usepackage{amsmath,%\namssymb}",
		"\\usepackage{%\n  amsmath,% maths: (AMS)\n  %\n  amssymb%\r\n}",
		"\\RequirePackage[a,%\n b]{c,%\r d}",
		// NUL and DEL are dropped, in `[...]` too: TeX ignores or rejects them.
		"\\usepackage[a^^@b\x7f]{c}",
		// LW-121: rules in a column specification.
		`\newcolumntype{L}{p{3cm}|}`,
		`\newcolumntype{L}[1]{|>{\raggedright}p{#1}|}`,
		`\newcommand{\grid}{\begin{tabular}{|l|c|}a&b\end{tabular}}`,
		`\begin{tabular}[t]{ | p{2cm} | r | }`,
		`\begin{tabular*}{\textwidth}[t]{|l|}\begin{tabularx}{5cm}{|X|}\begin{longtable}[c]{|l|}\begin{array}{|c|}`,
		`\begin{tabular}{|*{3}{p{1cm}|}}`,
		`\begin{tabular}{*{2}{|c}|}`,
		`\multicolumn{2}{|c|}{x}`,
		"\\makeatletter% ^^A allows to use @, ^^M too\r\n\\makeatother\r\n",
		"\\catcode`\\^^M=13 \\lccode`\\^^A=1 \\typeout{a^^Jb^^I}",
		"\\newcommand\\x{% a|b\n}",
		"$a%x\n|b$ $\\left% x\n|b\\right|$ c|%x\n|c",
		"50\\% \\multicolumn{2}{|c|}{x}% note\n\\begin{tabular}{|l|}",
	} {
		if got := checkDoc(src); got != nil {
			t.Errorf("%q: unexpected findings %+v", src, got)
		}
	}
}

// TestDocumentBoundaryRule_EachConstructOnce checks that a preamble with
// every construct reports each once, in source order, with D-19 columns
// (an emoji counts as two UTF-16 units).
func TestDocumentBoundaryRule_EachConstructOnce(t *testing.T) {
	t.Parallel()
	src := "\\documentclass{book}\r\n" +
		"😀 \\begin{document}\n" +
		"\\immediate\\write18{a}\n" +
		"\\ShellEscape{b}\n" +
		"\\directlua{os.execute('c')}\n" +
		"\\csname write18\\endcsname\n" +
		"\\input|\"d\"\n" +
		"\\end{document}\n"
	want := []docPos{{1, 1}, {2, 4}, {3, 1}, {4, 1}, {5, 1}, {6, 1}, {7, 1}, {8, 1}}
	got := checkDoc(src)
	if fmt.Sprint(positions(got)) != fmt.Sprint(want) {
		t.Fatalf("positions = %v, want %v\n%+v", positions(got), want, got)
	}
}

func TestDocumentBoundaryRule_UsesLexRawNotLex(t *testing.T) {
	t.Parallel()
	// Lex hides both: the verbatim body is one Text token and `%` starts
	// a Comment. PF-DOC-006 must still see them (D-20).
	src := "\\begin{verbatim}\\write18{x}\\end{verbatim}\n%\\ShellEscape{y}"
	got := checkDoc(src)
	if fmt.Sprint(positions(got)) != fmt.Sprint([]docPos{{1, 17}, {2, 2}}) {
		t.Fatalf("got %+v", got)
	}
}

func TestDocumentBoundaryRule_JSONAndDeterminism(t *testing.T) {
	t.Parallel()
	src := "\\write18{x}\n\\begin{document}\n"
	a, _ := json.Marshal(checkDoc(src))
	for range 20 {
		b, _ := json.Marshal(checkDoc(src))
		if string(a) != string(b) {
			t.Fatalf("non-deterministic output:\n%s\n%s", a, b)
		}
	}
	if !strings.Contains(string(a), `"ruleCode":"PF-DOC-006","severity":"error","filePath":"preambles/custom.tex","line":1,"column":1`) {
		t.Fatalf("unexpected JSON %s", a)
	}
}

func TestDocumentBoundaryRule_Concurrent(t *testing.T) {
	t.Parallel()
	src := strings.Repeat("\\immediate\\write18{x}\\begin{document}\\input|\"y\"\n", 50)
	want := fmt.Sprint(checkDoc(src))
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := fmt.Sprint(checkDoc(src)); got != want {
				t.Error("concurrent result differs")
			}
		}()
	}
	wg.Wait()
}

// TestDocumentBoundaryRule_LargeInputs runs pathological inputs that would
// be quadratic without the scan bounds.
func TestDocumentBoundaryRule_LargeInputs(t *testing.T) {
	t.Parallel()
	const n = 50_000
	for _, src := range []string{
		strings.Repeat("{%", n) + "\n" + strings.Repeat(" ", n) + "}",
		strings.Repeat("\\csname", n) + strings.Repeat("\\relax", n),
		strings.Repeat("\\csname%", n),
		strings.Repeat("\\write", n) + strings.Repeat("0", n),
		strings.Repeat("\\input{", n) + strings.Repeat("a", n),
		strings.Repeat("\\input ", n) + strings.Repeat("a", n),
		strings.Repeat("\\begin{", n),
		strings.Repeat("\\write|", n),
		strings.Repeat(" |", n),
		strings.Repeat("^^", n),
		strings.Repeat("\\pdfobj attr{", n) + strings.Repeat("}", n),
		strings.Repeat("\\pdfximage{", n),
		strings.Repeat("\\special{ ", n) + strings.Repeat("}", n),
		strings.Repeat("\\XeTeXpicfile ", n) + strings.Repeat("a", n),
		"\\usepackage{" + strings.Repeat("a,", n) + "}",
		strings.Repeat("\\def\\x{", n),
		strings.Repeat("\\let\\x{", n),
		strings.Repeat("\\cs_set_eq:Nc{", n),
		strings.Repeat("\\def\\x#1", n),
		"\\def\\x{" + strings.Repeat("\\let{", n),
		"\\def\\x{" + strings.Repeat("\\def\\y{", n),
		strings.Repeat("\\use:c{", n),
		strings.Repeat("%\\openout%\n", n),
		strings.Repeat("%a\n|", n),
		strings.Repeat("%|\n", n) + strings.Repeat("|", n),
		strings.Repeat("\\multicolumn{1}{", n) + strings.Repeat("}", n),
		"\\newcolumntype{L}{" + strings.Repeat("*{", n) + strings.Repeat("}", n) + "}",
		strings.Repeat("\\exp_args:Ncccc", n),
	} {
		_ = checkDoc(src) // must finish quickly and not panic
	}
}

func FuzzDocumentBoundaryRule(f *testing.F) {
	for _, s := range []string{`\write18{x}`, "\\begin{docu%}\nment}", `\input|"x"`, "^^5c^^", "\\usepackage{a%\nb}", `\begin{tabular*}{x}[t]{|*{2}{l|}}`, "\\\r\n%", "\\csname write\\endcsname18", "\\openin`^^@|x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		for _, d := range checkDocAll(src) {
			if d.Line < 1 || d.Column < 1 || (d.Severity != SeverityError && d.Severity != SeverityWarning) {
				t.Fatalf("bad diagnostic %+v", d)
			}
		}
	})
}

// TestDocumentBoundaryRule_TeXProof runs repros through a real engine with
// -no-shell-escape and checks in the log that TeX reached the construct:
// "runsystem(...)" for \write18, a planted file named `|x.tex` read by
// \input, `\openoutN = "|x"` for \openout, `\ifeof` false for \openin,
// INDOC=Y for a document boundary, a Lua marker for Lua. Negative controls
// are allowlisted forms: TeX does not run them and the rule stays silent.
// It needs pdflatex and lualatex and runs only with LUZ_TEX_PROOF=1.
func TestDocumentBoundaryRule_TeXProof(t *testing.T) {
	if os.Getenv("LUZ_TEX_PROOF") != "1" {
		t.Skip("set LUZ_TEX_PROOF=1 to run the real-engine proof")
	}
	inDoc := `\makeatletter\typeout{INDOC=\ifx\@onlypreamble\@notprerr Y\else N\fi}\makeatother`
	eof3 := `\typeout{EOF=\ifeof3 Y\else N\fi}`
	eof10 := `\typeout{EOF=\ifeof10 Y\else N\fi}`
	ma := `\makeatletter `
	const (
		sh   = `runsystem\(echo HIT\)`
		pin  = `PIPEHIT`
		pout = "\\\\openout\\d+ = `\"?\\|"
		poi  = `EOF=N`
		doc  = `INDOC=Y`
	)
	cases := []struct {
		engine, preamble, logRe string
		clean                   bool // negative control
	}{
		{"pdflatex", `\immediate\write18{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write'22{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write"12{echo HIT}`, sh, false},
		{"pdflatex", "\\immediate\\write`\\^^R{echo HIT}", sh, false},
		{"pdflatex", "\\immediate\\write1%\n8{echo HIT}", sh, false},
		{"pdflatex", `\immediate\csname write\endcsname18{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\wri^^74e18{echo HIT}`, sh, false},
		// F1: NUL and DEL.
		{"pdflatex", "\\immediate\\write1^^@8{echo HIT}", sh, false},
		{"pdflatex", "\\immediate\\write1^^?8{echo HIT}", sh, false},
		{"pdflatex", "\\input^^@|x", pin, false},
		{"lualatex", "\\input{^^@|x}", pin, false},
		{"pdflatex", "\\openin3=^^@|x" + eof3, poi, false},
		{"pdflatex", "\\begin{docu^^@ment}" + inDoc, doc, false},
		{"lualatex", "\\begin{docu^^?ment}" + inDoc, doc, false},
		// F2: hex and alphabetic-constant streams.
		{"pdflatex", `\immediate\openout"A|x`, pout, false},
		{"pdflatex", "\\immediate\\openout`^^E|x", pout, false},
		{"lualatex", `\openin"A|x` + eof10, poi, false},
		// F3: control sequences around a literal 18.
		{"pdflatex", `\immediate\write\empty18{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write1\empty8{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write\number18{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write\string18{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write"1\empty2{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write\numexpr 9+9\relax{echo HIT}`, sh, false},
		// F6: active ~ before a pipe.
		{"pdflatex", `\openin3 =~|x` + eof3, poi, false},
		// Document boundaries and Lua.
		{"pdflatex", "\\begin{docu%}\nment}" + inDoc, doc, false},
		{"pdflatex", `\begin{docu\empty ment}` + inDoc, doc, false},
		{"pdflatex", `\begin{\romannumeral0 document}` + inDoc, doc, false},
		{"lualatex", `\directlua{texio.write_nl('LUA=' .. type(package.loadlib))}`, `LUA=function`, false},
		{"lualatex", "\\begin{luacode}\ntexio.write_nl('LUA=ran')\n\\end{luacode}", `LUA=ran`, false},
		// LW-120 (review 2 of PR #17): write-then-input staging, expl3
		// Lua/shell/primitive names, and expansion in package arguments.
		{"pdflatex", ma + `\immediate\openout3=stage.tex \immediate\write3{\@backslashchar immediate\@backslashchar write18{echo HIT}}\immediate\closeout3 \input{stage}`, sh, false},
		{"lualatex", ma + `\immediate\openout3=stage.tex \immediate\write3{\@backslashchar directlua{texio.write_nl("LUA".."HIT")}}\immediate\closeout3 \input{stage}`, `LUAHIT`, false},
		{"lualatex", ma + `\immediate\openout3=stage.tex \immediate\write3{\@backslashchar begin\@charlb document\@charrb}\immediate\closeout3 \input{stage}` + inDoc, doc, false},
		{"pdflatex", `\ExplSyntaxOn \sys_shell_now:n{echo~HIT}\ExplSyntaxOff`, sh, false},
		{"pdflatex", `\ExplSyntaxOn \tex_immediate:D\tex_write:D 18{echo~HIT}\ExplSyntaxOff`, sh, false},
		{"lualatex", `\ExplSyntaxOn \lua_now:n{texio.write_nl("LUA".."HIT")}\ExplSyntaxOff`, `LUAHIT`, false},
		{"pdflatex", `\usepackage{\romannumeral0|x}`, pin, false},
		{"lualatex", `\usepackage{\if aa|x\fi}`, pin, false},
		{"pdflatex", `\usepackage{\ifnum0=0|x\fi}`, pin, false},
		{"pdflatex", `\RequirePackage{\romannumeral0|x}`, pin, false},
		{"pdflatex", ma + `\@input@{\romannumeral0|x}`, pin, false},
		{"lualatex", ma + `\@input@{|x}`, pin, false},
		// Review 1 of PR #20: internal expl3 Lua and shell names.
		{"lualatex", `\ExplSyntaxOn \__lua_now:n{texio.write_nl("LUA".."HIT")}\ExplSyntaxOff`, `LUAHIT`, false},
		{"lualatex", `\ExplSyntaxOn \cs_set_eq:NN \foo \__lua_now:n \foo{texio.write_nl("LUA".."HIT")}\ExplSyntaxOff`, `LUAHIT`, false},
		{"lualatex", `\ExplSyntaxOn \__sys_shell_now:e{echo~HIT}\ExplSyntaxOff`, sh, false},
		// Negative controls: allowlisted, TeX runs nothing.
		{"pdflatex", `\immediate\write3{echo HIT}`, sh, true},
		{"pdflatex", `\immediate\write 15 {echo HIT}`, sh, true},
		{"pdflatex", `\input{chapters/x}`, pin, true},
		{"pdflatex", `\immediate\openout 3 = x.txt`, `\\openout3 = ` + "`?x\\.txt", false},
		{"pdflatex", `\AtBeginEnvironment{document}{}` + inDoc, doc, true},
		{"pdflatex", `\begin{center}\end{center}` + inDoc, doc, true},
		{"pdflatex", `\usepackage[final]{microtype}\usepackage{amsmath,amssymb}`, pin, true},
		{"pdflatex", `\ExplSyntaxOn \tl_new:N \l_my_tl \ExplSyntaxOff`, sh, true},
		{"pdflatex", "\\usepackage{xcolor}\\usepackage[colorlinks=true,linkcolor=red!50!black,pdftitle={Luz Writer: a guide}]{hyperref}\\usepackage[%\n  a4paper,%\n  margin=2cm%\n]{geometry}", pin, true},
		// LW-129 and LW-121: a comment joins the lines of a name, and column rules.
		{"pdflatex", "\\usepackage{embed%\nfile}", `Package: embedfile`, false},
		{"pdflatex", "\\input^^M{chapters/x}\n{\\romannumeral0|x}", pin, false},
		{"lualatex", "\\usepackage{a4,^^M}\nembedfile}", `Package: embedfile`, false},
		{"pdflatex", "\\def\\reader#1{\\csname @@input\\endcsname#1 }\\reader{%a\n|x}", pin, false},
		{"pdflatex", "\\usepackage{amsmath,% maths\n  amssymb}\\AtBeginDocument{$\\blacksquare$}", `Undefined control`, true},
		{"pdflatex", `\usepackage{array}\newcolumntype{L}{p{3cm}|}\AtBeginDocument{\begin{tabular}{|l|*{2}{c|}L}a&b&c&d\end{tabular}}`, pin, true},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("%02d_%s", i, tc.engine), func(t *testing.T) {
			if _, err := exec.LookPath(tc.engine); err != nil {
				t.Skipf("%s not installed", tc.engine)
			}
			if got := checkDoc(tc.preamble); (len(got) == 0) != tc.clean {
				t.Fatalf("rule findings for %q: %+v (clean=%v)", tc.preamble, got, tc.clean)
			}
			dir := t.TempDir()
			files := map[string]string{
				"|x.tex":         "\\typeout{PIPEHIT}\n",
				"|x":             "\\typeout{PIPEHIT}\n",
				"|x.sty":         "\\typeout{PIPEHIT}\n",
				"chapters/x.tex": "\\typeout{CHAPTER}\n",
				"main.tex":       "\\documentclass{article}\n\\usepackage{etoolbox}\n" + tc.preamble + "\n\\begin{document}x\\end{document}\n",
			}
			for name, body := range files {
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(tc.engine, "-no-shell-escape", "-interaction=nonstopmode", "main.tex")
			cmd.Dir = dir
			_ = cmd.Run() // errors are expected for some repros; the log is what matters
			log, err := os.ReadFile(filepath.Join(dir, "main.log"))
			if err != nil {
				t.Fatal(err)
			}
			if regexp.MustCompile(tc.logRe).Match(log) == tc.clean {
				t.Fatalf("log match of %q = %v, want %v", tc.logRe, tc.clean, !tc.clean)
			}
		})
	}
}

// TestDocumentBoundaryRule_LW159 covers the PDF file-embedding errors:
// each construct, in every spelling, yields exactly one error at its
// command (or at a preceding \immediate).
func TestDocumentBoundaryRule_LW159(t *testing.T) {
	t.Parallel()
	cases := []struct {
		src string
		at  docPos
		msg string
	}{
		// \pdfobj file (pdfTeX) and \pdfextension obj file (LuaTeX).
		{`\pdfobj file {/etc/hostname}`, docPos{1, 1}, "`\\pdfobj file` embeds a file"},
		{`\immediate\pdfobj file {/etc/hostname}\pdfrefobj\pdflastobj`, docPos{1, 1}, "`\\immediate``\\pdfobj file`"},
		{`\immediate \pdfobj  stream  file{../x}`, docPos{1, 1}, "`\\pdfobj file`"},
		{`\pdfobj useobjnum 3 stream attr {/Type /EmbeddedFile} file {x}`, docPos{1, 1}, "`\\pdfobj file`"},
		{`\pdfobj FILE {x}`, docPos{1, 1}, "`\\pdfobj file`"},
		{`\pdfobj Stream File {x}`, docPos{1, 1}, "`\\pdfobj file`"},
		{`\pdfobj ^^66ile {x}`, docPos{1, 1}, "`\\pdfobj file`"},
		{`\pdf^^6fbj file {x}`, docPos{1, 1}, "`\\pdfobj file`"},
		{"\\pdfobj\n  file\n  {x}", docPos{1, 1}, "`\\pdfobj file`"},
		{`\def\f{file}\pdfobj\f{x}`, docPos{1, 13}, "non-literal keyword"},
		{`\pdfobj f\x{x}`, docPos{1, 1}, "non-literal keyword"},
		{`\pdfobj attr \x {x}`, docPos{1, 1}, "non-literal keyword"},
		{`\pdfobj useobjnum \n file {x}`, docPos{1, 1}, "non-literal keyword"},
		{`\pdfobj`, docPos{1, 1}, "non-literal keyword"},
		{`\pdfextension obj file {/etc/hostname}`, docPos{1, 1}, "`\\pdfextension obj file`"},
		{`\immediate\pdfextension obj file {x}`, docPos{1, 1}, "`\\immediate``\\pdfextension obj file`"},
		{`\pdfextension  OBJ  stream file {x}`, docPos{1, 1}, "`\\pdfextension obj file`"},
		{`\pdfextension\x file {x}`, docPos{1, 1}, "`\\pdfextension` must be followed by a literal keyword"},
		{`\csname pdfobj\endcsname file {x}`, docPos{1, 1}, "`\\csname pdfobj\\endcsname`"},
		{`\csname pdfextension\endcsname obj file {x}`, docPos{1, 1}, "pdfextension"},
		// Images from outside the project.
		{`\pdfximage{/etc/hostname.pdf}`, docPos{1, 1}, "`\\pdfximage` must name a literal file inside the project"},
		{`\immediate\pdfximage width 2cm {../secret.pdf}`, docPos{1, 1}, "`\\immediate``\\pdfximage`"},
		{`\pdfximage{assets/../../x.pdf}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{.ssh/id.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{assets/.hidden.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{assets//x.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{C:/x.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{\\server/x.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{assets\x.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{assets/^^2e^^2e/x.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{^^2fetc/x.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{a^^62c.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{~/x.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{assets/x y.png}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage{assets/}`, docPos{1, 1}, "inside the project"},
		{`\pdfximage width\linewidth{assets/x.png}`, docPos{1, 1}, "literal keywords"},
		{`\pdfximage\x`, docPos{1, 1}, "literal keywords"},
		{`\pdfximage attr {/X 1} named {p} page 2 scale {x}`, docPos{1, 1}, "literal keywords"},
		{`\saveimageresource{/tmp/x.pdf}`, docPos{1, 1}, "`\\saveimageresource` must name a literal file"},
		{`\saveimageresource page 1 {../x.pdf}`, docPos{1, 1}, "`\\saveimageresource`"},
		{`\pdfextension ximage {/tmp/x.pdf}`, docPos{1, 1}, "`\\pdfextension ximage`"},
		{`\XeTeXpdffile "/tmp/x.pdf" `, docPos{1, 1}, "`\\XeTeXpdffile` must name a literal file"},
		{`\XeTeXpicfile "../x.png" scaled 500`, docPos{1, 1}, "`\\XeTeXpicfile`"},
		{`\XeTeXpicfile /tmp/x.png `, docPos{1, 1}, "`\\XeTeXpicfile`"},
		{`\XeTeXpicfile{/tmp/x.png}`, docPos{1, 1}, "`\\XeTeXpicfile`"},
		{`\XeTeXpicfile\x`, docPos{1, 1}, "`\\XeTeXpicfile`"},
		{`\csname XeTeXpicfile\endcsname "x.png"`, docPos{1, 1}, "XeTeXpicfile"},
		{`\csname saveimageresource\endcsname{x}`, docPos{1, 1}, "saveimageresource"},
		// Primitives that read a file into tokens.
		{`\pdffiledump length 40 {/etc/hostname}`, docPos{1, 1}, "`\\pdffiledump` reads a file"},
		{`\edef\x{\pdffilesize{/etc/hostname}}`, docPos{1, 1}, "`\\edef` defines a macro that uses `\\pdffilesize`"},
		{`\x{\pdffilesize{/etc/hostname}}`, docPos{1, 4}, "`\\pdffilesize`"},
		{`\pdffilemoddate{x}`, docPos{1, 1}, "`\\pdffilemoddate`"},
		{`\pdfmdfivesum file {/etc/hostname}`, docPos{1, 1}, "`\\pdfmdfivesum`"},
		{`\pdfmdfivesum\x`, docPos{1, 1}, "`\\pdfmdfivesum`"},
		{`\mdfivesum file {x}`, docPos{1, 1}, "`\\mdfivesum`"},
		{`\filedump length 4 {x}`, docPos{1, 1}, "`\\filedump`"},
		{`\filesize{x}`, docPos{1, 1}, "`\\filesize`"},
		{`\filemoddate{x}`, docPos{1, 1}, "`\\filemoddate`"},
		{`\csname pdffiledump\endcsname{x}`, docPos{1, 1}, "pdffiledump"},
		// xdvipdfmx and dvips specials.
		{`\special{pdf:fstream @x (/etc/hostname)}`, docPos{1, 1}, "`\\special{pdf:fstream}` embeds"},
		{`\special{pdf: fstream @x (/etc/hostname)}`, docPos{1, 1}, "pdf:fstream"},
		{`\special { pdf:fstream @x (x)}`, docPos{1, 1}, "pdf:fstream"},
		{"\\special{\n  pdf:\tfstream @x (x)}", docPos{1, 1}, "pdf:fstream"},
		{`\special{PDF:FStream @x (x)}`, docPos{1, 1}, "pdf:fstream"},
		{`\special{pdf :fstream @x (x)}`, docPos{1, 1}, "pdf:fstream"},
		{`\special{pdf:^^66stream @x (x)}`, docPos{1, 1}, "pdf:fstream"},
		{`\special{` + strings.Repeat(" ", 200) + `pdf:` + strings.Repeat(" ", 200) + `fstream @x (x)}`, docPos{1, 1}, "pdf:fstream"},
		{`\special{pdf:image width 1cm (/tmp/x.pdf)}`, docPos{1, 1}, "pdf:image"},
		{`\special{pdf:img (/tmp/x.pdf)}`, docPos{1, 1}, "pdf:img"},
		{`\special{pdf:epdf (/tmp/x.pdf)}`, docPos{1, 1}, "pdf:epdf"},
		{`\special{pdf:obj @x << /A 1 >>}`, docPos{1, 1}, "pdf:obj"},
		{`\special{pdf:object @x << /A 1 >>}`, docPos{1, 1}, "pdf:object"},
		{`\special{psfile=/tmp/x.pdf}`, docPos{1, 1}, "psfile="},
		{`\special{PSfile=/tmp/x.pdf}`, docPos{1, 1}, "psfile="},
		{`\special{ps: plotfile /tmp/x.pdf}`, docPos{1, 1}, "plotfile"},
		{`\special{ps:: plotfile /tmp/x.pdf}`, docPos{1, 1}, "plotfile"},
		{`\special{\x}`, docPos{1, 1}, "literal driver keyword"},
		{`\special{p\x}`, docPos{1, 1}, "literal driver keyword"},
		{"\\special{p%\ndf:fstream @x (x)}", docPos{1, 1}, "literal driver keyword"},
		{`\special{pdf:\x @x (x)}`, docPos{1, 1}, "literal operation"},
		{"\\special{pdf:%\nfstream @x (x)}", docPos{1, 1}, "literal operation"},
		{`\special{ps:\x}`, docPos{1, 1}, "literal operation"},
		{`\special\x`, docPos{1, 1}, "`\\special` must be followed by `{`"},
		{`\csname special\endcsname{pdf:fstream @x (x)}`, docPos{1, 1}, "special"},
		// expl3 l3pdf fstream objects.
		{`\ExplSyntaxOn \pdf_object_write:nn {x}{{}{/etc/hostname}}`, docPos{1, 15}, "`\\pdf_object_write:nn`"},
		{`\pdf_object_write:nnn {x}{fstream}{{}{/etc/hostname}}`, docPos{1, 1}, "file-embedding"},
		// Packages that embed or attach files.
		{`\usepackage{embedfile}`, docPos{1, 1}, "`\\usepackage` loads `embedfile`"},
		{`\usepackage{attachfile}`, docPos{1, 1}, "`attachfile`"},
		{`\usepackage[draft]{attachfile2}`, docPos{1, 1}, "`attachfile2`"},
		{`\usepackage{navigator}`, docPos{1, 1}, "`navigator`"},
		{`\RequirePackage{amsmath, embedfile}`, docPos{1, 1}, "`\\RequirePackage` loads `embedfile`"},
		{"\\usepackage{amsmath,\n  embed file}", docPos{1, 1}, "`embedfile`"},
		{`\usepackage{EmbedFile}`, docPos{1, 1}, "`embedfile`"},
	}
	for _, tc := range cases {
		got := checkDoc(tc.src)
		if len(got) != 1 || (docPos{got[0].Line, got[0].Column}) != tc.at || !strings.Contains(got[0].Message, tc.msg) {
			t.Errorf("%q: got %+v, want one error at %v containing %q", tc.src, got, tc.at, tc.msg)
		}
	}
}

// TestDocumentBoundaryRule_LW159Review1 covers the five bypasses of
// review 1 of PR #67 (B1-B5), each one error at its command.
func TestDocumentBoundaryRule_LW159Review1(t *testing.T) {
	t.Parallel()
	cases := []struct {
		src string
		at  docPos
		msg string
	}{
		// B1: LuaTeX matches \pdfextension keywords by prefix.
		{`\pdfextension objfile {/abs}`, docPos{1, 1}, "`\\pdfextension objfile` is not a known safe keyword"},
		{`\immediate\pdfextension objstream file {/abs}`, docPos{1, 1}, "`\\immediate``\\pdfextension objstream`"},
		{`\pdfextension OBJFILE {/abs}`, docPos{1, 1}, "`\\pdfextension objfile`"},
		{`\pdfextension ximagepage 1 {/abs}`, docPos{1, 1}, "`\\pdfextension ximagepage`"},
		{`\pdfextension mapfile {/abs/x.map}`, docPos{1, 1}, "`\\pdfextension mapfile`"},
		{`\pdfextension literalx {q}`, docPos{1, 1}, "`\\pdfextension literalx`"},
		// B2: xdvipdfmx html:<img src> and other driver keys.
		{`\special{html:<img src="/abs/outside.pdf">}`, docPos{1, 1}, "`\\special{html:...}` uses a driver key outside the allowlist"},
		{`\special{HTML: <IMG SRC=/abs/x.pdf>}`, docPos{1, 1}, "`\\special{html:...}`"},
		{`\special{ html:<a name="x">}`, docPos{1, 1}, "`\\special{html:...}`"},
		{`\special{foo=bar}`, docPos{1, 1}, "`\\special{foo=...}`"},
		{`\def\x#1{\special{#1}}`, docPos{1, 1}, "`\\def` defines a macro that uses `\\special`"},
		{`\newcommand{\x}[1]{\special{#1}}`, docPos{1, 1}, "`\\newcommand` defines a macro that uses `\\special`"},
		{`\x{\special{#1}}`, docPos{1, 4}, "`\\special` must start with a literal driver keyword"},
		{`\newcommand{\x}[1]{\special{pdf:#1}}`, docPos{1, 1}, "`\\newcommand` defines a macro that uses `\\special`"},
		{`\x{\special{pdf:#1}}`, docPos{1, 4}, "literal operation"},
		// B3: blocked packages loaded through the input commands.
		{`\input{embedfile.sty}`, docPos{1, 1}, "`\\input` loads `embedfile`"},
		{`\input embedfile.sty `, docPos{1, 1}, "`\\input` loads `embedfile`"},
		{`\input{embedfile}`, docPos{1, 1}, "`embedfile`"},
		{`\input{EmbedFile.STY}`, docPos{1, 1}, "`embedfile`"},
		{`\input{sub/dir/attachfile2.sty}`, docPos{1, 1}, "`attachfile2`"},
		{`\InputIfFileExists{embedfile.sty}{}{}`, docPos{1, 1}, "`\\InputIfFileExists` loads `embedfile`"},
		{`\IfFileExists{attachfile.sty}{}{}`, docPos{1, 1}, "`\\IfFileExists` loads `attachfile`"},
		{`\include{navigator}`, docPos{1, 1}, "`\\include` loads `navigator`"},
		{`\makeatletter\@@input embedfile.sty `, docPos{1, 14}, "`\\@@input` loads `embedfile`"},
		{`\makeatletter\@input{media9.sty}`, docPos{1, 14}, "`\\@input` loads `media9`"},
		{`\makeatletter\@iinput{pdfbase.sty}`, docPos{1, 14}, "`pdfbase`"},
		{`\makeatletter\@input@{embedfile.sty}`, docPos{1, 14}, "`\\@input@` loads `embedfile`"},
		{`\usepackage{embedfile.sty}`, docPos{1, 1}, "`\\usepackage` loads `embedfile`"},
		{`\RequirePackageWithOptions{attachfile2}`, docPos{1, 1}, "`attachfile2`"},
		// B4: more packages that embed files.
		{`\usepackage{pdfbase}`, docPos{1, 1}, "`\\usepackage` loads `pdfbase`"},
		{`\usepackage[final]{media9}`, docPos{1, 1}, "`media9`"},
		{`\usepackage{movie15}`, docPos{1, 1}, "`movie15`"},
		{`\usepackage{embedall}`, docPos{1, 1}, "`embedall`"},
		{`\ExplSyntaxOn \pdffile_embed_file:nnn {a}{/abs}{b}`, docPos{1, 15}, "`\\pdffile_embed_file:nnn`"},
		// B5: literal aliases and definitions (coordinator ruling).
		{`\let\x\pdfobj{}\immediate\x file{/abs}`, docPos{1, 1}, "`\\let` copies or redefines `\\pdfobj`"},
		{`\let\x=\pdfobj`, docPos{1, 1}, "`\\pdfobj`"},
		{`\let \x = \special{}`, docPos{1, 1}, "`\\let` copies or redefines `\\special`"},
		{`\global\let\x\XeTeXpdffile`, docPos{1, 8}, "`\\XeTeXpdffile`"},
		{`\let\x\saveimageresource`, docPos{1, 1}, "`\\saveimageresource`"},
		{`\let\x\pdfximage`, docPos{1, 1}, "`\\pdfximage`"},
		{`\let\x\pdffiledump`, docPos{1, 1}, "`\\pdffiledump`"},
		{`\let\x\pdfextension`, docPos{1, 1}, "`\\pdfextension`"},
		{`\let\x\XeTeXpicfile`, docPos{1, 1}, "`\\XeTeXpicfile`"},
		{`\let\pdfobj\relax`, docPos{1, 1}, "`\\pdfobj`"},
		{`\futurelet\x\relax\special`, docPos{1, 1}, "`\\futurelet` copies or redefines `\\special`"},
		{`\LetLtxMacro\x\special`, docPos{1, 1}, "`\\LetLtxMacro`"},
		{`\NewCommandCopy{\x}{\pdfobj}`, docPos{1, 1}, "`\\NewCommandCopy`"},
		{`\ExplSyntaxOn \cs_set_eq:NN \x \pdfobj`, docPos{1, 15}, "`\\cs_set_eq:NN` copies or redefines `\\pdfobj`"},
		{`\cs_new_eq:Nc \x {special}`, docPos{1, 1}, "`\\cs_new_eq:Nc` copies or redefines `\\special`"},
		{`\def\pdfobj{}`, docPos{1, 1}, "`\\def` copies or redefines `\\pdfobj`"},
		{`\def\x{\pdfobj{}}`, docPos{1, 1}, "`\\def` defines a macro that uses `\\pdfobj`"},
		{`\gdef\x#1#2{\special{color push}}`, docPos{1, 1}, "`\\gdef` defines a macro that uses `\\special`"},
		{`\xdef\x{\noexpand\pdfximage}`, docPos{1, 1}, "`\\xdef`"},
		{`\long\def\x{\XeTeXpicfile "a.png"}`, docPos{1, 6}, "`\\def`"},
	}
	for _, tc := range cases {
		got := checkDoc(tc.src)
		if len(got) != 1 || (docPos{got[0].Line, got[0].Column}) != tc.at || !strings.Contains(got[0].Message, tc.msg) {
			t.Errorf("%q: got %+v, want one error at %v containing %q", tc.src, got, tc.at, tc.msg)
		}
	}
}

// TestDocumentBoundaryRule_LW159Review2 covers the routes of review 2 of
// PR #67 (C1-C3), each one error at its command.
func TestDocumentBoundaryRule_LW159Review2(t *testing.T) {
	t.Parallel()
	cases := []struct {
		src string
		at  docPos
		msg string
	}{
		// C1: pdftexcmds and expl3 file reads (Lua io under LuaTeX).
		{`\makeatletter\edef\z{\pdf@filedump{0}{19}{/abs}}`, docPos{1, 14}, "`\\edef` defines a macro that uses `\\pdf@filedump`"},
		{`\makeatletter\pdf@filedump{0}{19}{/abs}`, docPos{1, 14}, "`\\pdf@filedump` reads a file"},
		{`\pdf@filesize{/abs}`, docPos{1, 1}, "`\\pdf@filesize`"},
		{`\pdf@filemoddate{/abs}`, docPos{1, 1}, "`\\pdf@filemoddate`"},
		{`\pdf@filemdfivesum{/abs}`, docPos{1, 1}, "`\\pdf@filemdfivesum`"},
		{`\pdf^^40filedump{0}{1}{/abs}`, docPos{1, 1}, "`\\pdf@filedump`"},
		{`\let\x\pdf@filedump`, docPos{1, 1}, "`\\let` copies or redefines `\\pdf@filedump`"},
		{`\csname pdf@filedump\endcsname{0}{1}{/abs}`, docPos{1, 1}, "pdf@filedump"},
		{`\ExplSyntaxOn \file_get_hex_dump:nnnN{/abs}{1}{19}\l_tmpa_tl`, docPos{1, 15}, "`\\file_get_hex_dump:nnnN`"},
		{`\file_hex_dump:nnn{/abs}{1}{2}`, docPos{1, 1}, "`\\file_hex_dump:nnn`"},
		{`\file_get_hex_dump:nN{/abs}\l_x_tl`, docPos{1, 1}, "file-reading"},
		{`\file_mdfive_hash:n{/abs}`, docPos{1, 1}, "`\\file_mdfive_hash:n`"},
		{`\file_get_mdfive_hash:nN{/abs}\l_x_tl`, docPos{1, 1}, "`\\file_get_mdfive_hash:nN`"},
		{`\file_size:n{/abs}`, docPos{1, 1}, "`\\file_size:n`"},
		{`\file_get_size:nN{/abs}\l_x_tl`, docPos{1, 1}, "`\\file_get_size:nN`"},
		{`\file_timestamp:n{/abs}`, docPos{1, 1}, "`\\file_timestamp:n`"},
		{`\file_get_timestamp:nN{/abs}\l_x_tl`, docPos{1, 1}, "`\\file_get_timestamp:nN`"},
		{`\__file_hex_dump:n{/abs}`, docPos{1, 1}, "`\\__file_hex_dump:n`"},
		// C2: loaders that bypass \usepackage.
		{`\makeatletter\@onefilewithoptions{embedfile}[][]\@pkgextension`, docPos{1, 14}, "`\\@onefilewithoptions` is an internal LaTeX package loader"},
		{`\makeatletter\@fileswithoptions\@pkgextension{embedfile}`, docPos{1, 14}, "`\\@fileswithoptions`"},
		{`\makeatletter\@fileswith@ptions\@pkgextension{x}`, docPos{1, 14}, "`\\@fileswith@ptions`"},
		{`\makeatletter\@loadwithoptions\@pkgextension\x{x}`, docPos{1, 14}, "`\\@loadwithoptions`"},
		{`\ExplSyntaxOn \file_input:n{embedfile.sty}`, docPos{1, 15}, "`\\file_input:n` loads `embedfile`"},
		{`\cs_new:Npn\lwx{\file_input:n{embedfile.sty}}`, docPos{1, 17}, "`\\file_input:n` loads `embedfile`"},
		{`\file_input_raw:n{embedfile}`, docPos{1, 1}, "`\\file_input_raw:n` loads `embedfile`"},
		{`\file_if_exist_input:nTF{attachfile2.sty}{}{}`, docPos{1, 1}, "`attachfile2`"},
		{`\file_if_exist_input:n{EmbedFile.sty}`, docPos{1, 1}, "`embedfile`"},
		{`\file_input:V \l_x_tl`, docPos{1, 1}, "`\\file_input:V` must name a literal file"},
		{`\file_input:n{\l_x_tl}`, docPos{1, 1}, "`\\file_input:n` must name a literal file"},
		// C3: \csname targets and aliases of aliasing commands.
		{`\expandafter\let\csname lwx\endcsname\pdfobj{}`, docPos{1, 13}, "`\\let` copies or redefines `\\pdfobj`"},
		{`\expandafter\let\csname lwx\endcsname=\special{}`, docPos{1, 13}, "`\\special`"},
		{`\expandafter\futurelet\csname a\endcsname\relax\pdfobj`, docPos{1, 13}, "`\\pdfobj`"},
		{`\let\L\let \L\x\pdfobj{}`, docPos{1, 1}, "`\\let` copies or redefines the aliasing command `\\let`"},
		{`\let\D\def`, docPos{1, 1}, "aliasing command `\\def`"},
		{`\let\D=\edef`, docPos{1, 1}, "`\\edef`"},
		{`\let\D\gdef`, docPos{1, 1}, "`\\gdef`"},
		{`\let\D\xdef`, docPos{1, 1}, "`\\xdef`"},
		{`\let\G\global`, docPos{1, 1}, "`\\global`"},
		{`\let\F\futurelet`, docPos{1, 1}, "`\\futurelet`"},
		{`\global\let\L\let`, docPos{1, 8}, "`\\let`"},
		{`\let\N\NewCommandCopy`, docPos{1, 1}, "`\\NewCommandCopy`"},
		{`\def\let{}`, docPos{1, 1}, "aliasing command `\\let`"},
		{`\ExplSyntaxOn \cs_set_eq:NN \L \cs_set_eq:NN`, docPos{1, 15}, "aliasing command `\\cs_set_eq:NN`"},
		{`\cs_set_eq:NN \L \let`, docPos{1, 1}, "`\\let`"},
		{`\NewCommandCopy{\L}{\let}`, docPos{1, 1}, "`\\let`"},
		{`\makeatletter\let\a@b\pdfobj`, docPos{1, 14}, "`\\pdfobj`"},
	}
	for _, tc := range cases {
		got := checkDoc(tc.src)
		if len(got) != 1 || (docPos{got[0].Line, got[0].Column}) != tc.at || !strings.Contains(got[0].Message, tc.msg) {
			t.Errorf("%q: got %+v, want one error at %v containing %q", tc.src, got, tc.at, tc.msg)
		}
	}
}

// dangerousNameSet lists every name of the review 3 set, built from the
// rule's own tables, so an addition to a table is tested in every
// position by TestDocumentBoundaryRule_DangerousNameMatrix.
func dangerousNameSet() map[string]nameGroup {
	set := map[string]nameGroup{}
	for n := range embedNames {
		set[n] = groupEmbed
	}
	for n := range fileReadCommands {
		set[n] = groupEmbed
	}
	for _, p := range expl3FileReads {
		set[`\`+p+":n"] = groupEmbed
	}
	for _, p := range expl3EmbedPrefixes {
		set[`\`+p+":nn"] = groupEmbed
	}
	for _, n := range []string{
		`\@onefilewithoptions`, `\load@onefilewithoptions`, `\load@onefile@withoptions`,
		`\@missing@onefilewithoptions`, `\@fileswithoptions`, `\@fileswith@ptions`,
		`\@fileswith@pti@ns`, `\@@fileswith@pti@ns`, `\@loadwithoptions`,
	} {
		set[n] = groupLoader
	}
	for n := range aliasCommands {
		set[n] = groupAlias
	}
	for _, n := range []string{`\global`, `\cs_set_eq:NN`, `\cs_new_eq:Nc`, `\cs_gset_eq:cN`, `\cs_set:Npn`, `\cs_gset:Npx`, `\cs_new_protected:cpn`, `\cs_set_nopar:Npe`} {
		set[n] = groupAlias
	}
	return set
}

// caretEncode writes the first letter of a control-sequence name in `^^`
// notation (`\pdfobj` -> `\^^70dfobj`).
func caretEncode(name string) string {
	return fmt.Sprintf(`\^^%02x%s`, name[1], name[2:])
}

// TestDocumentBoundaryRule_DangerousNameMatrix runs every name of the
// dangerous set through every position a name can take (review 3 of
// PR #67): each combination is exactly one error.
func TestDocumentBoundaryRule_DangerousNameMatrix(t *testing.T) {
	t.Parallel()
	set := dangerousNameSet()
	positions := []struct {
		name string
		make func(cs, bare string) string
	}{
		{"csname", func(_, b string) string { return `\csname ` + b + `\endcsname` }},
		{"csname caret", func(cs, _ string) string { return `\csname ` + caretEncode(cs)[1:] + `\endcsname` }},
		{"let source", func(cs, _ string) string { return `\let\lwx` + cs + ` ` }},
		{"let source caret", func(cs, _ string) string { return `\let\lwx` + caretEncode(cs) + ` ` }},
		{"let source =", func(cs, _ string) string { return `\let\lwx = ` + cs + ` ` }},
		{"global let source", func(cs, _ string) string { return `\global\let\lwx` + cs + ` ` }},
		{"let target", func(cs, _ string) string { return `\let` + cs + `\relax` }},
		{"let csname target", func(cs, _ string) string { return `\expandafter\let\csname lwx\endcsname` + cs + ` ` }},
		{"futurelet", func(cs, _ string) string { return `\futurelet\lwx\relax` + cs + ` ` }},
		{"cs_set_eq:NN", func(cs, _ string) string { return `\cs_set_eq:NN \lwx ` + cs + ` ` }},
		{"cs_new_eq:Nc", func(_, b string) string { return `\cs_new_eq:Nc \lwx {` + b + `}` }},
		{"NewCommandCopy", func(cs, _ string) string { return `\NewCommandCopy{\lwx}{` + cs + `}` }},
		{"LetLtxMacro", func(cs, _ string) string { return `\LetLtxMacro\lwx` + cs + ` ` }},
		{"def body", func(cs, _ string) string { return `\def\lwx{` + cs + `}` }},
		{"edef body", func(cs, _ string) string { return `\edef\lwx#1{` + cs + `}` }},
		{"newcommand body", func(cs, _ string) string { return `\newcommand\lwx[1]{` + cs + `}` }},
		{"cs_set:Npn body", func(cs, _ string) string { return `\cs_set:Npn \lwx #1 {` + cs + `}` }},
		{"cs_gset:Npx body", func(cs, _ string) string { return `\cs_gset:Npx \lwx {` + cs + `}` }},
		{"use:c", func(_, b string) string { return `\use:c{` + b + `}` }},
		{"exp_args:Nc", func(_, b string) string { return `\exp_args:Nc \lwx {` + b + `}` }},
		{"NewDocumentCommand body", func(cs, _ string) string { return `\NewDocumentCommand\lwx{m}{` + cs + `}` }},
		{"RenewDocumentCommand body", func(cs, _ string) string { return `\RenewDocumentCommand{\lwx}{}{` + cs + `}` }},
		{"NewExpandableDocumentCommand body", func(cs, _ string) string { return `\NewExpandableDocumentCommand\lwx{ m }{` + cs + `}` }},
		{"newrobustcmd body", func(cs, _ string) string { return `\newrobustcmd*\lwx[1]{` + cs + `}` }},
		{"UseName", func(_, b string) string { return `\UseName{` + b + `}` }},
		{"@nameuse", func(_, b string) string { return `\@nameuse{` + b + `}` }},
	}
	for cs, g := range set {
		if got := groupOf(cs); got != g {
			t.Errorf("groupOf(%s) = %d, want %d", cs, got, g)
		}
		bare := cs[1:]
		srcs := map[string]string{}
		for _, p := range positions {
			srcs[p.name] = p.make(cs, bare)
		}
		if g != groupAlias { // an aliasing command used directly is the ordinary case
			srcs["direct"] = cs + `\relax`
		}
		for pos, src := range srcs {
			if got := checkDoc(src); len(got) != 1 {
				t.Errorf("%s in %s: %q gives %d findings %+v, want 1", cs, pos, src, len(got), got)
			}
		}
	}
}

// TestDocumentBoundaryRule_LW159Review3 covers the routes of review 3 of
// PR #67 (D1-D3).
func TestDocumentBoundaryRule_LW159Review3(t *testing.T) {
	t.Parallel()
	cases := []struct {
		src string
		at  docPos
		msg string
	}{
		{`\makeatletter\load@onefilewithoptions{embedfile}[][]\@pkgextension`, docPos{1, 14}, "`\\load@onefilewithoptions` is an internal LaTeX package loader"},
		{`\makeatletter\@@fileswith@pti@ns\@pkgextension[]{embedfile}[]`, docPos{1, 14}, "`\\@@fileswith@pti@ns` is an internal LaTeX package loader"},
		{`\csname @onefilewithoptions\endcsname{embedfile}[][]\@pkgextension`, docPos{1, 1}, "`\\csname @onefilewithoptions\\endcsname`"},
		{`\def\L{\let}\L\x\pdfobj{}`, docPos{1, 1}, "`\\def` defines a macro that uses the aliasing command `\\let` without all its arguments"},
		{`\def\L{\let\x}`, docPos{1, 1}, "`\\let` without all its arguments"},
		{`\def\L#1{\let#1}`, docPos{1, 1}, "`\\let` without all its arguments"},
		{`\newcommand\L[2]{\let#1#2}`, docPos{1, 1}, "`\\let` without all its arguments"},
		{`\def\L#1{\let\x#1}`, docPos{1, 1}, "`\\let` without all its arguments"},
		{`\def\L#1#2{\cs_set_eq:NN #1 #2}`, docPos{1, 1}, "`\\cs_set_eq:NN` without all its arguments"},
		{`\newcommand\N{\def}`, docPos{1, 1}, "`\\def` without all its arguments"},
		{`\def\G{\global}`, docPos{1, 1}, "`\\global` without all its arguments"},
		{`\cs_set:Npn \L {\cs_set_eq:NN}`, docPos{1, 1}, "`\\cs_set_eq:NN` without all its arguments"},
		{`\expandafter\let\expandafter\L\csname let\endcsname`, docPos{1, 31}, "`\\csname let\\endcsname`"},
		{`\csname def\endcsname\x{}`, docPos{1, 1}, "`\\csname def\\endcsname`"},
		{`\ExplSyntaxOn \cs_set_eq:Nc \fd {file_get_hex_dump:nnnN}`, docPos{1, 15}, "`\\cs_set_eq:Nc` copies or redefines `\\file_get_hex_dump:nnnN`"},
		{`\cs_set:Npn \fd {\file_get_hex_dump:nnnN}`, docPos{1, 1}, "`\\cs_set:Npn` defines a macro that uses `\\file_get_hex_dump:nnnN`"},
		{`\use:c{file_get_hex_dump:nnnN}{/abs}{1}{19}\l_tmpa_tl`, docPos{1, 1}, "`\\use:c` builds the guarded command `\\file_get_hex_dump:nnnN`"},
	}
	for _, tc := range cases {
		got := checkDoc(tc.src)
		if len(got) != 1 || (docPos{got[0].Line, got[0].Column}) != tc.at || !strings.Contains(got[0].Message, tc.msg) {
			t.Errorf("%q: got %+v, want one error at %v containing %q", tc.src, got, tc.at, tc.msg)
		}
	}
}

// TestDocumentBoundaryRule_LW159Review4 covers review 4 of PR #67 (E1):
// the document-command and etoolbox definers, and the LaTeX2e name
// wrappers, treated like \newcommand and \use:c.
func TestDocumentBoundaryRule_LW159Review4(t *testing.T) {
	t.Parallel()
	cases := []struct {
		src string
		at  docPos
		msg string
	}{
		{`\NewDocumentCommand\LL{}{\let}\LL\x\pdfobj{}`, docPos{1, 1}, "`\\NewDocumentCommand` defines a macro that uses the aliasing command `\\let` without all its arguments"},
		{`\RenewDocumentCommand{\LL}{mm}{\let#1#2}`, docPos{1, 1}, "`\\RenewDocumentCommand`"},
		{`\ProvideDocumentCommand\LL{ O{x} m }{\def}`, docPos{1, 1}, "`\\ProvideDocumentCommand`"},
		{`\DeclareDocumentCommand\LL{}{\special{color push}}`, docPos{1, 1}, "`\\DeclareDocumentCommand` defines a macro that uses `\\special`"},
		{`\NewExpandableDocumentCommand\LL{}{\pdfobj}`, docPos{1, 1}, "`\\NewExpandableDocumentCommand`"},
		{`\NewDocumentCommand\pdfobj{}{}`, docPos{1, 1}, "`\\NewDocumentCommand` copies or redefines `\\pdfobj`"},
		{`\newrobustcmd\LL{\let}`, docPos{1, 1}, "`\\newrobustcmd` defines a macro that uses the aliasing command `\\let`"},
		{`\renewrobustcmd*\LL[2]{\let#1#2}`, docPos{1, 1}, "`\\renewrobustcmd`"},
		{`\providerobustcmd{\LL}{\saveimageresource}`, docPos{1, 1}, "`\\providerobustcmd`"},
		{`\let\N\NewDocumentCommand`, docPos{1, 1}, "aliasing command `\\NewDocumentCommand`"},
		{`\UseName{pdfobj}file{/abs}`, docPos{1, 1}, "`\\UseName` builds the guarded command `\\pdfobj`"},
		{`\makeatletter\@nameuse{special}{pdf:fstream @x (/abs)}`, docPos{1, 14}, "`\\@nameuse` builds the guarded command `\\special`"},
		{`\UseName {let}\x\relax`, docPos{1, 1}, "`\\let`"},
		{`\makeatletter\let\let@orig\relax`, docPos{1, 14}, "rename it"},
	}
	for _, tc := range cases {
		got := checkDoc(tc.src)
		if len(got) != 1 || (docPos{got[0].Line, got[0].Column}) != tc.at || !strings.Contains(got[0].Message, tc.msg) {
			t.Errorf("%q: got %+v, want one error at %v containing %q", tc.src, got, tc.at, tc.msg)
		}
	}
}

// TestDocumentBoundaryRule_OrdinaryAliasesAreClean keeps the ordinary
// preamble patterns of the review 3 false-positive list clean.
func TestDocumentBoundaryRule_OrdinaryAliasesAreClean(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`\let\oldsection\section \renewcommand\section{\oldsection}`,
		`\NewCommandCopy\oldx\x \RenewCommandCopy\x\oldx \DeclareCommandCopy\y\x`,
		`\let\origmaketitle\maketitle \def\maketitle{\origmaketitle\thispagestyle{empty}}`,
		`\makeatletter\def\@seccntformat#1{\csname the#1\endcsname\quad}\let\@oldmaketitle\@maketitle\makeatother`,
		`\global\let\oldfoot\footnote \expandafter\def\csname foo\endcsname{x} \let\x=\relax`,
		`\LetLtxMacro\oldemph\emph`,
		`\ExplSyntaxOn \cs_new_eq:NN \my_old:n \use:n \cs_set_eq:NN \mytitle \title \ExplSyntaxOff`,
		`\def\defaultfont{\rmfamily}\def\letterspace#1{#1}\newcommand\globalnote[1]{#1}\let\letterfont\sffamily`,
		`\renewcommand\maketitle{\begingroup\let\footnote\thanks\global\let\x\relax\endgroup}`,
		`\def\x{\def\y{z}}\def\x{\let\a\b}\newcommand*\z{\global\advance\c by 1}`,
		`\def\mk#1{\let#1\relax}\newcommand\setauthor[1]{\def\theauthor{#1}}\def\mkdef#1{\def#1{x}}`,
		`\ExplSyntaxOn \cs_new:Npn \my_a:n #1 { \cs_set_eq:NN \l_x \l_y #1 } \use:c { my_a:n } \ExplSyntaxOff`,
		`\NewDocumentCommand\foo{m}{\textbf{#1}}\DeclareRobustCommand\bar{\def\y{z}}\RenewDocumentCommand\baz{O{a} m}{#1#2}`,
		`\newcommand\mk[1]{\expandafter\let\csname x#1\endcsname\relax}\newrobustcmd\qq{\let\a\b}`,
		`\ExplSyntaxOn \cs_new_protected:Npn \my_set:n #1 {#1} \cs_generate_variant:Nn \my_set:n {V} \exp_args:Nc \my_set:n {foo} \ExplSyntaxOff`,
		`\UseName{foo}\makeatletter\@nameuse{bar@baz}\makeatother\UseName{\x}`,
		`\makeatletter\renewcommand\@makefnmark{\hbox{\@textsuperscript{\normalfont\@thefnmark}}}\makeatother`,
		`\usepackage{titlesec,fancyhdr,etoolbox}\pretocmd{\section}{\clearpage}{}{}\titleformat{\section}{\Large}{\thesection}{1em}{}`,
	} {
		if got := checkDoc(src); got != nil {
			t.Errorf("%q: unexpected findings %+v", src, got)
		}
	}
}

// TestDocumentBoundaryRule_LW159InCommentsAndVerbatim pins D-20: the rule
// reads LexRaw, which hides nothing, so an embedding construct inside a
// `%` comment or a verbatim body is still reported (a false positive the
// contract accepts; a miss it does not).
func TestDocumentBoundaryRule_LW159InCommentsAndVerbatim(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`% \special{pdf:fstream @x (/etc/hostname)}`,
		"\\begin{verbatim}\n\\pdfobj file {/etc/hostname}\n\\end{verbatim}",
		`% \usepackage{embedfile}`,
	} {
		if got := checkDoc(src); len(got) != 1 || !lw159Suggestions[got[0].Suggestion] {
			t.Errorf("%q: got %+v, want one embedding error", src, got)
		}
	}
}

// TestDocumentBoundaryRule_LW159Allowlisted checks that the safe forms of
// the LW-159 commands, and graphics through graphicx and hyperref, are not
// reported.
func TestDocumentBoundaryRule_LW159Allowlisted(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`\usepackage{graphicx}\usepackage[hidelinks]{hyperref}\includegraphics{assets/x.png}`,
		`\usepackage{graphicx}\newcommand{\logo}{\includegraphics[width=2cm]{assets/logo.pdf}}`,
		`\pdfobj {<< /Type /Catalog >>}`,
		`\immediate\pdfobj reserveobjnum`,
		`\immediate\pdfobj useobjnum 3 stream attr {/Type /XObject} {q Q}`,
		`\pdfextension obj stream {q Q}`,
		`\pdfextension catalog {/PageMode /UseOutlines}`,
		`\pdfximage width 2cm height 1.5 cm depth 0pt {assets/logo.pdf}`,
		`\pdfximage attr {/Alt (Logo)} page 2 mediabox {assets/a-b_c+d.pdf}`,
		`\immediate\saveimageresource width 2truecm {assets/logo.png}`,
		`\pdfextension ximage {assets/x.png}`,
		`\XeTeXpicfile "assets/x.png" scaled 500`,
		`\XeTeXpdffile assets/x.pdf page 2`,
		`\pdfmdfivesum{some text}`,
		`\special{papersize=\the\paperwidth,\the\paperheight}`,
		`\special{pdf:put @catalog << /PageMode /UseOutlines >>}`,
		`\special{pdf:docinfo << /Title (A) >>}`,
		`\special{pdf:bcontent}\special{pdf:econtent}`,
		`\special{pdf:pagesize width \the\paperwidth}`,
		`\special{ps: 0 0 moveto \the\x}`,
		`\special{color push rgb 1 0 0}`,
		`\special{x:fontmapline =a b}`,
		`\usepackage{attachfile2x,embedfiles}`,
		`\pdfextension literal direct {q}\pdfextension catalog {/A 1}\pdfextension refobj 3`,
		`\pdfextension annot width 1cm {/Subtype /Text}\pdfextension dest name {x} xyz`,
		`\special{dvipdfmx:config z 0}\special{header=l3backend-dvips.pro}\special{pst: x}`,
		`\special{background rgb 1 1 1}\special{landscape}\special{" 1 0 0 setrgbcolor a=b}`,
		`\input{chapters/embedfile-notes}\input{media9x}`,
		`\let\x\relax\let\pdfobjx\relax\def\x{\relax}\def\x#1{#1}`,
		`\ExplSyntaxOn \cs_set_eq:NN \x \relax \ExplSyntaxOff`,
		// hyperref's xdvipdfmx and dvips driver specials.
		`\special{pdf:docinfo<</Title(A)>>}\special{pdf:docview<</PageMode/UseOutlines>>}`,
		`\special{pdf:dest (x) [@thispage /XYZ @xpos @ypos null]}\special{pdf:bann<</Type/Annot>>}\special{pdf:eann}`,
		`\special{pdf:outline 1 <</Title (A)>>}\special{pdf:put @catalog<</PageLabels<<>>>>}`,
		`\special{ps:SDict begin H.S end}\special{ps::[begin] 0 0 moveto}`,
		// Review 2 controls.
		`\usepackage{pdftexcmds}\makeatletter\edef\h{\pdf@mdfivesum{abc}}\makeatother`,
		`\ExplSyntaxOn \file_input:n{chapters/a} \file_if_exist:nTF{x.tex}{}{} \str_mdfive_hash:n{x} \ExplSyntaxOff`,
		`\let\oldsection\section\expandafter\let\csname old@x\endcsname\relax`,
		`\makeatletter\let\a@b\relax\def\x{\let\y\z}\makeatother`,
		`\ExplSyntaxOn \cs_set_eq:NN \my_x:n \use:n \ExplSyntaxOff`,
	} {
		if got := checkDoc(src); got != nil {
			t.Errorf("%q: unexpected findings %+v", src, got)
		}
	}
}

// lw159Suggestions are the suggestions of the LW-159 findings.
var lw159Suggestions = map[string]bool{suggestEmbed: true, suggestImage: true}

// TestDocumentBoundaryRule_SolverOutputIsClean runs the rule over the
// preamble the solver generates for every engine, with every AST feature
// forced and the optional packages on: only its \documentclass line is
// reported, never an embedding error.
func TestDocumentBoundaryRule_SolverOutputIsClean(t *testing.T) {
	t.Parallel()
	cat := solver.NewCatalog()
	if err := cat.Register(append(solver.CoreOptionsA(), solver.CoreOptionsB()...)...); err != nil {
		t.Fatalf("register core catalog: %v", err)
	}
	reg := engines.DefaultRegistry()
	s := solver.NewSolver(cat, reg)
	g := workspace.NewDefaultPDFProfile("P", "PDF", "pdf", "C").PageGeometry
	forced := map[string]bool{}
	for _, id := range []string{
		solver.CoreXcolor, solver.CoreUlem, solver.CoreGraphicx, solver.CoreBooktabs,
		solver.CoreTabularx, solver.CoreHyperref, solver.CoreLuzMacros,
	} {
		forced[id] = true
	}
	for _, eng := range reg.All() {
		for name, in := range map[string]solver.SolveInput{
			"defaults": {EngineID: eng.ID, Mode: solver.Batch},
			"full": {
				EngineID: eng.ID,
				UserValues: map[string]any{
					solver.CoreSetspace: "onehalf", solver.CoreFancyhdr: true, solver.CoreTitlesec: true,
					solver.CoreBookmark: true, solver.CoreTocdepth: float64(1), solver.CoreBabelID: "english",
					solver.CoreMicrotype: true,
				},
				Forced: forced,
				Mode:   solver.Batch,
			},
		} {
			res, err := s.SolveWithPageGeometry(in, g)
			if err != nil {
				t.Fatalf("%s/%s: solve: %v", eng.ID, name, err)
			}
			if !strings.Contains(res.PreambleTex, "{graphicx}") && name == "full" {
				t.Fatalf("%s/%s: preamble does not load graphicx:\n%s", eng.ID, name, res.PreambleTex)
			}
			// The generated preamble starts with \documentclass, which the
			// injectable-preamble rule reports by design; no embedding
			// finding may appear.
			for _, d := range (DocumentBoundaryRule{}).Check(Input{EngineID: eng.ID, FilePath: "preamble.generated.tex", Source: res.PreambleTex}) {
				if d.Severity == SeverityWarning {
					continue // the luz macros use \csname and conditionals
				}
				if lw159Suggestions[d.Suggestion] || !strings.Contains(d.Message, "`\\documentclass`") {
					t.Errorf("%s/%s: unexpected PF-DOC-006 diagnostic on solver output: %+v\n%s", eng.ID, name, d, res.PreambleTex)
				}
			}
		}
	}
}

// TestDocumentBoundaryRule_AssemblerGoldensHaveNoEmbedding runs the rule
// over every file of the LW-049 assembler goldens. They are whole
// documents, so \documentclass and \begin{document} are reported as
// before; none of the LW-159 embedding errors is, although the goldens
// load graphicx and \includegraphics an in-project asset.
func TestDocumentBoundaryRule_AssemblerGoldensHaveNoEmbedding(t *testing.T) {
	t.Parallel()
	paths, err := filepath.Glob(filepath.Join("..", "exporter", "testdata", "assemble", "*.golden"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("no assembler goldens found")
	}
	graphics := 0
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range strings.Split("\n"+string(data), "\n=== ")[1:] {
			head, body, _ := strings.Cut(part, "\n")
			if strings.HasPrefix(head, "assets:") {
				continue
			}
			graphics += strings.Count(body, `\includegraphics`)
			for _, d := range checkDoc(body) {
				if lw159Suggestions[d.Suggestion] {
					t.Errorf("%s / %s: embedding finding %+v", filepath.Base(p), head, d)
				}
			}
		}
	}
	if graphics == 0 {
		t.Fatal("the goldens no longer \\includegraphics an asset")
	}
}

// pdfStreams returns the raw PDF and every stream body that inflates,
// which is where pdfTeX and LuaTeX put objects (object streams).
func pdfStreams(pdf []byte) [][]byte {
	out := [][]byte{pdf}
	for rest := pdf; ; {
		k := bytes.Index(rest, []byte("stream"))
		if k < 0 {
			return out
		}
		start := k + len("stream")
		if start < len(rest) && rest[start] == '\r' {
			start++
		}
		if start < len(rest) && rest[start] == '\n' {
			start++
		}
		if zr, err := zlib.NewReader(bytes.NewReader(rest[start:])); err == nil {
			body, _ := io.ReadAll(io.LimitReader(zr, 1<<20)) // a partial body still counts
			out = append(out, body)
		}
		rest = rest[start:]
	}
}

// TestDocumentBoundaryRule_EmbeddingSmoke proves that each blocked snippet
// really copies a file from outside the build dir into the PDF when it is
// not blocked, with the ADR-0002 kpathsea settings (openin_any=p,
// openout_any=p, shell_escape=f): the rule is the defence, not kpathsea.
// The negative control, \includegraphics of an asset inside the build
// dir, passes the rule and builds. It needs pdflatex, lualatex, xelatex
// (with xdvipdfmx) and runs only with LUZ_TEX_SMOKE=1.
func TestDocumentBoundaryRule_EmbeddingSmoke(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to run the real-engine embedding smoke test")
	}
	for _, e := range []string{"pdflatex", "lualatex", "xelatex"} {
		if _, err := exec.LookPath(e); err != nil {
			t.Skipf("%s not installed", e)
		}
	}
	outside := t.TempDir() // never inside a build dir
	const marker = "LW159-SECRET-7f3a"
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte(marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "openin_any=p", "openout_any=p", "shell_escape=f")
	build := func(t *testing.T, engine, dir, src string) []byte {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "main.tex"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(engine, "-no-shell-escape", "-interaction=nonstopmode", "-halt-on-error", "main.tex")
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s failed: %v\n%s", engine, err, out)
		}
		pdf, err := os.ReadFile(filepath.Join(dir, "main.pdf"))
		if err != nil {
			t.Fatal(err)
		}
		return pdf
	}
	// An outside PDF image whose content stream carries the marker.
	imgDir := t.TempDir()
	img := build(t, "pdflatex", imgDir, "\\pdfcompresslevel=0 \\pdfobjcompresslevel=0\n\\documentclass{article}\\begin{document}\\pdfliteral{\\%"+marker+"}x\\end{document}\n")
	image := filepath.Join(outside, "outside.pdf")
	if err := os.WriteFile(image, img, 0o600); err != nil {
		t.Fatal(err)
	}
	const lwObj = `\immediate\pdfextension obj {(\z)}\pdfextension refobj\numexpr\pdffeedback lastobj\relax`
	hexMarker := []byte(strings.ToUpper(hex.EncodeToString([]byte(marker))))
	cases := []struct {
		engine, preamble, body string
	}{
		{"pdflatex", `\immediate\pdfobj file {` + secret + `}\pdfrefobj\pdflastobj`, ""},
		{"pdflatex", `\immediate\pdfobj stream file {` + secret + `}\pdfrefobj\pdflastobj`, ""},
		{"lualatex", `\immediate\pdfextension obj file {` + secret + `}\pdfextension refobj\numexpr\pdffeedback lastobj\relax`, ""},
		{"lualatex", `\saveimageresource{` + image + `}`, `\useimageresource\lastsavedimageresourceindex`},
		{"xelatex", `\special{pdf:fstream @lwx (` + secret + `)}\special{pdf:put @resources << /LWX @lwx >>}`, ""},
		{"xelatex", `\special{pdf: fstream @lwx (` + secret + `)}\special{pdf:put @resources << /LWX @lwx >>}`, ""},
		{"xelatex", "", `\special{pdf:image width 1cm (` + image + `)}`},
		{"xelatex", "", `\special{pdf:epdf width 1cm (` + image + `)}`},
		{"xelatex", "", `\special{psfile=` + image + `}`},
		{"xelatex", "", `\special{ps: plotfile ` + image + `}`},
		{"xelatex", "", `\XeTeXpdffile "` + image + `" `},
		// Review 1 of PR #67: B1-B5.
		{"lualatex", `\immediate\pdfextension objfile {` + secret + `}\pdfextension refobj\numexpr\pdffeedback lastobj\relax`, ""},
		{"lualatex", `\immediate\pdfextension objstream file {` + secret + `}\pdfextension refobj\numexpr\pdffeedback lastobj\relax`, ""},
		{"xelatex", "", `\special{html:<img src="` + image + `">}`},
		{"xelatex", "", `\special{html:<IMG SRC="` + image + `">}`},
		{"xelatex", `\def\x#1{\special{#1}}`, `\x{pdf:fstream @lwx (` + secret + `)}\x{pdf:put @resources << /LWX @lwx >>}`},
		{"lualatex", `\makeatletter\input{embedfile.sty}\makeatother\embedfile{` + secret + `}`, ""},
		{"lualatex", `\InputIfFileExists{embedfile.sty}{}{}\embedfile{` + secret + `}`, ""},
		{"pdflatex", `\makeatletter\input{attachfile2.sty}\makeatother`, `\attachfile{` + secret + `}`},
		{"pdflatex", `\usepackage{pdfbase}\ExplSyntaxOn\pbs_pdfobj:nnn{}{fstream}{{}{` + secret + `}}\pbs_pdfobj:nnn{}{dict}{/X~\pbs_pdflastobj:}\ExplSyntaxOff`, ""},
		{"lualatex", `\usepackage{media9}`, `\includemedia[addresource=` + secret + `,width=1cm,height=1cm]{x}{` + secret + `}`},
		{"pdflatex", `\let\x\pdfobj{}\immediate\x file{` + secret + `}\pdfrefobj\pdflastobj`, ""},
		{"xelatex", `\let\x\special{}`, `\x{pdf:fstream @lwx (` + secret + `)}\x{pdf:put @resources << /LWX @lwx >>}`},
		// Review 2 of PR #67: C1-C3. C1 dumps the file as hex into \z,
		// which lwObj writes into a PDF object.
		{"lualatex", `\usepackage{pdftexcmds}\makeatletter\edef\z{\pdf@filedump{0}{17}{` + secret + `}}\makeatother` + lwObj, ""},
		{"lualatex", `\ExplSyntaxOn\file_get_hex_dump:nnnN{` + secret + `}{1}{17}\l_tmpa_tl\cs_set_eq:NN\z\l_tmpa_tl\ExplSyntaxOff` + lwObj, ""},
		{"lualatex", `\makeatletter\@onefilewithoptions{embedfile}[][]\@pkgextension\makeatother\embedfile{` + secret + `}`, ""},
		{"lualatex", `\makeatletter\@fileswithoptions\@pkgextension{embedfile}\makeatother\embedfile{` + secret + `}`, ""},
		{"lualatex", `\ExplSyntaxOn\cs_new:Npn\lwx{\file_input:n{embedfile.sty}}\ExplSyntaxOff\makeatletter\lwx\makeatother\embedfile{` + secret + `}`, ""},
		{"pdflatex", `\expandafter\let\csname lwx\endcsname\pdfobj{}\immediate\csname lwx\endcsname file{` + secret + `}\pdfrefobj\pdflastobj`, ""},
		{"pdflatex", `\let\L\let \L\x\pdfobj{}\immediate\x file{` + secret + `}\pdfrefobj\pdflastobj`, ""},
		// Review 3 of PR #67: D1-D3.
		{"lualatex", `\makeatletter\load@onefilewithoptions{embedfile}[][]\@pkgextension\makeatother\embedfile{` + secret + `}`, ""},
		{"lualatex", `\makeatletter\@@fileswith@pti@ns\@pkgextension[]{embedfile}[]\makeatother\embedfile{` + secret + `}`, ""},
		{"lualatex", `\makeatletter\csname @onefilewithoptions\endcsname{embedfile}[][]\@pkgextension\makeatother\embedfile{` + secret + `}`, ""},
		{"pdflatex", `\def\L{\let}\L\x\pdfobj{}\immediate\x file{` + secret + `}\pdfrefobj\pdflastobj`, ""},
		{"pdflatex", `\expandafter\let\expandafter\L\csname let\endcsname \L\x\pdfobj{}\immediate\x file{` + secret + `}\pdfrefobj\pdflastobj`, ""},
		{"lualatex", `\ExplSyntaxOn\cs_set_eq:Nc\fd{file_get_hex_dump:nnnN}\fd{` + secret + `}{1}{17}\l_tmpa_tl\cs_set_eq:NN\z\l_tmpa_tl\ExplSyntaxOff` + lwObj, ""},
		{"lualatex", `\ExplSyntaxOn\cs_set:Npn\fd{\file_get_hex_dump:nnnN}\fd{` + secret + `}{1}{17}\l_tmpa_tl\cs_set_eq:NN\z\l_tmpa_tl\ExplSyntaxOff` + lwObj, ""},
		{"lualatex", `\ExplSyntaxOn\use:c{file_get_hex_dump:nnnN}{` + secret + `}{1}{17}\l_tmpa_tl\cs_set_eq:NN\z\l_tmpa_tl\ExplSyntaxOff` + lwObj, ""},
		// Review 4 of PR #67: E1 and the name wrappers.
		{"pdflatex", `\NewDocumentCommand\LL{}{\let}\LL\x\pdfobj{}\immediate\x file{` + secret + `}\pdfrefobj\pdflastobj`, ""},
		{"pdflatex", `\usepackage{etoolbox}\newrobustcmd\LL{\let}\LL\x\pdfobj{}\immediate\x file{` + secret + `}\pdfrefobj\pdflastobj`, ""},
		{"pdflatex", `\immediate\UseName{pdfobj}file{` + secret + `}\pdfrefobj\pdflastobj`, ""},
		{"xelatex", `\makeatletter\@nameuse{special}{pdf:fstream @lwx (` + secret + `)}\@nameuse{special}{pdf:put @resources << /LWX @lwx >>}\makeatother`, ""},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("%02d_%s", i, tc.engine), func(t *testing.T) {
			snippet := tc.preamble + tc.body
			if got := checkDoc(snippet); len(got) == 0 {
				t.Fatalf("rule does not report %q", snippet)
			}
			pdf := build(t, tc.engine, t.TempDir(), "\\documentclass{article}\n"+tc.preamble+"\n\\begin{document}x"+tc.body+"\\end{document}\n")
			for _, s := range pdfStreams(pdf) {
				if bytes.Contains(s, []byte(marker)) || bytes.Contains(bytes.ToUpper(s), hexMarker) {
					return
				}
			}
			t.Fatalf("the PDF does not contain the outside file")
		})
	}
	t.Run("control_includegraphics", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "assets", "x.pdf"), img, 0o600); err != nil {
			t.Fatal(err)
		}
		preamble := `\usepackage{graphicx}\usepackage[hidelinks]{hyperref}`
		body := `\includegraphics[width=1cm]{assets/x.pdf}`
		if got := checkDoc(preamble + body); got != nil {
			t.Fatalf("rule reports the control: %+v", got)
		}
		for _, e := range []string{"pdflatex", "lualatex", "xelatex"} {
			if pdf := build(t, e, dir, "\\documentclass{article}\n"+preamble+"\n\\begin{document}"+body+"\\end{document}\n"); len(pdf) == 0 {
				t.Fatalf("%s: empty PDF", e)
			}
		}
	})
}

// LW-315: both arguments of the import package's commands are literal, as the one of \input.
func TestDocumentBoundaryRule_Import(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]bool{
		`\import{a/}{b}`: false, `\import* {a/b} {c.tex}`: false, `\import{}{b}`: false, `\subimport{ }{b}`: false,
		`\newcommand{\import}[2]{}`: false, `\let\x\import`: false,
		`\import{\x}{b}`: true, `\import{a/}{\x}`: true, `\import*{a/}{\x}`: true, `\import* {\x}{b}`: true, `\import{a/}\x`: true,
		`\import{a/}{}`: true, `\import{a/}{|ls}`: true, `\subincludefrom{a/}{#1}`: true, `\inputfrom{~}{b}`: true,
		`\import{}{embedfile.sty}`: true,
	} {
		got := checkDoc(src)
		if (len(got) == 1) != want || len(got) > 1 {
			t.Errorf("%s: %+v, want an error: %v", src, got, want)
		}
	}
}
