package texgen

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// Layers of the annotation fixture.
const (
	layerEditor   = "editor"
	layerResearch = "research"
)

func ann(id, layer, anchor, body string) ast.Annotation {
	return ast.Annotation{ID: id, Layer: layer, AnchorID: anchor, AuthorType: ast.AuthorTypeUser, AuthorID: "u1", Kind: ast.KindComment, Body: body}
}

// annotatedDoc has anchors in a chapter title, a paragraph, a footnote, a
// list item, a table cell, before a hard break and one anchor holding notes
// of both layers, plus annotations that must never be emitted (resolved,
// plugin suggestion, orphan anchor, blank body).
func annotatedDoc() ast.NodeDocument {
	d := nodeDoc(
		para(toc("chapter", true), txt("Chapter one"), anchorNode("H1")),
		para(nil, txt("Body text"), anchorNode("P1"), txt(" continues.")),
		para(nil, txt("With a note"), fnote(txt("inside"), anchorNode("F1"), txt(" the note."))),
		bullets(item(para(nil, txt("Item"), anchorNode("L1")))),
		table(row(thText("Head")), row(td(para(nil, txt("Cell"), anchorNode("T1"))))),
		para(nil, anchorNode("E1"), hardBreak(), txt("[after] a break")),
		para(nil, txt("Two layers"), anchorNode("M1"), txt(".")),
	)
	resolved := ann("N08", layerEditor, "M1", "RESOLVED-SECRET")
	resolved.Resolved = true
	suggestion := ann("N09", layerEditor, "M1", "SUGGESTION-SECRET")
	suggestion.AuthorType, suggestion.AuthorID, suggestion.Kind = ast.AuthorTypePlugin, "com.example.review", ast.KindSuggestion
	suggestion.OriginalText, suggestion.ProposedText, suggestion.Status = "Two", "Both", ast.StatusPending
	plugin := ann("N14", layerResearch, "L1", "Plugin comment")
	plugin.AuthorType, plugin.AuthorID = ast.AuthorTypePlugin, "com.example.notes"
	d.Annotations = []ast.Annotation{
		ann("N01", layerEditor, "H1", "Heading note"),
		ann("N02", layerEditor, "P1", `Specials \ { } $ & # ^ _ % ~ and a`+"\n\n"+`paragraph break`),
		ann("N03", layerResearch, "P1", "Research note on the same anchor"),
		ann("N04", layerEditor, "F1", "Note inside a footnote"),
		ann("N05", layerResearch, "L1", "List note"),
		plugin,
		ann("N06", layerEditor, "T1", "Table note"),
		ann("N07", layerEditor, "E1", "Before a break"),
		resolved,
		suggestion,
		ann("N11", layerEditor, "M1", "First note at M1"),
		ann("N10", layerResearch, "M1", "Second note at M1"),
		ann("N12", layerEditor, "X9", "ORPHAN-SECRET"),
		ann("N13", layerEditor, "P1", " \t\n "),
	}
	return d
}

type annotationCase struct {
	name  string
	modes map[string]string
}

// annotationCases: each mode on the editor layer with the research layer
// missing (so omit), then two mixes of both layers.
func annotationCases() []annotationCase {
	return []annotationCase{
		{"mode-omit", map[string]string{layerEditor: ModeOmit}},
		{"mode-footnote", map[string]string{layerEditor: ModeFootnote}},
		{"mode-endnote", map[string]string{layerEditor: ModeEndnote}},
		{"mode-margin", map[string]string{layerEditor: ModeMargin}},
		{"mixed-footnote-margin", map[string]string{layerEditor: ModeFootnote, layerResearch: ModeMargin}},
		{"mixed-endnote-footnote", map[string]string{layerEditor: ModeEndnote, layerResearch: ModeFootnote}},
	}
}

func TestEmitDocument_AnnotationGolden(t *testing.T) {
	for _, c := range annotationCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			body, fs, err := EmitDocument(annotatedDoc(), EmitOptions{AnnotationModes: c.modes})
			if err != nil {
				t.Fatal(err)
			}
			goldenCompare(t, filepath.Join("testdata", "annotations", c.name+".golden"), goldenText(body, fs))
			for _, banned := range []string{"SECRET", "Both"} {
				if strings.Contains(body, banned) {
					t.Errorf("body leaks %q", banned)
				}
			}
			if _, ok := c.modes[layerResearch]; !ok {
				for _, s := range []string{"Research note", "List note", "Plugin comment", "Second note"} {
					if strings.Contains(body, s) {
						t.Errorf("missing research layer must be omit, body has %q", s)
					}
				}
			}
		})
	}
}

// Literal forms of each mode, independent of the golden files.
func TestEmitDocument_AnnotationModes(t *testing.T) {
	t.Parallel()
	doc := func(anns ...ast.Annotation) ast.NodeDocument {
		d := nodeDoc(para(nil, txt("A"), anchorNode("K"), txt("B")))
		d.Annotations = anns
		return d
	}
	one := ann("N1", "l", "K", "x & y")
	tests := []struct {
		name  string
		doc   ast.NodeDocument
		modes map[string]string
		want  string
		fs    []string
	}{
		{"omit", doc(one), map[string]string{"l": ModeOmit}, "AB\n", nil},
		{"missing layer", doc(one), map[string]string{"other": ModeFootnote}, "AB\n", nil},
		{"nil modes", doc(one), nil, "AB\n", nil},
		{"footnote", doc(one), map[string]string{"l": ModeFootnote}, "A\\footnote{x \\& y}B\n", nil},
		{"endnote", doc(one), map[string]string{"l": ModeEndnote}, "A\\endnote{x \\& y}B\n", []string{FeatureEndnotes}},
		{"margin", doc(one), map[string]string{"l": ModeMargin}, "A\\marginnote{x \\& y}B\n", []string{FeatureMarginnote}},
		{"array order", doc(ann("N2", "m", "K", "two"), ann("N1", "l", "K", "one")),
			map[string]string{"l": ModeMargin, "m": ModeEndnote}, "A\\endnote{two}\\marginnote{one}B\n", []string{FeatureEndnotes, FeatureMarginnote}},
		{"no annotations", doc(), map[string]string{"l": ModeFootnote}, "AB\n", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body, fs, err := EmitDocument(tc.doc, EmitOptions{AnnotationModes: tc.modes})
			if err != nil {
				t.Fatal(err)
			}
			if body != tc.want {
				t.Errorf("body = %q, want %q", body, tc.want)
			}
			if got := fs.Sorted(); !slices.Equal(got, tc.fs) && (len(got) != 0 || len(tc.fs) != 0) {
				t.Errorf("features = %v, want %v", got, tc.fs)
			}
		})
	}
}

// Resolved annotations and plugin suggestions are never emitted, whatever
// the mode; plugin comments are.
func TestEmitDocument_AnnotationFiltered(t *testing.T) {
	t.Parallel()
	resolved := ann("N1", "l", "K", "resolved")
	resolved.Resolved = true
	sugg := ann("N2", "l", "K", "suggestion")
	sugg.AuthorType, sugg.Kind, sugg.OriginalText, sugg.ProposedText = ast.AuthorTypePlugin, ast.KindSuggestion, "B", "C"
	userSugg := ann("N3", "l", "K", "user suggestion")
	userSugg.Kind = ast.KindSuggestion
	plugin := ann("N4", "l", "K", "plugin comment")
	plugin.AuthorType = ast.AuthorTypePlugin
	d := nodeDoc(para(nil, txt("A"), anchorNode("K"), txt("B")))
	d.Annotations = []ast.Annotation{resolved, sugg, userSugg, plugin, ann("N5", "l", "", "no anchor")}
	for _, mode := range []string{ModeFootnote, ModeEndnote, ModeMargin} {
		body, _, err := EmitDocument(d, EmitOptions{AnnotationModes: map[string]string{"l": mode}})
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{"resolved", "suggestion", "no anchor"} {
			if strings.Contains(body, banned) {
				t.Errorf("%s: body has %q: %q", mode, banned, body)
			}
		}
		if !strings.Contains(body, "{plugin comment}") {
			t.Errorf("%s: plugin comment missing: %q", mode, body)
		}
	}
}

// The body goes through EscapeTeX: TeX specials are escaped and line breaks
// (even a blank line) become spaces, so no \par reaches \endnote.
func TestEmitDocument_AnnotationBodyEscaped(t *testing.T) {
	t.Parallel()
	d := nodeDoc(para(nil, txt("A"), anchorNode("K")))
	d.Annotations = []ast.Annotation{ann("N1", "l", "K", "\\input{x} $1 #2 %c\n\nnext}")}
	body, _, err := EmitDocument(d, EmitOptions{AnnotationModes: map[string]string{"l": ModeEndnote}})
	if err != nil {
		t.Fatal(err)
	}
	want := "A\\endnote{" + EscapeTeX("\\input{x} $1 #2 %c\n\nnext}") + "}\n"
	if body != want {
		t.Errorf("body = %q, want %q", body, want)
	}
	if strings.Contains(body, `\input{`) || strings.Contains(body, "\n\n") {
		t.Errorf("unescaped body: %q", body)
	}
}

// Inside a footnote, footnote and margin notes become bracketed text; an
// endnote stays an endnote.
func TestEmitDocument_AnnotationInsideFootnote(t *testing.T) {
	t.Parallel()
	d := nodeDoc(para(nil, txt("A"), fnote(txt("in"), anchorNode("K"), txt("side"))))
	d.Annotations = []ast.Annotation{ann("N1", "l", "K", "n_1")}
	for mode, want := range map[string]string{
		ModeFootnote: "A\\footnote{in [n\\_1]side}\n",
		ModeMargin:   "A\\footnote{in [n\\_1]side}\n",
		ModeEndnote:  "A\\footnote{in\\endnote{n\\_1}side}\n",
	} {
		body, fs, err := EmitDocument(d, EmitOptions{AnnotationModes: map[string]string{"l": mode}})
		if err != nil {
			t.Fatal(err)
		}
		if body != want {
			t.Errorf("%s: body = %q, want %q", mode, body, want)
		}
		if mode == ModeMargin && fs[FeatureMarginnote] {
			t.Errorf("margin fallback inside a footnote recorded %s", FeatureMarginnote)
		}
	}
}

// An anchor in a sectioning command forces the plain short title, whatever
// the mode, so no note reaches the TOC, running heads or bookmarks.
func TestEmitDocument_AnnotationInHeading(t *testing.T) {
	t.Parallel()
	d := nodeDoc(
		para(toc("chapter", true), txt("Title"), anchorNode("K")),
		para(toc("section", true), txt("Sub"), anchorNode("K2")),
	)
	d.Annotations = []ast.Annotation{ann("N1", "l", "K", "note"), ann("N2", "l", "K2", "two")}
	tests := map[string][]string{
		ModeOmit:     {`\chapter[Title]{Title}`, `\section[Sub]{Sub}`},
		ModeFootnote: {`\chapter[Title]{Title\footnote{note}}`, `\section[Sub]{Sub\footnote{two}}`},
		ModeEndnote:  {`\chapter[Title]{Title\endnote{note}}`},
		ModeMargin:   {`\chapter[Title]{Title\marginnote{note}}`},
	}
	for mode, wants := range tests {
		body, _, err := EmitDocument(d, EmitOptions{AnnotationModes: map[string]string{"l": mode}})
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range wants {
			if !strings.Contains(body, w) {
				t.Errorf("%s: body lacks %q\n%s", mode, w, body)
			}
		}
	}
}

// A title that is only an anchor still gets a short title, an empty one, so its note stays out
// of the TOC, running heads and bookmarks (LW-154).
func TestEmitDocument_AnnotationOnlyHeading(t *testing.T) {
	t.Parallel()
	d := nodeDoc(para(toc("chapter", true), anchorNode("K")))
	d.Annotations = []ast.Annotation{ann("N1", "l", "K", "note")}
	for mode, want := range map[string]string{
		ModeOmit:     `\chapter[\space]{}`,
		ModeFootnote: `\chapter[\space]{\footnote{note}}`,
		ModeEndnote:  `\chapter[\space]{\endnote{note}}`,
		ModeMargin:   `\chapter[\space]{\marginnote{note}}`,
	} {
		body, _, err := EmitDocument(d, EmitOptions{AnnotationModes: map[string]string{"l": mode}})
		if err != nil {
			t.Fatal(err)
		}
		if body != want+"\n" {
			t.Errorf("%s: body = %q, want %q", mode, body, want+"\n")
		}
	}
}

func TestEmitDocument_AnnotationModeInvalid(t *testing.T) {
	t.Parallel()
	for _, modes := range []map[string]string{
		{"l": "Footnote"},
		{"l": ""},
		{"a": ModeFootnote, "z": "sidebar"},
	} {
		_, _, err := EmitDocument(nodeDoc(para(nil, txt("A"))), EmitOptions{AnnotationModes: modes})
		if !errors.Is(err, ErrInvalidOptions) {
			t.Errorf("%v: err = %v, want ErrInvalidOptions", modes, err)
		}
	}
	// Deterministic message: the first bad layer in sorted order.
	_, _, err := EmitDocument(nodeDoc(), EmitOptions{AnnotationModes: map[string]string{"b": "x", "a": "y", "c": ModeOmit}})
	if err == nil || !strings.Contains(err.Error(), `"a"`) {
		t.Errorf("err = %v, want it to name layer \"a\"", err)
	}
}

func TestEmitDocument_AnnotationDeterministic(t *testing.T) {
	t.Parallel()
	modes := map[string]string{layerEditor: ModeEndnote, layerResearch: ModeMargin}
	first, ffs, err := EmitDocument(annotatedDoc(), EmitOptions{AnnotationModes: modes})
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		got, fs, err := EmitDocument(annotatedDoc(), EmitOptions{AnnotationModes: modes})
		if err != nil || got != first || !slices.Equal(fs.Sorted(), ffs.Sorted()) {
			t.Fatalf("output changed between runs: %v", err)
		}
	}
}
