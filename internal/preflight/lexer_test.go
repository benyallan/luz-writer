package preflight_test

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/benyallan/luz-writer/internal/preflight"
)

type tk = preflight.Token

const (
	cmd = preflight.Command
	bg  = preflight.BeginGroup
	eg  = preflight.EndGroup
	txt = preflight.Text
	com = preflight.Comment
)

func TestLex(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		src  string
		want []tk
	}{
		{"empty", "", nil},
		{"command and group", `\section{Intro}`, []tk{
			{cmd, `\section`, 1, 1}, {bg, "{", 1, 9}, {txt, "Intro", 1, 10}, {eg, "}", 1, 15},
		}},
		{"escaped percent versus comment", "50\\% off % note\nx", []tk{
			{txt, "50", 1, 1}, {cmd, `\%`, 1, 3}, {txt, " off ", 1, 5}, {com, "% note", 1, 10}, {txt, "\nx", 1, 16},
		}},
		{"line break command then comment", `a\\% c`, []tk{
			{txt, "a", 1, 1}, {cmd, `\\`, 1, 2}, {com, "% c", 1, 4},
		}},
		{"comment hides braces", "%{\n}", []tk{
			{com, "%{", 1, 1}, {txt, "\n", 1, 3}, {eg, "}", 2, 1},
		}},
		{"verb pipe", `\verb|{%}| x`, []tk{
			{txt, `\verb|{%}|`, 1, 1}, {txt, " x", 1, 11},
		}},
		{"verb other delimiters", `\verb+a}b+\verb!%!`, []tk{
			{txt, `\verb+a}b+`, 1, 1}, {txt, `\verb!%!`, 1, 11},
		}},
		{"verb star", `\verb*/a b/{`, []tk{
			{txt, `\verb*/a b/`, 1, 1}, {bg, "{", 1, 12},
		}},
		{"verb multibyte delimiter", "\\verb€{€}", []tk{
			{txt, "\\verb€{€", 1, 1}, {eg, "}", 1, 9},
		}},
		{"verb unterminated runs to end of line", "\\verb|abc\n}", []tk{
			{txt, `\verb|abc`, 1, 1}, {txt, "\n", 1, 10}, {eg, "}", 2, 1},
		}},
		{"verb unterminated at EOF", `\verb|{`, []tk{
			{txt, `\verb|{`, 1, 1},
		}},
		{"verb without delimiter at EOF", `\verb`, []tk{{cmd, `\verb`, 1, 1}}},
		{"verb without delimiter before newline", "\\verb\n{", []tk{
			{cmd, `\verb`, 1, 1}, {txt, "\n", 1, 6}, {bg, "{", 2, 1},
		}},
		{"verbatim is not verb", `\verbatimfont{x}`, []tk{
			{cmd, `\verbatimfont`, 1, 1}, {bg, "{", 1, 14}, {txt, "x", 1, 15}, {eg, "}", 1, 16},
		}},
		{"verbatim environment", "\\begin{verbatim}\n% {not}\n\\end{verbatim}", []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "verbatim", 1, 8}, {eg, "}", 1, 16},
			{txt, "\n% {not}\n", 1, 17},
			{cmd, `\end`, 3, 1}, {bg, "{", 3, 5}, {txt, "verbatim", 3, 6}, {eg, "}", 3, 14},
		}},
		{"lstlisting with options", `\begin{lstlisting}[language=TeX]\x}\end{lstlisting}`, []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "lstlisting", 1, 8}, {eg, "}", 1, 18},
			{txt, `[language=TeX]`, 1, 19}, {cmd, `\x`, 1, 33}, {eg, "}", 1, 35},
			{cmd, `\end`, 1, 36}, {bg, "{", 1, 40}, {txt, "lstlisting", 1, 41}, {eg, "}", 1, 51},
		}},
		{"verbatim star ignores end of other env", `\begin{verbatim*}\end{verbatim}\end{verbatim*}`, []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "verbatim*", 1, 8}, {eg, "}", 1, 17},
			{txt, `\end{verbatim}`, 1, 18},
			{cmd, `\end`, 1, 32}, {bg, "{", 1, 36}, {txt, "verbatim*", 1, 37}, {eg, "}", 1, 46},
		}},
		{"space between begin and env name", `\begin {Verbatim}%\end{Verbatim}`, []tk{
			{cmd, `\begin`, 1, 1}, {txt, " ", 1, 7}, {bg, "{", 1, 8}, {txt, "Verbatim", 1, 9}, {eg, "}", 1, 17},
			{txt, "%", 1, 18},
			{cmd, `\end`, 1, 19}, {bg, "{", 1, 23}, {txt, "Verbatim", 1, 24}, {eg, "}", 1, 32},
		}},
		{"empty verbatim body", `\begin{verbatim}\end{verbatim}`, []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "verbatim", 1, 8}, {eg, "}", 1, 16},
			{cmd, `\end`, 1, 17}, {bg, "{", 1, 21}, {txt, "verbatim", 1, 22}, {eg, "}", 1, 30},
		}},
		{"unterminated verbatim environment runs to EOF", "\\begin{verbatim}a}%\n{", []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "verbatim", 1, 8}, {eg, "}", 1, 16},
			{txt, "a}%\n{", 1, 17},
		}},
		{"unterminated begin group", `\begin{verbatim`, []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "verbatim", 1, 8},
		}},
		{"ordinary environment", `\begin{itemize}%x`, []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "itemize", 1, 8}, {eg, "}", 1, 15}, {com, "%x", 1, 16},
		}},
		{"nested groups", `{a{b}}`, []tk{
			{bg, "{", 1, 1}, {txt, "a", 1, 2}, {bg, "{", 1, 3}, {txt, "b", 1, 4}, {eg, "}", 1, 5}, {eg, "}", 1, 6},
		}},
		{"unbalanced groups are tokenized as-is", `}}{`, []tk{
			{eg, "}", 1, 1}, {eg, "}", 1, 2}, {bg, "{", 1, 3},
		}},
		{"CRLF is one line break", "a\r\n\\b\r\nc", []tk{
			{txt, "a\r\n", 1, 1}, {cmd, `\b`, 2, 1}, {txt, "\r\nc", 2, 3},
		}},
		{"comment stops before CRLF", "%a\r\nb", []tk{
			{com, "%a", 1, 1}, {txt, "\r\nb", 1, 3},
		}},
		{"lone CR is a line break", "a\r\\b", []tk{
			{txt, "a\r", 1, 1}, {cmd, `\b`, 2, 1},
		}},
		{"control symbol before CRLF", "\\\r\n{", []tk{
			{cmd, "\\\r", 1, 1}, {txt, "\n", 2, 1}, {bg, "{", 2, 1},
		}},
		{"multibyte columns count code points", "é€{\\ç}", []tk{
			{txt, "é€", 1, 1}, {bg, "{", 1, 3}, {cmd, `\ç`, 1, 4}, {eg, "}", 1, 6},
		}},
		{"multibyte comment", "ação % comentário\n\\x", []tk{
			{txt, "ação ", 1, 1}, {com, "% comentário", 1, 6}, {txt, "\n", 1, 18}, {cmd, `\x`, 2, 1},
		}},
		{"at sign is not a letter", `\@ifpackageloaded`, []tk{
			{cmd, `\@`, 1, 1}, {txt, "ifpackageloaded", 1, 3},
		}},
		{"trailing backslash", `a\`, []tk{{txt, "a", 1, 1}, {cmd, `\`, 1, 2}}},
		{"invalid UTF-8 byte is one column", "\xff{", []tk{{txt, "\xff", 1, 1}, {bg, "{", 1, 2}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := preflight.Lex(tt.src)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Lex(%q)\n got: %v\nwant: %v", tt.src, got, tt.want)
			}
			checkInvariants(t, tt.src, got)
			if again := preflight.Lex(tt.src); !reflect.DeepEqual(again, got) {
				t.Fatalf("Lex(%q) is not deterministic", tt.src)
			}
		})
	}
}

// checkInvariants asserts properties every Lex result must hold. Tokens are
// non-empty, have a known kind and positions that never go backwards. They
// also cover src exactly: each token's source span runs from its position
// to the next token's (or to the end of src), with no gaps or overlaps.
// Every Value equals its span byte for byte, except a Command whose span
// contains "^^", which may instead hold the decoded span (LW-114).
func checkInvariants(t *testing.T, src string, toks []preflight.Token) {
	t.Helper()
	prevLine, prevCol := 1, 0
	for i, tok := range toks {
		if tok.Value == "" {
			t.Fatalf("token %d of %q is empty: %+v", i, src, tok)
		}
		if tok.Kind < preflight.Command || tok.Kind > preflight.Comment {
			t.Fatalf("token %d of %q has unknown kind %v", i, src, tok.Kind)
		}
		if tok.Line < prevLine || (tok.Line == prevLine && tok.Column < prevCol) || tok.Column < 1 {
			t.Fatalf("token %d of %q goes backwards: %d:%d after %d:%d", i, src, tok.Line, tok.Column, prevLine, prevCol)
		}
		prevLine, prevCol = tok.Line, tok.Column
	}

	pos, isStart := sourcePositions(src)
	cur := 0
	for i, tok := range toks {
		here := [2]int{tok.Line, tok.Column}
		if !isStart[cur] || pos[cur] != here {
			t.Fatalf("token %d of %q is at %v, but its span starts at byte %d (%v)", i, src, here, cur, pos[cur])
		}
		// endsHere reports whether a span ending at byte o hands over to the
		// next token (or ends src for the last token).
		endsHere := func(o int) bool {
			if i == len(toks)-1 {
				return o == len(src)
			}
			return o < len(src) && isStart[o] && pos[o] == [2]int{toks[i+1].Line, toks[i+1].Column}
		}
		end := -1
		if strings.HasPrefix(src[cur:], tok.Value) && endsHere(cur+len(tok.Value)) {
			end = cur + len(tok.Value)
		} else if tok.Kind == preflight.Command {
			for o := cur + 1; o <= len(src); o++ {
				if !endsHere(o) {
					continue
				}
				if span := src[cur:o]; strings.Contains(span, "^^") && decodeCarets(span) == tok.Value {
					end = o
					break
				}
			}
		}
		if end < 0 {
			t.Fatalf("token %d of %q (%+v) matches no source span starting at byte %d", i, src, tok, cur)
		}
		cur = end
	}
	if cur != len(src) {
		t.Fatalf("tokens of %q cover only %d of %d bytes", src, cur, len(src))
	}
}

// sourcePositions returns, for every byte offset of src and for len(src),
// the 1-based line and UTF-16 column that offset has, and whether a
// character starts there. It is an independent model of the D-19 rules.
func sourcePositions(src string) ([][2]int, []bool) {
	pos := make([][2]int, len(src)+1)
	isStart := make([]bool, len(src)+1)
	line, col, prevCR := 1, 1, false
	for o := 0; o < len(src); {
		pos[o], isStart[o] = [2]int{line, col}, true
		r, size := utf8.DecodeRuneInString(src[o:])
		switch {
		case r == '\n':
			if !prevCR {
				line, col = line+1, 1
			}
			prevCR = false
		case r == '\r':
			line, col, prevCR = line+1, 1, true
		default:
			col += utf16.RuneLen(r) // an invalid byte decodes to U+FFFD: one unit
			prevCR = false
		}
		o += size
	}
	pos[len(src)], isStart[len(src)] = [2]int{line, col}, true
	return pos, isStart
}

// caretForm matches what may follow a ^: the forms of 3 to 6 carets with as many lowercase hex
// digits, ^^xx, ^^ at the end of a line, and ^^c for c below 128.
var caretForm = regexp.MustCompile(`^(?:\^{5}([0-9a-f]{6})|\^{4}([0-9a-f]{5})|\^{3}([0-9a-f]{4})|\^{2}([0-9a-f]{3})|` +
	`\^([0-9a-f]{2})|\^( *[\r\n]|$)|\^([\x00-\x7f]))`)

// decodeCarets is a reference decoder for TeX's ^^ notation (see caretForm).
// A decoded ^ may start another sequence with the raw characters after it.
func decodeCarets(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c, size := utf8.DecodeRuneInString(s[i:])
		i += size
		for c == '^' {
			m := caretForm.FindStringSubmatchIndex(s[i:])
			if m == nil {
				break
			}
			end := m[1]
			switch g := func(n int) string { return s[i+m[2*n] : i+m[2*n+1]] }; {
			case m[12] >= 0: // the spaces and the line break stay
				c, end = 'M', m[12]
			case m[14] >= 0:
				c = rune(g(7)[0] ^ 0x40)
			default:
				for n := 1; n <= 5; n++ {
					if m[2*n] >= 0 {
						v, _ := strconv.ParseUint(g(n), 16, 32)
						c = rune(v)
					}
				}
			}
			i += end
		}
		b.WriteRune(c)
	}
	return b.String()
}

func TestTokenKind_String(t *testing.T) {
	t.Parallel()
	for kind, want := range map[preflight.TokenKind]string{
		cmd: "Command", bg: "BeginGroup", eg: "EndGroup", txt: "Text", com: "Comment", 99: "TokenKind(99)",
	} {
		if got := kind.String(); got != want {
			t.Errorf("TokenKind(%d).String() = %q, want %q", int(kind), got, want)
		}
	}
}

func FuzzLex(f *testing.F) {
	for _, seed := range []string{
		"", `\`, `\verb`, `\verb|`, `\verb*`, "\\verb\r\n", `\begin`, `\begin{`, `\begin{verbatim}`,
		"\\begin{lstlisting}x\\end{lstlisting}", "50\\% % c\r\n{}", "é\xff\r\r\n\\€", `{\verb€x€}`,
		`\^^77rite18`, `^^5c^^5e^77rite`, "^^^^007b^^", "\\p^^  \nx", "\\writ^^^^^^000065^^^065^^^^^00065", `\verb * |x|`, `\verb *|*\write18{c}|`, "\\verb\t*|x|", "\\verb \t\t|*\\write18{c}|", "\\begin\r\n {minted}{x}\\end{minted}",
		`\lstinline[a]{b{c}}`, `\mintinline{tex}|x|`, `\Verb*!x!`, `\makeatletter\@x\makeatother`, "😀\\x𝄞",
		"\\begin{Verbatim}%\n[commandchars=\\\\\\{\\}]\n\\pa\n\\end{Verbatim}", "\\begin{comment}\n\\write18{x}\n\\end{comment}",
		`\item[\verb|]%| x]\verb|a|`, "\\begin{thm}[\\begin{verbatim}]%\\end{verbatim}",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, src string) {
		checkInvariants(t, src, preflight.Lex(src))
		raw := preflight.LexRaw(src)
		checkInvariants(t, src, raw)
		checkRawHidesNothing(t, src, raw)
	})
}

func TestSortDiagnostics(t *testing.T) {
	t.Parallel()
	d := func(file string, line, col int, code, msg string) preflight.PreFlightDiagnostic {
		return preflight.PreFlightDiagnostic{RuleCode: code, Severity: preflight.SeverityError, FilePath: file, Line: line, Column: col, Message: msg}
	}
	in := []preflight.PreFlightDiagnostic{
		d("b.tex", 1, 1, "PF-ENG-001", "b"),
		d("a.tex", 2, 1, "PF-SYN-003", "first tie"),
		d("a.tex", 10, 1, "PF-ENG-001", "line 10 sorts after line 2"),
		d("a.tex", 2, 1, "PF-DOC-006", "code"),
		d("a.tex", 2, 1, "PF-SYN-003", "second tie"),
		d("a.tex", 0, 0, "PF-AST-004", "file-level"),
		d("a.tex", 2, 3, "PF-ENG-001", "column"),
	}
	want := []string{"file-level", "code", "first tie", "second tie", "column", "line 10 sorts after line 2", "b"}

	got := append([]preflight.PreFlightDiagnostic(nil), in...)
	preflight.SortDiagnostics(got)
	if msgs := messages(got); !reflect.DeepEqual(msgs, want) {
		t.Fatalf("SortDiagnostics order\n got: %q\nwant: %q", msgs, want)
	}

	// Deterministic for every rotation of the input, except that equal keys
	// keep their input order (stability).
	for r := range in {
		rot := append(append([]preflight.PreFlightDiagnostic(nil), in[r:]...), in[:r]...)
		preflight.SortDiagnostics(rot)
		msgs := messages(rot)
		first := indexOf(in[r:], "first tie") >= 0 == (indexOf(in[r:], "second tie") >= 0)
		w := want
		if !first {
			// The rotation moved "second tie" ahead of "first tie".
			w = []string{"file-level", "code", "second tie", "first tie", "column", "line 10 sorts after line 2", "b"}
		}
		if !reflect.DeepEqual(msgs, w) {
			t.Fatalf("rotation %d\n got: %q\nwant: %q", r, msgs, w)
		}
	}

	preflight.SortDiagnostics(nil) // must not panic
}

func messages(ds []preflight.PreFlightDiagnostic) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.Message
	}
	return out
}

func indexOf(ds []preflight.PreFlightDiagnostic, msg string) int {
	for i, d := range ds {
		if d.Message == msg {
			return i
		}
	}
	return -1
}

func TestPreFlightDiagnostic_JSON(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   preflight.PreFlightDiagnostic
		want string
	}{
		{"all fields", preflight.PreFlightDiagnostic{
			RuleCode: "PF-SYN-003", Severity: preflight.SeverityError, FilePath: "preambles/custom.tex",
			Line: 3, Column: 7, Message: "unbalanced {", Suggestion: "add }",
		}, `{"ruleCode":"PF-SYN-003","severity":"error","filePath":"preambles/custom.tex","line":3,"column":7,"message":"unbalanced {","suggestion":"add }"}`},
		{"optional fields omitted", preflight.PreFlightDiagnostic{
			RuleCode: "PF-ORD-002", Severity: preflight.SeverityWarning, FilePath: "p.tex", Message: "m",
		}, `{"ruleCode":"PF-ORD-002","severity":"warning","filePath":"p.tex","message":"m"}`},
		{"hint with empty required fields", preflight.PreFlightDiagnostic{Severity: preflight.SeverityHint},
			`{"ruleCode":"","severity":"hint","filePath":"","message":""}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b, err := json.Marshal(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tt.want {
				t.Fatalf("json\n got: %s\nwant: %s", b, tt.want)
			}
			var back preflight.PreFlightDiagnostic
			if err := json.Unmarshal(b, &back); err != nil || back != tt.in {
				t.Fatalf("round trip = %+v, %v; want %+v", back, err, tt.in)
			}
		})
	}
}

// fakeRule proves the Rule interface is implementable with the Input shape.
type fakeRule struct{}

func (fakeRule) Code() string { return "PF-TST-000" }

func (fakeRule) Check(in preflight.Input) []preflight.PreFlightDiagnostic {
	var out []preflight.PreFlightDiagnostic
	for _, tok := range preflight.Lex(in.Source) {
		if tok.Kind == preflight.Command && tok.Value == `\write` {
			out = append(out, preflight.PreFlightDiagnostic{
				RuleCode: "PF-TST-000", Severity: preflight.SeverityError, FilePath: in.FilePath,
				Line: tok.Line, Column: tok.Column, Message: in.EngineID + " " + in.ProjectRoot,
			})
		}
	}
	return out
}

func TestRule_Interface(t *testing.T) {
	t.Parallel()
	var r preflight.Rule = fakeRule{}
	got := r.Check(preflight.Input{EngineID: "lualatex", FilePath: "p.tex", ProjectRoot: "/proj", Source: "% \\write\n\\verb|\\write| \\write"})
	want := []preflight.PreFlightDiagnostic{{RuleCode: r.Code(), Severity: preflight.SeverityError, FilePath: "p.tex", Line: 2, Column: 15, Message: "lualatex /proj"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Check\n got: %+v\nwant: %+v", got, want)
	}
}

// runLexCases runs a Lex table test with the shared invariants.
func runLexCases(t *testing.T, tests []struct {
	name string
	src  string
	want []tk
}) {
	t.Helper()
	runCases(t, "Lex", preflight.Lex, tests)
}

func runCases(t *testing.T, fn string, lex func(string) []preflight.Token, tests []struct {
	name string
	src  string
	want []tk
}) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := lex(tt.src)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("%s(%q)\n got: %v\nwant: %v", fn, tt.src, got, tt.want)
			}
			checkInvariants(t, tt.src, got)
		})
	}
}

// TestLex_VerbAndBeginSpacing covers LW-114 items 2 and 3.
func TestLex_VerbAndBeginSpacing(t *testing.T) {
	t.Parallel()
	runLexCases(t, []struct {
		name string
		src  string
		want []tk
	}{
		{"verb with leading space", `\verb |a{|b`, []tk{
			{txt, `\verb |a{|`, 1, 1}, {txt, "b", 1, 11},
		}},
		{"verb with leading tab", "\\verb\t+%+", []tk{{txt, "\\verb\t+%+", 1, 1}}},
		// The cases below follow lualatex (LaTeX2e 2023-11-01); see PR #13.
		{"space before star makes star the delimiter", `\verb *|x|*{`, []tk{
			{txt, `\verb *|x|*`, 1, 1}, {bg, "{", 1, 12},
		}},
		{"space before star, unterminated, runs to end of line", "\\verb * |%|}\n}", []tk{
			{txt, `\verb * |%|}`, 1, 1}, {txt, "\n", 1, 13}, {eg, "}", 2, 1},
		}},
		{"star form cannot hide a command TeX runs", `\verb *|*\write18{c}|`, []tk{
			{txt, `\verb *|*`, 1, 1}, {cmd, `\write`, 1, 10}, {txt, "18", 1, 16},
			{bg, "{", 1, 18}, {txt, "c", 1, 19}, {eg, "}", 1, 20}, {txt, "|", 1, 21},
		}},
		{"tab before star keeps the star form", "\\verb\t*|a b|{", []tk{
			{txt, "\\verb\t*|a b|", 1, 1}, {bg, "{", 1, 13},
		}},
		{"spaces after verb star are skipped", `\verb* |a b|{`, []tk{
			{txt, `\verb* |a b|`, 1, 1}, {bg, "{", 1, 13},
		}},
		{"spaces and tabs after verb star are skipped", "\\verb*\t |x|", []tk{{txt, "\\verb*\t |x|", 1, 1}}},
		{"reviewer input: write18 is verbatim after verb star", `\verb* a b\write18{c}a{`, []tk{
			{txt, `\verb* a b\write18{c}a`, 1, 1}, {bg, "{", 1, 23},
		}},
		{"verb: a tab after a space is the delimiter (reviewer F5 repro)", "\\verb \t\t|*\\immediate\\write18{echo HIDDEN}|", []tk{
			{txt, "\\verb \t\t", 1, 1}, {txt, "|*", 1, 9}, {cmd, `\immediate`, 1, 11}, {cmd, `\write`, 1, 21},
			{txt, "18", 1, 27}, {bg, "{", 1, 29}, {txt, "echo HIDDEN", 1, 30}, {eg, "}", 1, 41}, {txt, "|", 1, 42},
		}},
		{"verb: tab delimiter after a space", "\\verb \t|x\t{", []tk{{txt, "\\verb \t|x\t", 1, 1}, {bg, "{", 1, 11}}},
		{"verb: leading tabs skipped, then spaces, then a tab delimiter", "\\verb\t \tab\t}", []tk{
			{txt, "\\verb\t \tab\t", 1, 1}, {eg, "}", 1, 12},
		}},
		{"verb: unterminated tab delimiter runs to end of line", "\\verb \t|x\n}", []tk{
			{txt, "\\verb \t|x", 1, 1}, {txt, "\n", 1, 10}, {eg, "}", 2, 1},
		}},
		{"verb star: spaces then tabs are skipped", "\\verb* \t|x|{", []tk{{txt, "\\verb* \t|x|", 1, 1}, {bg, "{", 1, 12}}},
		{"verb with only spaces before newline", "\\verb  \n{", []tk{
			{cmd, `\verb`, 1, 1}, {txt, "  \n", 1, 6}, {bg, "{", 2, 1},
		}},
		{"verb star without delimiter before newline", "\\verb*\n{", []tk{
			{cmd, `\verb`, 1, 1}, {txt, "*\n", 1, 6}, {bg, "{", 2, 1},
		}},
		{"begin across one newline", "\\begin\n  {verbatim}{\\end{verbatim}", []tk{
			{cmd, `\begin`, 1, 1}, {txt, "\n  ", 1, 7}, {bg, "{", 2, 3}, {txt, "verbatim", 2, 4}, {eg, "}", 2, 12},
			{txt, "{", 2, 13},
			{cmd, `\end`, 2, 14}, {bg, "{", 2, 18}, {txt, "verbatim", 2, 19}, {eg, "}", 2, 27},
		}},
		{"begin across spaces and one CRLF", "\\begin \r\n{comment}%\\end{comment}", []tk{
			{cmd, `\begin`, 1, 1}, {txt, " \r\n", 1, 7}, {bg, "{", 2, 1}, {txt, "comment", 2, 2}, {eg, "}", 2, 9},
			{txt, "%", 2, 10},
			{cmd, `\end`, 2, 11}, {bg, "{", 2, 15}, {txt, "comment", 2, 16}, {eg, "}", 2, 23},
		}},
		{"begin across two newlines is not verbatim", "\\begin\n\n{verbatim}{", []tk{
			{cmd, `\begin`, 1, 1}, {txt, "\n\n", 1, 7}, {bg, "{", 3, 1}, {txt, "verbatim", 3, 2}, {eg, "}", 3, 10},
			{bg, "{", 3, 11},
		}},
		{"env name broken by a newline is not verbatim", "\\begin{verb\natim}%", []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "verb\natim", 1, 8}, {eg, "}", 2, 5}, {com, "%", 2, 6},
		}},
		{"env name over 64 characters is not looked up", `\begin{` + strings.Repeat("a", 65) + `}%`, []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, strings.Repeat("a", 65), 1, 8}, {eg, "}", 1, 73}, {com, "%", 1, 74},
		}},
	})
}

// TestLex_VerbatimEnvironments covers the environment half of LW-114 item 4.
func TestLex_VerbatimEnvironments(t *testing.T) {
	t.Parallel()
	for _, env := range []string{"verbatim", "verbatim*", "comment", "Verbatim"} {
		t.Run(env, func(t *testing.T) {
			t.Parallel()
			body := "{tex}%\\x{"
			src := `\begin{` + env + `}` + body + `\end{` + env + `}`
			n := len(env)
			end := 9 + n + len(body)
			want := []tk{
				{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, env, 1, 8}, {eg, "}", 1, 8 + n},
				{txt, body, 1, 9 + n},
				{cmd, `\end`, 1, end}, {bg, "{", 1, end + 4}, {txt, env, 1, end + 5}, {eg, "}", 1, end + 5 + n},
			}
			got := preflight.Lex(src)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Lex(%q)\n got: %v\nwant: %v", src, got, want)
			}
			checkInvariants(t, src, got)
		})
	}
}

// TestLex_InlineFormsAreOrdinary pins the coordinator's narrowing of
// LW-114 item 4: `\lstinline`, `\Verb` and `\mintinline` are ordinary
// commands, so nothing TeX may run in their arguments is hidden (review
// findings F6 to F8 on PR #13).
func TestLex_InlineFormsAreOrdinary(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		src  string
		want []string // Command values, in order
	}{
		{"F6: lstinline braces end at the first }", `\lstinline{\pa{\pb}\pc}\pd}`, []string{`\lstinline`, `\pa`, `\pb`, `\pc`, `\pd`}},
		{"F7: spaces after lstinline options", "\\lstinline[] \t|\\pa|", []string{`\lstinline`, `\pa`}},
		{"F7: spaces after mintinline language", "\\mintinline{tex} \t|\\write18{x}|", []string{`\mintinline`, `\write`}},
		{"F8: lstinline options are executed", `\lstinline[escapeinside=\write18{x}]|y|`, []string{`\lstinline`, `\write`}},
		{"F8: mintinline language is executed", `\mintinline{\immediate\write18{x}}|y|`, []string{`\mintinline`, `\immediate`, `\write`}},
		{"Verb with delimiter", `\Verb|\pa|`, []string{`\Verb`, `\pa`}},
		{"Verb star with options", `\Verb*[x]!\pa!`, []string{`\Verb`, `\pa`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			toks := preflight.Lex(tt.src)
			checkInvariants(t, tt.src, toks)
			var got []string
			for _, tok := range toks {
				if tok.Kind == cmd {
					got = append(got, tok.Value)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("commands of %q\n got: %q\nwant: %q", tt.src, got, tt.want)
			}
		})
	}
}

// TestLex_EnvironmentArguments covers the arguments of verbatim
// environments: TeX executes them, so they are ordinary tokens, and the
// body is verbatim only when no option or global setting lets TeX run it.
func TestLex_EnvironmentArguments(t *testing.T) {
	t.Parallel()
	head := func(env string) []tk {
		return []tk{{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, env, 1, 8}, {eg, "}", 1, 8 + len(env)}}
	}
	cat := func(parts ...[]tk) []tk {
		var out []tk
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	runLexCases(t, []struct {
		name string
		src  string
		want []tk
	}{
		{"lstlisting options are tokens", "\\begin{lstlisting}[language=TeX,frame=\\pa]\n\\x{\n\\end{lstlisting}", cat(head("lstlisting"), []tk{
			{txt, "[language=TeX,frame=", 1, 19}, {cmd, `\pa`, 1, 39}, {txt, "]", 1, 42}, {txt, "\n\\x{\n", 1, 43},
			{cmd, `\end`, 3, 1}, {bg, "{", 3, 5}, {txt, "lstlisting", 3, 6}, {eg, "}", 3, 16},
		})},
		{"rest of the lstlisting line is TeX", "\\begin{lstlisting}[language=TeX] \\pa\n\\pb\n\\end{lstlisting}", cat(head("lstlisting"), []tk{
			{txt, "[language=TeX]", 1, 19}, {txt, " ", 1, 33}, {cmd, `\pa`, 1, 34}, {txt, "\n\\pb\n", 1, 37},
			{cmd, `\end`, 3, 1}, {bg, "{", 3, 5}, {txt, "lstlisting", 3, 6}, {eg, "}", 3, 16},
		})},
		{"a comment ending the lstlisting line pulls in the next line", "\\begin{lstlisting}%\\pa\n\\pb\n\\x\n\\end{lstlisting}", cat(head("lstlisting"), []tk{
			{com, `%\pa`, 1, 19}, {txt, "\n", 1, 23}, {cmd, `\pb`, 2, 1}, {txt, "\n\\x\n", 2, 4},
			{cmd, `\end`, 4, 1}, {bg, "{", 4, 5}, {txt, "lstlisting", 4, 6}, {eg, "}", 4, 16},
		})},
		{"comment lines chain", "\\begin{lstlisting}%\n%\\pa\n\\pb\n\\end{lstlisting}", cat(head("lstlisting"), []tk{
			{com, "%", 1, 19}, {txt, "\n", 1, 20}, {com, `%\pa`, 2, 1}, {txt, "\n", 2, 5}, {cmd, `\pb`, 3, 1}, {txt, "\n", 3, 4},
			{cmd, `\end`, 4, 1}, {bg, "{", 4, 5}, {txt, "lstlisting", 4, 6}, {eg, "}", 4, 16},
		})},
		{"rest of the minted line is verbatim", "\\begin{minted}{tex} \\pa\n\\end{minted}", cat(head("minted"), []tk{
			{bg, "{", 1, 15}, {txt, "tex", 1, 16}, {eg, "}", 1, 19}, {txt, " \\pa\n", 1, 20},
			{cmd, `\end`, 2, 1}, {bg, "{", 2, 5}, {txt, "minted", 2, 6}, {eg, "}", 2, 12},
		})},
		{"lstlisting escapeinside makes the body ordinary", `\begin{lstlisting}[escapeinside=||]|\write18{x}|\end{lstlisting}`, cat(head("lstlisting"), []tk{
			{txt, "[escapeinside=||]", 1, 19}, {txt, "|", 1, 36}, {cmd, `\write`, 1, 37}, {txt, "18", 1, 43}, {bg, "{", 1, 45}, {txt, "x", 1, 46},
			{eg, "}", 1, 47}, {txt, "|", 1, 48},
			{cmd, `\end`, 1, 49}, {bg, "{", 1, 53}, {txt, "lstlisting", 1, 54}, {eg, "}", 1, 64},
		})},
		{"minted language is executed", `\begin{minted}{\immediate\write18{ls}}\x\end{minted}`, cat(head("minted"), []tk{
			{bg, "{", 1, 15}, {cmd, `\immediate`, 1, 16}, {cmd, `\write`, 1, 26}, {txt, "18", 1, 32}, {bg, "{", 1, 34},
			{txt, "ls", 1, 35}, {eg, "}", 1, 37}, {eg, "}", 1, 38}, {txt, `\x`, 1, 39},
			{cmd, `\end`, 1, 41}, {bg, "{", 1, 45}, {txt, "minted", 1, 46}, {eg, "}", 1, 52},
		})},
		{"minted options and language", "\\begin{minted}[linenos]\n{tex}%\\x\n\\end{minted}", cat(head("minted"), []tk{
			{txt, "[linenos]\n", 1, 15}, {bg, "{", 2, 1}, {txt, "tex", 2, 2}, {eg, "}", 2, 5}, {txt, "%\\x\n", 2, 6},
			{cmd, `\end`, 3, 1}, {bg, "{", 3, 5}, {txt, "minted", 3, 6}, {eg, "}", 3, 12},
		})},
		{"minted without language is not verbatim", `\begin{minted}\x{`, cat(head("minted"), []tk{{cmd, `\x`, 1, 15}, {bg, "{", 1, 17}})},
		{"options over several lines", "\\begin{lstlisting}[\n  caption={\\write18{x}}]\n\\y\n\\end{lstlisting}", cat(head("lstlisting"), []tk{
			{txt, "[\n  caption=", 1, 19}, {bg, "{", 2, 11}, {cmd, `\write`, 2, 12}, {txt, "18", 2, 18}, {bg, "{", 2, 20},
			{txt, "x", 2, 21}, {eg, "}", 2, 22}, {eg, "}", 2, 23}, {txt, "]", 2, 24}, {txt, "\n\\y\n", 2, 25},
			{cmd, `\end`, 4, 1}, {bg, "{", 4, 5}, {txt, "lstlisting", 4, 6}, {eg, "}", 4, 16},
		})},
		{"options on the next line", "\\begin{lstlisting}\n[\\write18]\n\\x\\end{lstlisting}", cat(head("lstlisting"), []tk{
			{txt, "\n[", 1, 19}, {cmd, `\write`, 2, 2}, {txt, "18]", 2, 8}, {txt, "\n\\x", 2, 11},
			{cmd, `\end`, 3, 3}, {bg, "{", 3, 7}, {txt, "lstlisting", 3, 8}, {eg, "}", 3, 18},
		})},
		{"options cut by a blank line are not verbatim", "\\begin{lstlisting}[a\n\n\\x{", cat(head("lstlisting"), []tk{
			{txt, "[a\n", 1, 19}, {txt, "\n", 2, 1}, {cmd, `\x`, 3, 1}, {bg, "{", 3, 3},
		})},
		{"escaped brackets and braces in options", `\begin{Verbatim}[commandchars=\\\{\}]\x\end{Verbatim}`, cat(head("Verbatim"), []tk{
			{txt, "[commandchars=", 1, 17}, {cmd, `\\`, 1, 31}, {cmd, `\{`, 1, 33}, {cmd, `\}`, 1, 35}, {txt, "]", 1, 37},
			{cmd, `\x`, 1, 38},
			{cmd, `\end`, 1, 40}, {bg, "{", 1, 44}, {txt, "Verbatim", 1, 45}, {eg, "}", 1, 53},
		})},
		{"encoded escape key", `\begin{lstlisting}[^^65scapechar=!]!\x!\end{lstlisting}`, cat(head("lstlisting"), []tk{
			{txt, "[^^65scapechar=!]", 1, 19}, {txt, "!", 1, 36}, {cmd, `\x`, 1, 37}, {txt, "!", 1, 39},
			{cmd, `\end`, 1, 40}, {bg, "{", 1, 44}, {txt, "lstlisting", 1, 45}, {eg, "}", 1, 55},
		})},
		{"lstset earlier makes later bodies ordinary", `\lstset{x}\begin{lstlisting}\y\end{lstlisting}`, []tk{
			{cmd, `\lstset`, 1, 1}, {bg, "{", 1, 8}, {txt, "x", 1, 9}, {eg, "}", 1, 10},
			{cmd, `\begin`, 1, 11}, {bg, "{", 1, 17}, {txt, "lstlisting", 1, 18}, {eg, "}", 1, 28}, {cmd, `\y`, 1, 29},
			{cmd, `\end`, 1, 31}, {bg, "{", 1, 35}, {txt, "lstlisting", 1, 36}, {eg, "}", 1, 46},
		}},
		{"lstset does not affect verbatim", `\lstset{}\begin{verbatim}\y\end{verbatim}`, []tk{
			{cmd, `\lstset`, 1, 1}, {bg, "{", 1, 8}, {eg, "}", 1, 9},
			{cmd, `\begin`, 1, 10}, {bg, "{", 1, 16}, {txt, "verbatim", 1, 17}, {eg, "}", 1, 25}, {txt, `\y`, 1, 26},
			{cmd, `\end`, 1, 28}, {bg, "{", 1, 32}, {txt, "verbatim", 1, 33}, {eg, "}", 1, 41},
		}},
		{"nested verbatim env in options stays inside them", "\\begin{lstlisting}[\\begin{lstlisting}]\n\\x\\end{lstlisting}", cat(head("lstlisting"), []tk{
			{txt, "[", 1, 19}, {cmd, `\begin`, 1, 20}, {bg, "{", 1, 26}, {txt, "lstlisting", 1, 27}, {eg, "}", 1, 37},
			{txt, "]", 1, 38}, {txt, "\n\\x", 1, 39},
			{cmd, `\end`, 2, 3}, {bg, "{", 2, 7}, {txt, "lstlisting", 2, 8}, {eg, "}", 2, 18},
		})},
	})
}

// TestLex_VerbatimOnlyOutsideGroups: inside a `{...}` group, which may be
// a macro argument (\textbf{...}), TeX has already tokenized the text, so
// \verb and verbatim environments do not hide anything there.
func TestLex_VerbatimOnlyOutsideGroups(t *testing.T) {
	t.Parallel()
	runLexCases(t, []struct {
		name string
		src  string
		want []tk
	}{
		{"verb in a macro argument", `\textbf{\verb|\pa|}`, []tk{
			{cmd, `\textbf`, 1, 1}, {bg, "{", 1, 8}, {cmd, `\verb`, 1, 9}, {txt, "|", 1, 14}, {cmd, `\pa`, 1, 15},
			{txt, "|", 1, 18}, {eg, "}", 1, 19},
		}},
		// LW-117: pdflatex and lualatex run \pa in each (TestLex_TeXProof).
		{"verb star in mbox", `\mbox{\verb*|\pa|}`, []tk{
			{cmd, `\mbox`, 1, 1}, {bg, "{", 1, 6}, {cmd, `\verb`, 1, 7}, {txt, "*|", 1, 12}, {cmd, `\pa`, 1, 14},
			{txt, "|", 1, 17}, {eg, "}", 1, 18},
		}},
		{"verb in footnote", `\footnote{\verb|\pa|}`, []tk{
			{cmd, `\footnote`, 1, 1}, {bg, "{", 1, 10}, {cmd, `\verb`, 1, 11}, {txt, "|", 1, 16}, {cmd, `\pa`, 1, 17},
			{txt, "|", 1, 20}, {eg, "}", 1, 21},
		}},
		{"verb in nested arguments", `\textbf{\mbox{}\verb|\pa|}`, []tk{
			{cmd, `\textbf`, 1, 1}, {bg, "{", 1, 8}, {cmd, `\mbox`, 1, 9}, {bg, "{", 1, 14}, {eg, "}", 1, 15},
			{cmd, `\verb`, 1, 16}, {txt, "|", 1, 21}, {cmd, `\pa`, 1, 22}, {txt, "|", 1, 25}, {eg, "}", 1, 26},
		}},
		{"verbatim environment in a group", `{\begin{verbatim}\pa\end{verbatim}}`, []tk{
			{bg, "{", 1, 1}, {cmd, `\begin`, 1, 2}, {bg, "{", 1, 8}, {txt, "verbatim", 1, 9}, {eg, "}", 1, 17},
			{cmd, `\pa`, 1, 18}, {cmd, `\end`, 1, 21}, {bg, "{", 1, 25}, {txt, "verbatim", 1, 26}, {eg, "}", 1, 34},
			{eg, "}", 1, 35},
		}},
		{"verb after the group closes", `{}\verb|\pa|`, []tk{{bg, "{", 1, 1}, {eg, "}", 1, 2}, {txt, `\verb|\pa|`, 1, 3}}},
		{"a stray close brace does not go below zero", `}\verb|\pa|`, []tk{{eg, "}", 1, 1}, {txt, `\verb|\pa|`, 1, 2}}},
		{"encoded braces count", `^^7b\verb|\pa|^^7d`, []tk{
			{bg, "^^7b", 1, 1}, {cmd, `\verb`, 1, 5}, {txt, "|", 1, 10}, {cmd, `\pa`, 1, 11}, {txt, "|", 1, 14}, {eg, "^^7d", 1, 15},
		}},
		{"verb in lstlisting options", "\\begin{lstlisting}[title=\\verb|\\pa|]\n\\end{lstlisting}", []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "lstlisting", 1, 8}, {eg, "}", 1, 18},
			{txt, "[title=", 1, 19}, {cmd, `\verb`, 1, 26}, {txt, "|", 1, 31}, {cmd, `\pa`, 1, 32}, {txt, "|]", 1, 35},
			{txt, "\n", 1, 37}, {cmd, `\end`, 2, 1}, {bg, "{", 2, 5}, {txt, "lstlisting", 2, 6}, {eg, "}", 2, 16},
		}},
	})
}

// optionalRuns are optional arguments in which pdflatex and lualatex run \pa
// (TestLex_TeXProof).
var optionalRuns = []struct{ name, src string }{
	{"item", `\begin{itemize}\item[\verb|\pa|]x\end{itemize}`},
	{"space and star", "\\begin{itemize}\\item %c\n [\\verb*|\\pa|]x\\end{itemize}"},
	{"parbox", `\parbox[\verb|\pa|]{5cm}{x}`},
	{"percent sign in an inline form", "\\twocolumn[\\Verb|%| ] x\n \\verb|]\\pa |"},
	{"twocolumn", `\twocolumn[\verb|\pa|]`},
	{"twocolumn with a blank line", "\\twocolumn[x\n\n\\verb|x|\n\n\\verb|\\pa|]"},
	{"begin", `\begin{thm}[\verb|\pa|]x\end{thm}`},
	{"second form", `\begin{itemize}\item[\verb|x| \verb|\pa|]x\end{itemize}`},
	{"encoded bracket", `\begin{itemize}\item[\verb|\pa|^^5dx\end{itemize}`},
	// The plain reading: the command takes no optional argument.
	{"plain text with a percent sign", `\LaTeX[\verb|%|] \pa`},
	{"plain text with a form across the bracket", `\LaTeX[\verb|]%| \pa`},
	{"plain text with an environment", "\\LaTeX[\\begin{verbatim}]%\\end{verbatim} \\pa"},
	{"plain text with a bracket on the next line", "\\LaTeX[\\verb|%| \\pa\n]"},
	{"plain text with makeatletter", `\LaTeX[\verb|\makeatletter|]\pa@`},
	{"plain text with a brace", `\LaTeX[\verb|{|] \pa`},
}

// TestLex_OptionalArguments covers LW-322: TeX runs a verbatim form in `[...]`.
func TestLex_OptionalArguments(t *testing.T) {
	t.Parallel()
	for _, tt := range optionalRuns {
		toks := preflight.Lex(tt.src)
		checkInvariants(t, tt.src, toks)
		if !commandSet(toks)[`\pa`] {
			t.Errorf("%s: Lex hides \\pa in %q: %v", tt.name, tt.src, toks)
		}
	}
	// No form is verbatim in these arguments either; the first is an error in TeX.
	for _, src := range []string{`\item[\begin{verbatim}\pa\end{verbatim}]`, `\x[a][\verb|\pa|]`, `\x[\verb|x|][\verb|\pa|]`, `\x*[\verb|\pa|]`, `\\[\verb|\pa|]`} {
		if !commandSet(preflight.Lex(src))[`\pa`] {
			t.Errorf("Lex hides \\pa in %q", src)
		}
	}
	// Here \verb|\pa| is verbatim, and TeX does not run it.
	for _, src := range []string{
		`[\verb|\pa|]`, `a [\verb|\pa|]`, `\textbf{a}[\verb|\pa|]`, `\% [\verb|\pa|]`, `\verb|x|[\verb|\pa|]`,
		`\LaTeX[\verb|\pa|`, "\\LaTeX[x\n\n\\verb|\\pa|]", "\\LaTeX\n\n[\\verb|\\pa|]", "\\LaTeX[\\verb|x|\n\n\\verb|\\pa|]",
		`\item[a]\verb|\pa|`, `\item[a] x [\verb|\pa|]`, `\item[\verb|x|]\verb|\pa|`, `\item[\verb|x|{}]{}\verb|\pa|`,
		`\item[a}\verb|\pa|]`, `\LaTeX[\verb|]{| x]\verb|\pa|`,
	} {
		toks := preflight.Lex(src)
		checkInvariants(t, src, toks)
		if commandSet(toks)[`\pa`] {
			t.Errorf("Lex shows \\pa in %q: %v", src, toks)
		}
	}
}

// percentRuns are inline verbatim forms with a percent sign before a \pa that
// pdflatex and lualatex run (TestLex_TeXProof).
var percentRuns = []struct{ name, src string }{
	{"lstinline", `\lstinline|%| \pa`},
	{"lstinline options", `\lstinline[] |%| \pa`},
	{"lstinline braces", `\lstinline{a%} \pa`},
	{"Verb star", `\Verb*|%| \pa`},
	{"mintinline", `\mintinline{tex}|%| \pa`},
	{"url", `\url{50%} \pa`},
	{"url with braces", `\url{{%}%} \pa`},
	{"path", `\path|%| \pa`},
	{"verb in a group", `{\small \verb|50%|} \pa`},
	{"verb in a second group", `{a} {{b} \verb|50%|} \pa`},
	{"group after a command", `\noindent {\small \verb|50%|} \pa`},
	{"group after an argument", `\textbf{a}{\url{50%}} \pa`},
	{"after a form across a bracket", `\LaTeX[\verb|]\emph{| x] \url{50%} \pa`},
	{"form after a form", `\url{a}\lstinline|%| \pa`},
	{"verbatim in a comment before the argument", "\\lstinline % \\begin{verbatim}\n|x%| \\pa"},
	{"comments before each argument", "\\lstinline % {\n  % {\n[] % {\n|x%| \\pa"},
	{"comment before the language", "\\mintinline % \\begin{verbatim}\n{tex}|x%| \\pa"},
	{"comment in the options", "\\lstinline[% ] {\n] |x%| \\pa"},
	{"comment in the options, no space", "\\lstinline[%\n]|x%| \\pa"},
	{"percent sign as the delimiter", `\Verb% \begin{verbatim} % \pa`},
	{"verbatim as the text of a form", `\lstinline|\begin{verbatim}| \pa`},
	{"verb as the text of a form", `\Verb+\verb|+ \pa |`},
	{"text color", `\textcolor{red}{a} {\url{50%}} \pa`},
	{"form on the next line", "\\url\n{50%} \\pa"},
}

// TestLex_PercentInInlineForms covers LW-349.
func TestLex_PercentInInlineForms(t *testing.T) {
	t.Parallel()
	for _, tt := range percentRuns {
		toks := preflight.Lex(tt.src)
		checkInvariants(t, tt.src, toks)
		if !commandSet(toks)[`\pa`] {
			t.Errorf("%s: Lex hides \\pa in %q: %v", tt.name, tt.src, toks)
		}
	}
	// A real comment: after the form, or in an argument, where TeX drops it before the form starts.
	for _, src := range []string{
		"\\lstinline % \\pa\n|x|", "\\lstinline[] % \\pa\n|x|", "\\lstinline[% \\pa\n]|x|", "\\lstinline[%\n]|x| % \\pa", "\\lstinline[{%]}\n}] % \\pa\n|x|", "\\mintinline % \\pa\n{c}|x|", "\\lstinline %\n|x| % \\pa",
		`\thanks{\url{50%} \pa`, `\textcolor{red}{\url{50%} \pa`, "\\begin{lstlisting}\\textbf{\nx\n\\end{lstlisting}\\url{50%} \\pa",
		`\lstinline|%| % \pa`, `\url{a%b} % \pa`, `\verb|%| % \pa`, `\mintinline{tex}|%| % \pa`, `\lstinline[a]|%|% \pa`,
		`\textbf{\verb|%| \pa`, `\footnote{\url{50%} \pa`, `\section*{\url{50%} \pa`,
		`\emph {\url{50%} \pa`, "\\footnote%c\n{\\url{50%} \\pa", `\textbf{{\verb|%| \pa`, "\\url{50%\n} % \\pa", `\LaTeX % \pa`, `\item[\url{a}] % \pa`, "\\item[\\url{a} % \\pa\n]", `\Verb*|a| % \pa`, `\section{a*}\emph{\url{50%} \pa`,
	} {
		toks := preflight.Lex(src)
		checkInvariants(t, src, toks)
		if commandSet(toks)[`\pa`] {
			t.Errorf("Lex shows \\pa in %q: %v", src, toks)
		}
	}
}

// TestLex_CaretNotation covers LW-114 item 5.
func TestLex_CaretNotation(t *testing.T) {
	t.Parallel()
	runLexCases(t, []struct {
		name string
		src  string
		want []tk
	}{
		{"hex pair inside a control word", `\^^77rite18`, []tk{{cmd, `\write`, 1, 1}, {txt, "18", 1, 10}}},
		{"encoded backslash", `^^5cwrite18`, []tk{{cmd, `\write`, 1, 1}, {txt, "18", 1, 10}}},
		{"letter in the middle of a name", `\wr^^69te`, []tk{{cmd, `\write`, 1, 1}}},
		{"four hex digits", `\^^^^0077rite`, []tk{{cmd, `\write`, 1, 1}}},
		{"single character form", `\^^7rite`, []tk{{cmd, `\write`, 1, 1}}},
		{"decoded caret starts another sequence", `\^^5e^77rite`, []tk{{cmd, `\write`, 1, 1}}},
		{"encoded braces", `^^7ba^^7d`, []tk{{bg, "^^7b", 1, 1}, {txt, "a", 1, 5}, {eg, "^^7d", 1, 6}}},
		{"encoded comment", "^^25{\n}", []tk{{com, "^^25{", 1, 1}, {txt, "\n", 1, 6}, {eg, "}", 2, 1}}},
		{"encoded escaped percent", `\^^25 x`, []tk{{cmd, `\%`, 1, 1}, {txt, " x", 1, 6}}},
		{"encoded lone backslash", `^^5c`, []tk{{cmd, `\`, 1, 1}}},
		{"encoded verb", `\^^76erb|}|`, []tk{{txt, `\^^76erb|}|`, 1, 1}}},
		{"encoded begin of a verbatim env", `\begin^^7bverbatim^^7d}\end{verbatim}`, []tk{
			{cmd, `\begin`, 1, 1}, {bg, "^^7b", 1, 7}, {txt, "verbatim", 1, 11}, {eg, "^^7d", 1, 19},
			{txt, "}", 1, 23},
			{cmd, `\end`, 1, 24}, {bg, "{", 1, 28}, {txt, "verbatim", 1, 29}, {eg, "}", 1, 37},
		}},
		{"uppercase hex is the single character form", `^^7B`, []tk{{txt, "^^7B", 1, 1}}},
		{"control character in text", `a^^Ab`, []tk{{txt, "a^^Ab", 1, 1}}},
		{"carets before a line break", "^^\n}", []tk{{txt, "^^\n", 1, 1}, {eg, "}", 2, 1}}},
		// LW-119: TeX reads ^^ at the end of a line as M, and the name ends with the line.
		{"line end in a name", "\\p^^\nrite\\x", []tk{{cmd, `\pM`, 1, 1}, {txt, "\nrite", 1, 5}, {cmd, `\x`, 2, 5}}},
		{"line end after spaces", "\\p^^  \r\n\\x", []tk{{cmd, `\pM`, 1, 1}, {txt, "  \r\n", 1, 5}, {cmd, `\x`, 2, 1}}},
		{"lone CR as the line end", "\\p^^\r\\x", []tk{{cmd, `\pM`, 1, 1}, {txt, "\r", 1, 5}, {cmd, `\x`, 2, 1}}},
		{"line end after a backslash", "\\^^\n}", []tk{{cmd, `\M`, 1, 1}, {txt, "\n", 1, 4}, {eg, "}", 2, 1}}},
		{"end of the source in a name", `\p^^`, []tk{{cmd, `\pM`, 1, 1}}},
		{"space at the end of the source", `\p^^ `, []tk{{cmd, `\p`, 1, 1}, {txt, "^^ ", 1, 3}}},
		{"no form with seven carets", `\p^^^^^^^0000065`, []tk{{cmd, `\p`, 1, 1}, {txt, "^^^^^^^0000065", 1, 3}}},
		{"space inside a line", `\p^^ x`, []tk{{cmd, `\p`, 1, 1}, {txt, "^^ x", 1, 3}}},
		{"tab before the line end", "\\p^^\t\n", []tk{{cmd, `\pI`, 1, 1}, {txt, "\n", 1, 6}}},
		{"empty line after the line end", "\\p^^\n\n}", []tk{{cmd, `\pM`, 1, 1}, {txt, "\n\n", 1, 5}, {eg, "}", 3, 1}}},
		{"six hex digits", `\writ^^^^^^000065x`, []tk{{cmd, `\writex`, 1, 1}}},
		{"six hex digits beyond the BMP", `\p^^^^^^01f600`, []tk{{cmd, `\p`, 1, 1}, {txt, "^^^^^^01f600", 1, 3}}},
		{"three hex digits, as in XeTeX", `\writ^^^065{`, []tk{{cmd, `\write`, 1, 1}, {bg, "{", 1, 12}}},
		{"five hex digits, as in XeTeX", `\writ^^^^^00065{`, []tk{{cmd, `\write`, 1, 1}, {bg, "{", 1, 16}}},
		{"decoded caret starts six carets", `\p^^5e^^^^^000065`, []tk{{cmd, `\pe`, 1, 1}}},
		{"too few hex digits", `\p^^^^006g`, []tk{{cmd, `\p`, 1, 1}, {txt, "^^^^006g", 1, 3}}},
		{"encoded backslash with six digits", `^^^^^^00005cwrite`, []tk{{cmd, `\write`, 1, 1}}},
		{"lone carets", `^^`, []tk{{txt, "^^", 1, 1}}},
		{"verb body is not decoded", `\verb|^^7d|`, []tk{{txt, `\verb|^^7d|`, 1, 1}}},
		{"verbatim body is not decoded", `\begin{verbatim}^^7d\end{verbatim}`, []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "verbatim", 1, 8}, {eg, "}", 1, 16},
			{txt, "^^7d", 1, 17},
			{cmd, `\end`, 1, 21}, {bg, "{", 1, 25}, {txt, "verbatim", 1, 26}, {eg, "}", 1, 34},
		}},
	})
}

// TestLex_MakeAtLetter covers LW-114 item 6.
func TestLex_MakeAtLetter(t *testing.T) {
	t.Parallel()
	runLexCases(t, []struct {
		name string
		src  string
		want []tk
	}{
		{"at is a letter only between the switches", `\makeatletter\@foo\makeatother\@foo`, []tk{
			{cmd, `\makeatletter`, 1, 1}, {cmd, `\@foo`, 1, 14}, {cmd, `\makeatother`, 1, 19},
			{cmd, `\@`, 1, 31}, {txt, "foo", 1, 33},
		}},
		{"at in the middle of a name", "\\makeatletter\n\\in@false", []tk{
			{cmd, `\makeatletter`, 1, 1}, {txt, "\n", 1, 14}, {cmd, `\in@false`, 2, 1},
		}},
		{"verb followed by at is another command", `\makeatletter\verb@x@`, []tk{
			{cmd, `\makeatletter`, 1, 1}, {cmd, `\verb@x@`, 1, 14},
		}},
		{"switch inside a comment does nothing", "%\\makeatletter\n\\@x", []tk{
			{com, `%\makeatletter`, 1, 1}, {txt, "\n", 1, 15}, {cmd, `\@`, 2, 1}, {txt, "x", 2, 3},
		}},
	})
}

// TestLex_ColumnsAreUTF16 covers LW-114 item 7 (D-19).
func TestLex_ColumnsAreUTF16(t *testing.T) {
	t.Parallel()
	runLexCases(t, []struct {
		name string
		src  string
		want []tk
	}{
		{"emoji counts two", "😀{", []tk{{txt, "😀", 1, 1}, {bg, "{", 1, 3}}},
		{"non-BMP symbol between letters", "a𝄞b\\x", []tk{{txt, "a𝄞b", 1, 1}, {cmd, `\x`, 1, 5}}},
		{"emoji before a comment and on the next line", "😀% c\n😀\\y", []tk{
			{txt, "😀", 1, 1}, {com, "% c", 1, 3}, {txt, "\n😀", 1, 6}, {cmd, `\y`, 2, 3},
		}},
		{"emoji inside verb", "\\verb|😀|{", []tk{{txt, "\\verb|😀|", 1, 1}, {bg, "{", 1, 10}}},
		{"BMP characters count one", "é€{", []tk{{txt, "é€", 1, 1}, {bg, "{", 1, 3}}},
	})
}

// checkRawHidesNothing asserts the LexRaw guarantee (D-20): there is no
// Comment token, no Text token holds a character that TeX would read as an
// escape or a brace, and a `%` is a Text token of its own, so every control
// sequence in src is a Command.
func checkRawHidesNothing(t *testing.T, src string, toks []preflight.Token) {
	t.Helper()
	isLetter := func(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }
	for i, tok := range toks {
		if i > 0 && tok.Kind == preflight.Text {
			prev := toks[i-1].Value
			if v := decodeCarets(tok.Value); toks[i-1].Kind == preflight.Command && len(prev) > 1 && isLetter(prev[1]) && isLetter(v[0]) {
				t.Fatalf("LexRaw(%q): control word %q is followed by Text %+v that starts with a letter", src, prev, tok)
			}
		}
		switch tok.Kind {
		case preflight.Comment:
			t.Fatalf("LexRaw(%q): token %d %+v is a Comment", src, i, tok)
		case preflight.Text:
			v := decodeCarets(tok.Value)
			if strings.ContainsAny(v, `\{}`) || (strings.Contains(v, "%") && v != "%") {
				t.Fatalf("LexRaw(%q): Text token %d %+v hides a special character", src, i, tok)
			}
		}
	}
}

// commandSet returns the Values of the Command tokens of toks.
func commandSet(toks []preflight.Token) map[string]bool {
	set := map[string]bool{}
	for _, tok := range toks {
		if tok.Kind == preflight.Command {
			set[tok.Value] = true
		}
	}
	return set
}

// TestLexRaw_ReportsCommandsLexHides holds the review 4 repros (F9-F12 and
// the two out-of-scope forms) in which pdflatex and lualatex run \pa, even
// with -no-shell-escape -halt-on-error, but Lex puts \pa inside a verbatim
// Text, and the review 5 repros (F13, F14). LexRaw must report \pa (and
// \write where TeX runs it), D-20.
func TestLexRaw_ReportsCommandsLexHides(t *testing.T) {
	t.Parallel()
	const (
		pkgComment = `\usepackage{comment}`
		w18        = `\immediate\write18{echo HIDDEN}`
	)
	tests := []struct {
		name, src string
		want      []string
	}{
		{"F9 Verbatim options after a comment", "\\begin{Verbatim}%\n[formatcom=" + w18 + "]\nx\n\\end{Verbatim}", []string{`\write`}},
		{"F9 Verbatim commandchars after a comment", "\\begin{Verbatim}%\n[commandchars=\\\\\\{\\}]\n\\pa\n\\end{Verbatim}", nil},
		{"F9 Verbatim formatcom after a comment", "\\begin{Verbatim}%\n[formatcom=\\pa]\nx\n\\end{Verbatim}", nil},
		{"F9 lstlisting escapeinside after a comment", "\\begin{lstlisting}%\n[escapeinside=||]\n|\\pa|\n\\end{lstlisting}", nil},
		{"F10 escape key split by a comment", "\\begin{lstlisting}[esc%\napeinside=||]\n|\\pa|\n\\end{lstlisting}", nil},
		{"F11 includecomment in the preamble", pkgComment + "\\includecomment{comment}\n\\begin{comment}\n\\pa\n\\end{comment}", nil},
		{"F11 includecomment in the body", pkgComment + "\n\\includecomment{comment}\n\\begin{comment}\n\\pa\n\\end{comment}", nil},
		{"F11 user comment env in the preamble", "\\newenvironment{comment}{}{}\n\\begin{comment}\n\\pa\n\\end{comment}", nil},
		{"F11 comment without the package", "\\begin{comment}\n\\pa\n\\end{comment}", nil},
		{"F11 redefined minted", "\\let\\minted\\relax\\let\\endminted\\relax\\newenvironment{minted}[1]{}{}\n\\begin{minted}{tex}\n\\pa\n\\end{minted}", nil},
		{"F12 lstset through csname", "\\csname lstset\\endcsname{escapeinside=||}\n\\begin{lstlisting}\n|\\pa|\n\\end{lstlisting}", nil},
		{"F12 DefineVerbatimEnvironment", "\\DefineVerbatimEnvironment{Verbatim}{Verbatim}{commandchars=\\\\\\{\\}}\n\\begin{Verbatim}\n\\pa\n\\end{Verbatim}", nil},
		{"F12 renewed verbatim", "\\renewenvironment{verbatim}{}{}\n\\begin{verbatim}\n\\pa\n\\end{verbatim}", nil},
		{"verb in a collected align body", `\usepackage{amsmath}\begin{align}\verb|\pa|\end{align}`, nil},
		{"verb in a delimited macro argument", `\def\xx#1\stop{#1}\xx\verb|\pa|\stop`, nil},
	}
	// Review 5: both engines run these, and the first LexRaw hid them.
	// The `%` is verbatim text to TeX (F13), or \makeatletter did not run
	// (F14). Lex may or may not hide them; only LexRaw is checked.
	rawOnly := []struct {
		name, src string
		want      []string
	}{
		{"F13 verb percent", `\verb|%|\pa`, nil},
		{"F13 verb percent write18", `\verb|%|` + w18, []string{`\write`}},
		{"F13 verb 50 percent", `\verb|50%|\pa`, nil},
		{"F13 verb star percent", `\verb*|%|\pa`, nil},
		{"F13 verb percent delimiter", `\verb%x%\pa`, nil},
		{"F13 Verb percent", `\Verb|%|\pa`, nil},
		{"F13 Verb percent delimiter", `\Verb%x%\pa`, nil},
		{"F13 lstinline percent", `\lstinline|%|\pa`, nil},
		{"F13 lstinline percent delimiter", `\lstinline%x%\pa`, nil},
		{"F13 mintinline percent", `\mintinline{tex}|%|\pa`, nil},
		{"F13 url percent", `\url{50%}\pa`, nil},
		{"F13 url percent write18", `\url{50%}` + w18, []string{`\write`}},
		{"F13 href percent", `\href{http://x/a%20b}{t}\pa`, nil},
		{"F13 path percent", `\path{50%}\pa`, nil},
		{"F13 verbatim percent then end", "\\begin{verbatim}\n100% \\end{verbatim}\\pa", nil},
		{"F13 verbatim percent then end write18", "\\begin{verbatim}\n100% \\end{verbatim}" + w18, []string{`\write`}},
		{"F13 verbatim percent on the begin line", `\begin{verbatim}%\end{verbatim}\pa`, nil},
		{"F13 verbatim star percent", "\\begin{verbatim*}\n% \\end{verbatim*}\\pa", nil},
		{"F13 comment env percent", "\\begin{comment}\n% \\end{comment}\\pa", nil},
		{"F13 Verbatim percent", "\\begin{Verbatim}\n% \\end{Verbatim}\\pa", nil},
		{"F13 lstlisting percent", "\\begin{lstlisting}\n% \\end{lstlisting}\\pa", nil},
		{"F13 minted percent", "\\begin{minted}{tex}\n% \\end{minted}\\pa", nil},
		{"F13 caret percent in verb", `\verb|^^%|\pa`, nil},
		{"F13 catcode other percent", "\\catcode`\\%=12 %\\pa", nil},
		{"F13 catcode other percent write18", "\\catcode`\\%=12 %" + w18, []string{`\write`}},
		{"F14 makeatletter in a group", `{\makeatletter}\pa@`, nil},
		{"F14 makeatletter in a definition", `\def\x{\makeatletter}\pa@`, nil},
		{"F14 makeatletter in iffalse", `\iffalse\makeatletter\fi\pa@`, nil},
		{"F14 makeatletter in verb", `\verb|\makeatletter|\pa@`, nil},
		{"F14 makeatletter in verbatim", "\\begin{verbatim}\n\\makeatletter\n\\end{verbatim}\n\\pa@", nil},
		{"F14 makeatletter in a comment env", "\\begin{comment}\n\\makeatletter\n\\end{comment}\n\\pa@", nil},
		{"F14 catcode other at", "\\makeatletter\\catcode`\\@=12 \\pa@", nil},
		{"carets in verb", `\verb|^^|\pa`, nil},
		{"F15 caret percent completes write", `\immediate\writ^^%18{echo HIDDEN}`, []string{`\write`}},
		{"F15 caret percent then space", `\immediate\writ^^% 18{echo HIDDEN}`, []string{`\write`}},
		{"F15 caret percent at the end", `\p^^%`, []string{`\pe`}},
		{"F15 caret percent then text", `\p^^% x`, []string{`\pe`}},
		{"F15 caret percent then a command", `\p^^%\pa`, []string{`\pe`, `\pa`}},
		{"F15 caret chain to percent", `\p^^5e^%`, []string{`\pe`}},
		{"F16 carets before a control symbol", `x^^\\pa y`, nil},
		{"F16 carets before a backslash write", `x^^\\write18{echo HIDDEN}text`, []string{`\write`}},
		{"F16 immediate carets write", `\immediate^^\\write18{echo HIDDEN}`, []string{`\write`}},
	}
	for _, tt := range rawOnly {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			want := tt.want
			if want == nil {
				want = []string{`\pa`}
			}
			raw := preflight.LexRaw(tt.src)
			checkInvariants(t, tt.src, raw)
			checkRawHidesNothing(t, tt.src, raw)
			got := commandSet(raw)
			for _, c := range want {
				if !got[c] {
					t.Errorf("LexRaw(%q) hides %s; Commands: %v", tt.src, c, got)
				}
			}
		})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			want := tt.want
			if want == nil {
				want = []string{`\pa`}
			}
			lexed := commandSet(preflight.Lex(tt.src))
			raw := preflight.LexRaw(tt.src)
			checkInvariants(t, tt.src, raw)
			checkRawHidesNothing(t, tt.src, raw)
			got := commandSet(raw)
			for _, c := range want {
				if lexed[c] {
					t.Errorf("Lex(%q) already reports %s; the repro no longer shows the difference", tt.src, c)
				}
				if !got[c] {
					t.Errorf("LexRaw(%q) hides %s; Commands: %v", tt.src, c, got)
				}
			}
		})
	}
}

// rawCorpus generates the base engine matrix of LW-114 reviews 1-4: each
// inline verbatim form, followed by every prefix of spaces, tabs, stars and
// line breaks, then a body of \pX probes, in plain, group, \textbf, \mbox
// and \footnote contexts and at the end of src. pdflatex and lualatex run
// at most the probes written in each input; under LexRaw none is hidden.
func rawCorpus() []string {
	var prefixes []string
	seen := map[string]bool{}
	var gen func(alpha []string, n int, p string)
	gen = func(alpha []string, n int, p string) {
		if !seen[p] {
			seen[p] = true
			prefixes = append(prefixes, p)
		}
		if n == 0 {
			return
		}
		for _, a := range alpha {
			gen(alpha, n-1, p+a)
		}
	}
	gen([]string{" ", "\t", "*"}, 4, "")
	gen([]string{" ", "\t", "*", "\n", "\r", "\r\n", "\f"}, 3, "")

	b1 := "|\\pa|*\\pb* \\pc \t\\pd\t\\pe\f\\pf\f|\\pg|\\ph\n\\pz\n"
	b2 := "{\\pa{\\pb}\\pc}\\pd}\\pe|\\pf|\\pg\n\\pz\n"
	cmds := []string{`\verb`, `\Verb`, `\lstinline`, `\mintinline`, `\Verb[]`, `\lstinline[]`, `\mintinline{tex}`, `\mintinline[]{tex}`}
	var srcs []string
	for _, c := range cmds {
		for _, p := range prefixes {
			srcs = append(srcs, c+p+b1, c+p+b2, `\pa`+c+p)
			for _, ctx := range [][2]string{{"{", "}"}, {`\textbf{`, "}"}, {`\mbox{`, "}"}, {`\footnote{`, "}"}} {
				srcs = append(srcs, ctx[0]+c+p+"|\\pa|*\\pb* \\pc \t\\pd\t\\pe|\\pf"+ctx[1]+"\\pg\n\\pz\n")
			}
		}
	}
	return srcs
}

// TestLexRaw_HidesNoProbe checks the base engine corpus without an engine:
// every \pX probe written in an input is a Command under LexRaw, which is
// at least every probe TeX runs.
func TestLexRaw_HidesNoProbe(t *testing.T) {
	t.Parallel()
	srcs := rawCorpus()
	if len(srcs) < 10_000 {
		t.Fatalf("corpus has %d inputs, want the full matrix", len(srcs))
	}
	for _, src := range srcs {
		toks := preflight.LexRaw(src)
		got := commandSet(toks)
		for i := strings.Index(src, `\p`); i >= 0; {
			probe := src[i : i+3]
			if !got[probe] {
				t.Fatalf("LexRaw(%q) hides %s; Commands: %v", src, probe, got)
			}
			next := strings.Index(src[i+3:], `\p`)
			if next < 0 {
				break
			}
			i += 3 + next
		}
		checkRawHidesNothing(t, src, toks)
	}
}

// TestLexRaw_IgnoresVerbatim pins the accepted false positives of D-20 and
// what LexRaw keeps from Lex: `^^` decoding, `\%` and columns. A `%` is a
// Text token and `@` is never a letter (review 5, F13 and F14).
func TestLexRaw_IgnoresVerbatim(t *testing.T) {
	t.Parallel()
	body := "\\begin{verbatim}\n\\write18{x}\n\\end{verbatim}"
	if got, want := preflight.Lex(body)[4], (tk{txt, "\n\\write18{x}\n", 1, 17}); got != want {
		t.Fatalf("Lex verbatim body = %v, want %v", got, want)
	}
	runCases(t, "LexRaw", preflight.LexRaw, []struct {
		name string
		src  string
		want []tk
	}{
		{"verbatim body is ordinary", body, []tk{
			{cmd, `\begin`, 1, 1}, {bg, "{", 1, 7}, {txt, "verbatim", 1, 8}, {eg, "}", 1, 16},
			{txt, "\n", 1, 17}, {cmd, `\write`, 2, 1}, {txt, "18", 2, 7}, {bg, "{", 2, 9}, {txt, "x", 2, 10}, {eg, "}", 2, 11},
			{txt, "\n", 2, 12}, {cmd, `\end`, 3, 1}, {bg, "{", 3, 5}, {txt, "verbatim", 3, 6}, {eg, "}", 3, 14},
		}},
		{"verb is an ordinary command", `\verb|\x|`, []tk{{cmd, `\verb`, 1, 1}, {txt, "|", 1, 6}, {cmd, `\x`, 1, 7}, {txt, "|", 1, 9}}},
		{"caret notation is decoded", `\verb|^^5cwrite18|`, []tk{{cmd, `\verb`, 1, 1}, {txt, "|", 1, 6}, {cmd, `\write`, 1, 7}, {txt, "18|", 1, 16}}},
		{"percent is not a comment, escaped percent is a command", "50\\% % \\write18\n😀\\x", []tk{
			{txt, "50", 1, 1}, {cmd, `\%`, 1, 3}, {txt, " ", 1, 5}, {txt, "%", 1, 6}, {txt, " ", 1, 7}, {cmd, `\write`, 1, 8},
			{txt, "18\n😀", 1, 14}, {cmd, `\x`, 2, 3},
		}},
		{"encoded percent is a token of its own", `a^^25\x`, []tk{{txt, "a", 1, 1}, {txt, "^^25", 1, 2}, {cmd, `\x`, 1, 6}}},
		{"carets decode special characters as TeX does", `^^\x^^{^^}^^%`, []tk{{txt, `^^\x^^{^^}^^%`, 1, 1}}},
		{"caret percent is the letter e", `\writ^^%18`, []tk{{cmd, `\write`, 1, 1}, {txt, "18", 1, 9}}},
		{"F16 carets swallow a backslash, as outside verbatim", `x^^\\pa`, []tk{{txt, `x^^\`, 1, 1}, {cmd, `\pa`, 1, 5}}},
		{"F16 verbatim carets are not followed", `$\verb^x^^\pa$`, []tk{{txt, "$", 1, 1}, {cmd, `\verb`, 1, 2}, {txt, `^x^^\pa$`, 1, 7}}},
		{"F17 caret braces are control symbols", `\^^{\^^}`, []tk{{cmd, `\;`, 1, 1}, {cmd, `\=`, 1, 5}}},
		{"hex carets are still decoded", `^^5cwrite^^7b`, []tk{{cmd, `\write`, 1, 1}, {bg, "^^7b", 1, 10}}},
		{"at is never a letter", `\makeatletter\@x\pa@`, []tk{
			{cmd, `\makeatletter`, 1, 1}, {cmd, `\@`, 1, 14}, {txt, "x", 1, 16}, {cmd, `\pa`, 1, 17}, {txt, "@", 1, 20},
		}},
	})
}
