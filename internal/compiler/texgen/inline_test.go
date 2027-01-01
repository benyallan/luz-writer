package texgen

import (
	"errors"
	"flag"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

var update = flag.Bool("update", false, "rewrite testdata/inline/*.golden from the current output")

// --- builders -------------------------------------------------------------

func txt(s string, marks ...ast.Mark) ast.Node {
	return ast.Node{Type: ast.NodeText, Text: s, Marks: marks}
}

func hardBreak() ast.Node { return ast.Node{Type: ast.NodeHardBreak} }

func anchorNode(id string) ast.Node {
	return ast.Node{Type: ast.NodeAnnotationAnchor, Attrs: map[string]any{"id": id}}
}

func mk(t string) ast.Mark { return ast.Mark{Type: t} }

var (
	bold   = mk(ast.MarkBold)
	italic = mk(ast.MarkItalic)
	under  = mk(ast.MarkUnderline)
	strike = mk(ast.MarkStrike)
	code   = mk(ast.MarkCode)
	sup    = mk(ast.MarkSuperscript)
	sub    = mk(ast.MarkSubscript)
)

func span(role, color, anchor any) ast.Mark {
	return ast.Mark{Type: ast.MarkSemanticSpan, Attrs: map[string]any{
		ast.AttrRole: role, ast.AttrTextColor: color, ast.AttrAnchorID: anchor,
	}}
}

func link(url string) ast.Mark {
	return ast.Mark{Type: ast.MarkExternalLink, Attrs: map[string]any{"url": url, "title": nil}}
}

func xref(anchor, mode string) ast.Mark {
	return ast.Mark{Type: ast.MarkCrossRef, Attrs: map[string]any{
		"targetNodeId": "01HZY3J9Q8W6V5T4S3R2P1N0MK", "targetAnchorId": anchor, "displayMode": mode,
	}}
}

// allMarks carries every mark of the closed schema, semanticSpan with every attr.
func allMarks() []ast.Mark {
	return []ast.Mark{
		bold, italic, under, strike, code, sup, sub,
		span("aside", "#a1b2c3", "span-1"),
		link("https://example.com/a b#frag"),
		xref("sec:intro", "selection"),
	}
}

// --- golden cases -----------------------------------------------------------

type inlineCase struct {
	name    string
	nodes   []ast.Node
	heading bool
}

func inlineCases() []inlineCase {
	return []inlineCase{
		{name: "plain", nodes: []ast.Node{txt("Hello, world.")}},
		{name: "escape", nodes: []ast.Node{txt(`50% of $x_1 & {y} #2 ~ \cmd ^`, bold)}},
		{name: "bold", nodes: []ast.Node{txt("a "), txt("bold", bold), txt(" b")}},
		{name: "italic", nodes: []ast.Node{txt("italic", italic)}},
		{name: "underline", nodes: []ast.Node{txt("under", under)}},
		{name: "strike", nodes: []ast.Node{txt("struck", strike)}},
		{name: "code", nodes: []ast.Node{txt("x := y_z", code)}},
		{name: "superscript", nodes: []ast.Node{txt("E=mc"), txt("2", sup)}},
		{name: "subscript", nodes: []ast.Node{txt("H"), txt("2", sub), txt("O")}},
		{name: "span-role", nodes: []ast.Node{txt("aside", span("aside", nil, nil))}},
		{name: "span-color", nodes: []ast.Node{txt("red", span(nil, "#ff00aa", nil))}},
		{name: "span-anchor", nodes: []ast.Node{txt("here", span(nil, nil, "mark-1"))}},
		{name: "span-all", nodes: []ast.Node{txt("all", span("aside", "#0a0b0c", "mark-2"))}},
		{name: "span-empty", nodes: []ast.Node{txt("nothing", span(nil, nil, nil))}},
		{name: "crossref-selection", nodes: []ast.Node{txt("see "), txt("the intro", xref("sec:intro", "selection"))}},
		{name: "crossref-target-title", nodes: []ast.Node{txt("see "), txt("placeholder", xref("sec:intro", "target-title"))}},
		{name: "crossref-page-number", nodes: []ast.Node{txt("page "), txt("00", xref("sec:intro", "page-number"))}},
		{name: "crossref-section-number", nodes: []ast.Node{txt("section "), txt("0", xref("sec:intro", "section-number"))}},
		{name: "crossref-page-number-inner-marks", nodes: []ast.Node{
			txt("0", bold, italic, xref("fig.1", "page-number")),
			txt("0", bold, xref("fig.1", "page-number")),
		}},
		{name: "externallink", nodes: []ast.Node{txt("Visit "), txt("the site", link(`https://example.com/p?q=1&r=50%#top`))}},
		{name: "all-marks", nodes: []ast.Node{txt("all {marks}", allMarks()...)}},
		{name: "merge-identical", nodes: []ast.Node{txt("one ", bold, italic), txt("two", italic, bold), txt(" three")}},
		{name: "merge-nested", nodes: []ast.Node{
			txt("link ", link("https://example.com")),
			txt("bold", link("https://example.com"), bold),
			txt(" end", link("https://example.com")),
			txt(" other", link("https://example.org")),
		}},
		{name: "span-anchor-split", nodes: []ast.Node{
			txt("one ", span(nil, nil, "s1")),
			txt("two", span(nil, nil, "s1"), bold),
			txt(" three", span(nil, nil, "s1")),
		}},
		{name: "hardbreak", nodes: []ast.Node{txt("line one", bold), hardBreak(), txt("line two", bold)}},
		{name: "hardbreak-bracket", nodes: []ast.Node{txt("a"), hardBreak(), txt("[b]"), hardBreak(), txt("*c")}},
		{name: "hardbreak-at-start", nodes: []ast.Node{hardBreak(), txt("after")}},
		{name: "hardbreak-after-anchor", nodes: []ast.Node{anchorNode("a0"), hardBreak(), txt("after")}},
		{name: "hardbreak-double", nodes: []ast.Node{txt("a"), hardBreak(), hardBreak(), txt("b")}},
		{name: "heading-hardbreak", heading: true, nodes: []ast.Node{txt("Part one"), hardBreak(), txt("[the beginning]")}},
		{name: "heading-hardbreak-star", heading: true, nodes: []ast.Node{txt("Part one"), hardBreak(), txt("*starred")}},
		{name: "hardbreak-after-whitespace", nodes: []ast.Node{txt("  \t"), hardBreak(), txt("after")}},
		{name: "hardbreak-after-bold-whitespace", nodes: []ast.Node{txt(" ", bold), hardBreak(), txt("after")}},
		{name: "heading-hardbreak-at-start", heading: true, nodes: []ast.Node{hardBreak(), txt("Title")}},
		{name: "annotation-anchor", nodes: []ast.Node{txt("before ", italic), anchorNode("a1"), txt("after", italic)}},
		{name: "heading-link", heading: true, nodes: []ast.Node{txt("Chapter on "), txt("the_web", link("https://example.com/x"))}},
		{name: "heading-crossref", heading: true, nodes: []ast.Node{
			txt("See "), txt("Intro", xref("sec:intro", "selection")),
			txt(" p. "), txt("0", xref("sec:intro", "page-number")),
		}},
	}
}

func render(t *testing.T, c inlineCase) (string, FeatureSet) {
	t.Helper()
	var e Emitter
	var err error
	if c.heading {
		err = e.EmitHeadingInline(c.nodes)
	} else {
		err = e.EmitInline(c.nodes)
	}
	if err != nil {
		t.Fatalf("emit: %v", err)
	}
	return e.String(), e.Features()
}

func goldenText(tex string, fs FeatureSet) string {
	names := strings.Join(fs.Sorted(), ",")
	if names == "" {
		names = "none"
	}
	return "% features: " + names + "\n" + tex + "\n"
}

func TestEmitInline_Golden(t *testing.T) {
	for _, c := range inlineCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tex, fs := render(t, c)
			got := goldenText(tex, fs)
			path := filepath.Join("testdata", "inline", c.name+".golden")
			if *update {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden (run with -update to create): %v", err)
			}
			if got != string(want) {
				t.Errorf("output differs from %s\n got: %q\nwant: %q", path, got, want)
			}
		})
	}
}

// The canonical nesting is asserted literally as well, independent of the golden files.
func TestEmitInline_AllMarksExactNesting(t *testing.T) {
	var e Emitter
	if err := e.EmitInline([]ast.Node{txt("x", allMarks()...)}); err != nil {
		t.Fatal(err)
	}
	want := `\phantomsection\label{span-1}` +
		`\href{https://example.com/a\%20b\#frag}{` +
		`\hyperref[sec:intro]{` +
		`\textcolor[HTML]{A1B2C3}{` +
		`\luzspan{aside}{` +
		`\sout{\uline{\textbf{\emph{\textsubscript{\textsuperscript{\texttt{x}}}}}}}}}}}`
	if got := e.String(); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestEmitInline_LinkURLIsTrimmed: the spaces D-17 ignores never reach the link (LW-251).
func TestEmitInline_LinkURLIsTrimmed(t *testing.T) {
	var e Emitter
	if err := e.EmitInline([]ast.Node{txt("x", link("\ufeff\u00a0 https://e.x/a b\u0085\n"))}); err != nil {
		t.Fatal(err)
	}
	if got, want := e.String(), `\href{https://e.x/a\%20b}{x}`; got != want {
		t.Errorf("got %s want %s", got, want)
	}
	if err := (&Emitter{}).EmitInline([]ast.Node{txt("x", link(" \ufeff"))}); !errors.Is(err, ErrInvalidMark) {
		t.Errorf("blank url: err = %v", err)
	}
}

func TestEmitInline_ShuffledMarkOrderNeverChangesOutput(t *testing.T) {
	rng := rand.New(rand.NewPCG(24, 2026))
	for _, c := range inlineCases() {
		want, wantFS := render(t, c)
		for i := 0; i < 50; i++ {
			shuffled := make([]ast.Node, len(c.nodes))
			for j, n := range c.nodes {
				n.Marks = append([]ast.Mark(nil), n.Marks...)
				rng.Shuffle(len(n.Marks), func(a, b int) { n.Marks[a], n.Marks[b] = n.Marks[b], n.Marks[a] })
				shuffled[j] = n
			}
			got, gotFS := render(t, inlineCase{nodes: shuffled, heading: c.heading})
			if got != want || !reflect.DeepEqual(gotFS, wantFS) {
				t.Fatalf("%s: shuffle %d changed output\n got %q %v\nwant %q %v", c.name, i, got, gotFS, want, wantFS)
			}
		}
	}
}

func TestEmitInline_FeatureSetExact(t *testing.T) {
	cases := []struct {
		name  string
		nodes []ast.Node
		want  []string
	}{
		{"none", []ast.Node{txt("plain")}, nil},
		{"bold italic code sup sub", []ast.Node{txt("x", bold, italic, code, sup, sub)}, nil},
		{"span role only", []ast.Node{txt("x", span("aside", nil, nil))}, []string{FeatureLuzMacros}},
		{"underline", []ast.Node{txt("x", under)}, []string{FeatureUlem}},
		{"strike", []ast.Node{txt("x", strike)}, []string{FeatureUlem}},
		{"textColor", []ast.Node{txt("x", span(nil, "#000000", nil))}, []string{FeatureXcolor}},
		{"span anchor", []ast.Node{txt("x", span(nil, nil, "a"))}, []string{FeatureHyperref}},
		{"externalLink", []ast.Node{txt("x", link("https://e.x"))}, []string{FeatureHyperref}},
		{"crossRef", []ast.Node{txt("x", xref("a", "section-number"))}, []string{FeatureHyperref}},
		{"all", []ast.Node{txt("x", allMarks()...)}, []string{FeatureHyperref, FeatureLuzMacros, FeatureUlem, FeatureXcolor}},
		{"hardBreak and anchor", []ast.Node{txt("x"), hardBreak(), anchorNode("n")}, nil},
		// The page reference replaces the text; underline is not shared by every run, so it is not emitted.
		{"dropped inner mark", []ast.Node{txt("1", under, xref("a", "page-number")), txt("2", xref("a", "page-number"))}, []string{FeatureHyperref}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var e Emitter
			if err := e.EmitInline(c.nodes); err != nil {
				t.Fatal(err)
			}
			got := e.Features().Sorted()
			if len(got) != len(c.want) || (len(got) > 0 && !reflect.DeepEqual(got, c.want)) {
				t.Errorf("features = %v, want %v (tex %q)", got, c.want, e.String())
			}
		})
	}
}

func TestEmitInline_AccumulatesAcrossCalls(t *testing.T) {
	var e Emitter
	if err := e.EmitInline([]ast.Node{txt("a", under)}); err != nil {
		t.Fatal(err)
	}
	if err := e.EmitInline([]ast.Node{txt("b", link("https://e.x"))}); err != nil {
		t.Fatal(err)
	}
	if got, want := e.String(), `\uline{a}\href{https://e.x}{b}`; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	if got := e.Features().Sorted(); !reflect.DeepEqual(got, []string{FeatureHyperref, FeatureUlem}) {
		t.Errorf("features = %v", got)
	}
	// Features returns a copy.
	e.Features()[FeatureXcolor] = true
	if e.Features()[FeatureXcolor] {
		t.Error("Features must return a copy")
	}
}

func TestEmitInline_Errors(t *testing.T) {
	cases := []struct {
		name     string
		nodes    []ast.Node
		sentinel error
		index    int
	}{
		{"footnote without hook", []ast.Node{txt("a"), {Type: ast.NodeFootnote, Attrs: map[string]any{"id": "x"}}}, ErrUnsupportedNode, 1},
		{"block node", []ast.Node{{Type: ast.NodeParagraph}}, ErrUnsupportedNode, 0},
		{"unknown node", []ast.Node{{Type: "mention"}}, ErrUnsupportedNode, 0},
		{"unknown mark", []ast.Node{txt("a", mk("highlight"))}, ErrInvalidMark, 0},
		{"repeated mark", []ast.Node{txt("a", bold, bold)}, ErrInvalidMark, 0},
		{"bad color", []ast.Node{txt("a", span(nil, "red", nil))}, ErrInvalidMark, 0},
		{"color with brace", []ast.Node{txt("a", span(nil, "#12345}", nil))}, ErrInvalidMark, 0},
		{"non-string role", []ast.Node{txt("a", span(3.0, nil, nil))}, ErrInvalidMark, 0},
		{"empty span anchor", []ast.Node{txt("a", span(nil, nil, ""))}, ErrInvalidMark, 0},
		{"missing url", []ast.Node{txt("a", ast.Mark{Type: ast.MarkExternalLink})}, ErrInvalidMark, 0},
		{"missing target", []ast.Node{txt("a", ast.Mark{Type: ast.MarkCrossRef, Attrs: map[string]any{"displayMode": "selection"}})}, ErrInvalidMark, 0},
		{"bad displayMode", []ast.Node{txt("a", xref("a", "footnote"))}, ErrInvalidMark, 0},
		{"missing displayMode", []ast.Node{txt("a", ast.Mark{Type: ast.MarkCrossRef, Attrs: map[string]any{"targetAnchorId": "a"}})}, ErrInvalidMark, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var e Emitter
			if err := e.EmitInline([]ast.Node{txt("kept", under)}); err != nil {
				t.Fatal(err)
			}
			err := e.EmitInline(c.nodes)
			if !errors.Is(err, c.sentinel) {
				t.Fatalf("err = %v, want %v", err, c.sentinel)
			}
			var ie *InlineError
			if !errors.As(err, &ie) || ie.Index != c.index {
				t.Fatalf("err = %#v, want *InlineError at index %d", err, c.index)
			}
			if got := e.String(); got != `\uline{kept}` {
				t.Errorf("buffer changed on error: %q", got)
			}
			if got := e.Features().Sorted(); !reflect.DeepEqual(got, []string{FeatureUlem}) {
				t.Errorf("features changed on error: %v", got)
			}
		})
	}
}

func TestEmitInline_InjectionNeverEscapesArguments(t *testing.T) {
	var e Emitter
	nodes := []ast.Node{txt(`}\input{/etc/passwd}{`, span(`x}{\write18{rm}`, nil, `a}\x`), link(`https://e.x/}\x{`), bold)}
	if err := e.EmitInline(nodes); err != nil {
		t.Fatal(err)
	}
	got := e.String()
	for _, bad := range []string{`\input`, `\write18`, `\x`} {
		if strings.Contains(got, bad+"{") || strings.Contains(got, bad+"}") {
			t.Errorf("raw %s reached the output: %s", bad, got)
		}
	}
	if strings.Count(got, "{") != strings.Count(got, "}") {
		t.Errorf("unbalanced braces: %s", got)
	}
}

func TestEmitInline_Hook(t *testing.T) {
	e := Emitter{inlineHook: func(n ast.Node) (string, FeatureSet, error) {
		switch n.Type {
		case ast.NodeFootnote:
			return `\footnote{note}`, FeatureSet{"graphicx": true}, nil
		case ast.NodeAnnotationAnchor:
			if n.Attrs["id"] == "shown" {
				return `\marginnote{m}`, nil, nil
			}
		}
		return "", nil, nil
	}}
	nodes := []ast.Node{
		txt("a", bold), {Type: ast.NodeFootnote}, txt("b", bold),
		anchorNode("hidden"), txt("c", bold),
		anchorNode("shown"), txt("d", bold),
	}
	if err := e.EmitInline(nodes); err != nil {
		t.Fatal(err)
	}
	want := `\textbf{a}\footnote{note}\textbf{bc}\marginnote{m}\textbf{d}`
	if got := e.String(); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if !e.Features()["graphicx"] {
		t.Error("hook features must be recorded")
	}

	hookErr := errors.New("footnote body invalid")
	failing := Emitter{inlineHook: func(ast.Node) (string, FeatureSet, error) { return "", nil, hookErr }}
	err := failing.EmitInline([]ast.Node{txt("a"), {Type: ast.NodeFootnote}})
	var ie *InlineError
	if !errors.Is(err, hookErr) || !errors.As(err, &ie) || ie.Index != 1 || ie.NodeType != ast.NodeFootnote {
		t.Errorf("hook error must be wrapped in *InlineError at index 1: %#v", err)
	}

	falseFS := Emitter{inlineHook: func(ast.Node) (string, FeatureSet, error) {
		return `\footnote{x}`, FeatureSet{FeatureXcolor: false, FeatureUlem: true}, nil
	}}
	if err := falseFS.EmitInline([]ast.Node{{Type: ast.NodeFootnote}}); err != nil {
		t.Fatal(err)
	}
	if fs := falseFS.Features(); len(fs) != 1 || !fs[FeatureUlem] {
		t.Errorf("only true hook features may be merged, got %v", fs)
	}

	// A margin note from an anchor is not visible text: a following break still needs \leavevmode.
	marginFirst := Emitter{inlineHook: func(ast.Node) (string, FeatureSet, error) { return `\marginnote{m}`, nil, nil }}
	if err := marginFirst.EmitInline([]ast.Node{anchorNode("m"), hardBreak(), txt("x")}); err != nil {
		t.Fatal(err)
	}
	if got, want := marginFirst.String(), `\marginnote{m}\leavevmode\\x`; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	footFirst := Emitter{inlineHook: func(ast.Node) (string, FeatureSet, error) { return `\footnote{f}`, nil, nil }}
	if err := footFirst.EmitInline([]ast.Node{{Type: ast.NodeFootnote}, hardBreak(), txt("x")}); err != nil {
		t.Fatal(err)
	}
	if got, want := footFirst.String(), `\footnote{f}\\x`; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

// A comment of the author changes nothing in the book (LW-346): a text with an anchor that emits
// nothing, at any place, gives the same as the text without it.
func TestEmitInline_SilentAnchorChangesNothing(t *testing.T) {
	span := ast.Mark{Type: ast.MarkSemanticSpan, Attrs: map[string]any{"role": "none", "anchorId": "here"}}
	for _, marks := range [][]ast.Mark{nil, {bold}, {link("https://e.x")}, {span}} {
		for _, text := range []string{"a--b", "a---b", "<<a>>", "?`a!`", ",,a", "a b", "-- x"} {
			for _, heading := range []bool{false, true} {
				emit := func(nodes ...ast.Node) string {
					t.Helper()
					var e Emitter
					installHooks(&e, EmitOptions{}, []ast.Annotation{ann("N1", "work-notes", "c", "SECRET")})
					if err := e.emit(nodes, heading); err != nil {
						t.Fatal(err)
					}
					return e.String() + "|" + PlainText(nodes)
				}
				want := emit(txt(text, marks...))
				for i := range len(text) + 1 {
					anchor := anchorNode("c")
					anchor.Marks = marks
					nodes := []ast.Node{anchor}
					if i > 0 {
						nodes = append([]ast.Node{txt(text[:i], marks...)}, nodes...)
					}
					if i < len(text) {
						nodes = append(nodes, txt(text[i:], marks...))
					}
					if got := emit(nodes...); got != want {
						t.Errorf("anchor at %d of %q (heading %v):\ngot  %s\nwant %s", i, text, heading, got, want)
					}
				}
			}
		}
	}
}

// The line has something to end, also when the text before the anchor is what can be seen.
func TestEmitInline_BreakAfterASilentAnchor(t *testing.T) {
	var e Emitter
	if err := e.EmitInline([]ast.Node{txt("a"), anchorNode("c"), txt(" "), hardBreak(), txt("b")}); err != nil {
		t.Fatal(err)
	}
	if got, want := e.String(), `a \\b`; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

// The label of a span comes with its first text, also after a note that is part of the span.
func TestEmitInline_SpanLabelAfterANote(t *testing.T) {
	span := ast.Mark{Type: ast.MarkSemanticSpan, Attrs: map[string]any{"role": "none", "anchorId": "here"}}
	e := Emitter{inlineHook: func(ast.Node) (string, FeatureSet, error) { return `\footnote{f}`, nil, nil }}
	if err := e.EmitInline([]ast.Node{{Type: ast.NodeFootnote, Marks: []ast.Mark{span}}, txt("a", span), txt("b", span, bold)}); err != nil {
		t.Fatal(err)
	}
	if got := e.String(); strings.Count(got, `\label{here}`) != 1 {
		t.Errorf("want one label: %s", got)
	}
}

func TestPlainText(t *testing.T) {
	nodes := []ast.Node{
		txt("A & B", bold), hardBreak(), txt("50%", link("https://e.x")),
		anchorNode("a"), {Type: ast.NodeFootnote, Content: []ast.Node{txt("note")}},
	}
	if got, want := PlainText(nodes), `A \& B 50\%`; got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestEmitInline_EmptyInput(t *testing.T) {
	var e Emitter
	if err := e.EmitInline(nil); err != nil {
		t.Fatal(err)
	}
	if err := e.EmitInline([]ast.Node{txt("")}); err != nil {
		t.Fatal(err)
	}
	if e.String() != "" || len(e.Features()) != 0 {
		t.Errorf("got %q %v", e.String(), e.Features())
	}
}

// Independent emitters may run in parallel goroutines (no shared state).
func TestEmitInline_ConcurrentEmitters(t *testing.T) {
	want, _ := render(t, inlineCase{nodes: []ast.Node{txt("x", allMarks()...)}})
	done := make(chan string, 32)
	for i := 0; i < 32; i++ {
		go func() {
			var e Emitter
			_ = e.EmitInline([]ast.Node{txt("x", allMarks()...)})
			done <- e.String()
		}()
	}
	for i := 0; i < 32; i++ {
		if got := <-done; got != want {
			t.Fatalf("got %q want %q", got, want)
		}
	}
}
