package texgen

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// --- builders -------------------------------------------------------------

type attrs = map[string]any

func para(a attrs, content ...ast.Node) ast.Node {
	return ast.Node{Type: ast.NodeParagraph, Attrs: a, Content: content}
}

func head(level any, a attrs, content ...ast.Node) ast.Node {
	m := attrs{}
	for k, v := range a {
		m[k] = v
	}
	if level != nil {
		m["level"] = level
	}
	return ast.Node{Type: ast.NodeHeading, Attrs: m, Content: content}
}

func quote(a attrs, content ...ast.Node) ast.Node {
	return ast.Node{Type: ast.NodeBlockquote, Attrs: a, Content: content}
}

func container(a attrs, content ...ast.Node) ast.Node {
	return ast.Node{Type: ast.NodeSemanticContainer, Attrs: a, Content: content}
}

func toc(role string, in bool, extra ...any) attrs {
	a := attrs{ast.AttrRole: role, ast.AttrIncludeInToc: in}
	for i := 0; i+1 < len(extra); i += 2 {
		a[extra[i].(string)] = extra[i+1]
	}
	return a
}

// --- golden cases -----------------------------------------------------------

type blockCase struct {
	name   string
	blocks []ast.Node // emitted with successive EmitBlock calls
}

func blockCases() []blockCase {
	body := txt("Body text.")
	title := txt("The Title")
	cases := []blockCase{
		{"paragraph", []ast.Node{para(nil, txt("Plain "), txt("bold", bold), txt(" text."))}},
		{"paragraphs-blank-line", []ast.Node{para(nil, txt("First.")), para(nil, txt("Second.")), para(nil, txt("Third."))}},
		{"paragraph-empty", []ast.Node{para(nil), para(nil, txt("After an empty paragraph."))}},
		{"paragraph-escape", []ast.Node{para(nil, txt(`50% of $5 & #1 {x} \ ~ ^ _`))}},

		// Sectioning roles: includeInToc / tocTitle combinations.
		{"chapter-toc", []ast.Node{para(toc("chapter", true), title), para(nil, body)}},
		{"chapter-notoc", []ast.Node{para(toc("chapter", false), title), para(nil, body)}},
		{"chapter-toctitle", []ast.Node{para(toc("chapter", true, ast.AttrTocTitle, "Short"), title)}},
		{"chapter-toctitle-notoc", []ast.Node{para(toc("chapter", false, ast.AttrTocTitle, "Short"), title)}},
		{"chapter-toctitle-empty", []ast.Node{para(toc("chapter", true, ast.AttrTocTitle, ""), title)}},
		{"chapter-toctitle-escape", []ast.Node{para(toc("chapter", true, ast.AttrTocTitle, "A [draft] & 100%"), title)}},
		{"chapter-anchor", []ast.Node{para(toc("chapter", true, ast.AttrAnchorID, "cap-01"), title), para(nil, txt("See chapter "), txt("1", xref("cap-01", "section-number")), txt("."))}},
		{"chapter-anchor-notoc", []ast.Node{para(toc("chapter", false, ast.AttrAnchorID, "cap:prologue"), title)}},
		{"section-toc", []ast.Node{para(toc("section", true), title)}},
		{"section-notoc", []ast.Node{para(toc("section", false), title)}},
		{"section-toctitle", []ast.Node{para(toc("section", true, ast.AttrTocTitle, "Short"), title)}},
		{"section-anchor-toctitle", []ast.Node{para(toc("section", true, ast.AttrTocTitle, "Short", ast.AttrAnchorID, "sec-1"), title)}},
		{"subsection-toc", []ast.Node{para(toc("subsection", true), title)}},
		{"subsection-notoc", []ast.Node{para(toc("subsection", false), title)}},
		{"subsection-toctitle", []ast.Node{para(toc("subsection", true, ast.AttrTocTitle, "Short"), title)}},
		{"chapter-on-heading", []ast.Node{head(3, toc("chapter", true), title)}},

		// Headings without a role: level → sectioning command.
		{"heading-levels-notoc", []ast.Node{
			head(1, nil, txt("Level 1")), head(2, nil, txt("Level 2")), head(3, nil, txt("Level 3")),
			head(4, nil, txt("Level 4")), head(5, nil, txt("Level 5")), head(6, nil, txt("Level 6")),
		}},
		{"heading-levels-toc", []ast.Node{
			head(1, toc("none", true), txt("Level 1")), head(json.Number("2"), toc("none", true), txt("Level 2")),
			head(3.0, toc("none", true), txt("Level 3")), head(4, toc("none", true), txt("Level 4")),
		}},
		{"heading-no-level", []ast.Node{head(nil, toc("none", true), txt("Default level"))}},
		{"heading-toctitle", []ast.Node{head(2, toc("none", true, ast.AttrTocTitle, "Short"), txt("A long heading"))}},
		// LW-199: hyphen runs keep "--" in the bookmarks and never break a line.
		{"heading-dash-runs", []ast.Node{
			head(2, toc("none", true), txt("Páginas 10--20 e 1990---2000")),
			head(2, toc("none", true, ast.AttrTocTitle, "Curto 1--2"), txt("Longo 3--4")),
		}},
		{"heading-anchor", []ast.Node{head(2, toc("none", true, ast.AttrAnchorID, "h-2"), txt("Anchored"))}},

		// Short titles for headings with links, crossRefs and breaks.
		{"heading-link-short-title", []ast.Node{head(1, toc("none", true), txt("Visit "), txt("the site", link("https://example.com/a_b")), txt(" now"))}},
		{"heading-link-toctitle", []ast.Node{para(toc("section", true, ast.AttrTocTitle, "Chosen"), txt("Visit "), txt("the site", link("https://example.com")))}},
		{"heading-link-notoc", []ast.Node{para(toc("section", false), txt("Visit "), txt("the site", link("https://example.com")))}},
		{"heading-crossref-short-title", []ast.Node{
			para(toc("chapter", true, ast.AttrAnchorID, "cap-1"), txt("First")),
			head(2, toc("none", true), txt("Back to "), txt("chapter one", xref("cap-1", "selection"))),
		}},
		{"heading-hardbreak-short-title", []ast.Node{head(1, toc("none", true), txt("Line one"), hardBreak(), txt("line two"))}},

		// Body roles.
		{"epigraph", []ast.Node{para(toc("epigraph", false), txt("Words of the epigraph."))}},
		{"verse", []ast.Node{para(toc("verse", false), txt("First line"), hardBreak(), txt("second line"))}},
		{"plugin-role", []ast.Node{para(attrs{ast.AttrRole: "com.example.callout"}, txt("A callout."))}},
		{"plugin-role-escape", []ast.Node{para(attrs{ast.AttrRole: "my_role"}, txt("Escaped role."))}},
		{"plugin-role-heading", []ast.Node{head(2, attrs{ast.AttrRole: "com.example.sidebar-title"}, txt("Sidebar"))}},
		{"epigraph-blockquote", []ast.Node{quote(toc("epigraph", false), para(nil, txt("Quoted epigraph.")), para(attrs{ast.AttrTextAlign: "right"}, txt("— Author")))}},
		{"verse-container", []ast.Node{container(toc("verse", false), para(nil, txt("Stanza one.")), para(nil, txt("Stanza two.")))}},
		{"plugin-role-container", []ast.Node{container(attrs{ast.AttrRole: "com.example.box"}, para(nil, txt("Inside the box.")))}},

		// role none (and other body roles) + includeInToc → \addcontentsline.
		{"none-toc-level-1", []ast.Node{para(toc("none", true, ast.AttrTocLevel, 1), txt("Listed at chapter level."))}},
		{"none-toc-level-2", []ast.Node{para(toc("none", true, ast.AttrTocLevel, json.Number("2")), txt("Listed at section level."))}},
		{"none-toc-level-3", []ast.Node{para(toc("none", true, ast.AttrTocLevel, 3.0), txt("Listed at subsection level."))}},
		{"none-toc-level-4", []ast.Node{para(toc("none", true, ast.AttrTocLevel, 4), txt("Listed at subsubsection level."))}},
		{"none-toc-default-level", []ast.Node{para(toc("none", true), txt("Default tocLevel."))}},
		{"none-toc-toctitle", []ast.Node{para(toc("none", true, ast.AttrTocLevel, 2, ast.AttrTocTitle, "Entry & more"), txt("Body text "), txt("with link", link("https://example.com")))}},
		{"none-toc-anchor", []ast.Node{para(toc("none", true, ast.AttrTocLevel, 2, ast.AttrAnchorID, "p-1"), txt("Anchored and listed."))}},
		{"none-notoc-toctitle", []ast.Node{para(toc("none", false, ast.AttrTocTitle, "Ignored"), txt("Not listed."))}},
		{"epigraph-toc", []ast.Node{para(toc("epigraph", true, ast.AttrTocLevel, 2), txt("Listed epigraph."))}},
		{"blockquote-toc", []ast.Node{quote(toc("none", true, ast.AttrTocLevel, 3), para(nil, txt("Quote title")), para(nil, txt("Quote body.")))}},

		// Anchors on body blocks.
		{"anchor-paragraph", []ast.Node{para(attrs{ast.AttrAnchorID: "p.1"}, txt("Anchored paragraph."))}},
		{"anchor-unsafe-id", []ast.Node{para(attrs{ast.AttrAnchorID: "a b{c}"}, txt("Unsafe id."))}},
		{"anchor-empty-paragraph", []ast.Node{para(attrs{ast.AttrAnchorID: "empty"})}},
		{"anchor-blockquote", []ast.Node{quote(attrs{ast.AttrAnchorID: "q-1"}, para(nil, txt("Anchored quote.")))}},
		{"anchor-epigraph", []ast.Node{para(toc("epigraph", false, ast.AttrAnchorID, "ep-1"), txt("Anchored epigraph."))}},

		// textColor.
		{"color-paragraph", []ast.Node{para(attrs{ast.AttrTextColor: "#a1b2c3"}, txt("Coloured "), txt("text", italic))}},
		{"color-chapter", []ast.Node{para(toc("chapter", true, ast.AttrTextColor, "#FF0000"), title)}},
		{"color-chapter-notoc", []ast.Node{para(toc("chapter", false, ast.AttrTextColor, "00ff00"), title)}},
		{"color-blockquote", []ast.Node{quote(attrs{ast.AttrTextColor: "#0000FF"}, para(nil, txt("Blue one.")), para(nil, txt("Blue two.")))}},
		{"color-container", []ast.Node{container(attrs{ast.AttrTextColor: "#123456"}, para(nil, txt("Tinted.")))}},

		// textAlign.
		{"align-inherit", []ast.Node{para(attrs{ast.AttrTextAlign: "inherit"}, body)}},
		{"align-justify", []ast.Node{para(attrs{ast.AttrTextAlign: "justify"}, body)}},
		{"align-left", []ast.Node{para(attrs{ast.AttrTextAlign: "left"}, body)}},
		{"align-center", []ast.Node{para(attrs{ast.AttrTextAlign: "center"}, body)}},
		{"align-right", []ast.Node{para(attrs{ast.AttrTextAlign: "right"}, body)}},
		{"align-center-chapter", []ast.Node{para(toc("chapter", true, ast.AttrTextAlign, "center"), title)}},
		{"align-right-blockquote", []ast.Node{quote(attrs{ast.AttrTextAlign: "right"}, para(nil, body))}},

		// Containers.
		{"blockquote", []ast.Node{quote(nil, para(nil, txt("Quoted one.")), para(nil, txt("Quoted two.")))}},
		{"blockquote-nested", []ast.Node{quote(nil, para(nil, txt("Outer.")), quote(nil, para(nil, txt("Inner."))))}},
		{"blockquote-empty", []ast.Node{quote(nil)}},
		{"semantic-container", []ast.Node{container(nil, para(nil, txt("Grouped one.")), para(nil, txt("Grouped two.")))}},
		{"semantic-container-section", []ast.Node{container(nil, para(toc("section", true), txt("Inner section")), para(nil, body))}},

		// Everything at once.
		{"combined", []ast.Node{para(attrs{
			ast.AttrRole: "epigraph", ast.AttrIncludeInToc: true, ast.AttrTocLevel: 2, ast.AttrTocTitle: "Opening",
			ast.AttrAnchorID: "ep-all", ast.AttrTextColor: "#336699", ast.AttrTextAlign: "center",
		}, txt("All attrs "), txt("at once", bold))}},
	}
	return cases
}

func renderBlocks(t *testing.T, blocks []ast.Node) (string, FeatureSet) {
	t.Helper()
	var e Emitter
	for i, b := range blocks {
		if err := e.EmitBlock(b); err != nil {
			t.Fatalf("emit block %d: %v", i, err)
		}
	}
	return e.String(), e.Features()
}

func TestEmitBlock_Golden(t *testing.T) {
	for _, c := range blockCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tex, fs := renderBlocks(t, c.blocks)
			got := goldenText(tex, fs)
			path := filepath.Join("testdata", "blocks", c.name+".golden")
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

// Key forms asserted literally, independent of the golden files.
func TestEmitBlock_Literal(t *testing.T) {
	cases := []struct {
		name  string
		block ast.Node
		want  string
	}{
		{"chapter", para(toc("chapter", true), txt("T")), `\chapter{T}`},
		{"chapter starred", para(toc("chapter", false), txt("T")), `\chapter*{T}`},
		{"section starred", para(toc("section", false), txt("T")), `\section*{T}`},
		{"subsection starred", para(toc("subsection", false), txt("T")), `\subsection*{T}`},
		{"tocTitle", para(toc("chapter", true, ast.AttrTocTitle, "S"), txt("T")), `\chapter[S]{T}`},
		{"tocTitle with ]", para(toc("chapter", true, ast.AttrTocTitle, "a]b"), txt("T")), `\chapter[{a]b}]{T}`},
		{"starred ignores tocTitle", para(toc("chapter", false, ast.AttrTocTitle, "S"), txt("T")), `\chapter*{T}`},
		{"anchor after command", para(toc("section", true, ast.AttrAnchorID, "s1"), txt("T")), `\section{T}\label{s1}`},
		{"heading 4", head(4, toc("none", true), txt("T")), `\subsubsection{T}`},
		{"heading 4 starred", head(4, nil, txt("T")), `\subsubsection*{T}`},
		{"link short title", head(2, toc("none", true), txt("a "), txt("b", link("https://x.org"))),
			`\section[a b]{a \texorpdfstring{\href{https://x.org}{b}}{b}}`},
		{"tocTitle wins over plain", head(2, toc("none", true, ast.AttrTocTitle, "S"), txt("b", link("https://x.org"))),
			`\section[S]{\texorpdfstring{\href{https://x.org}{b}}{b}}`},
		{"addcontentsline level 3", para(toc("none", true, ast.AttrTocLevel, 3), txt("P")),
			`\phantomsection\addcontentsline{toc}{subsection}{P}P`},
		{"anchor body", para(attrs{ast.AttrAnchorID: "x"}, txt("P")), `\phantomsection\label{x}P`},
		{"color", para(attrs{ast.AttrTextColor: "#abcdef"}, txt("P")), `\textcolor[HTML]{ABCDEF}{P}`},
		{"center", para(attrs{ast.AttrTextAlign: "center"}, txt("P")), "\\begin{center}\nP\n\\end{center}"},
		{"quote", quote(nil, para(nil, txt("P"))), "\\begin{quote}\nP\n\\end{quote}"},
		{"plugin", para(attrs{ast.AttrRole: "r"}, txt("P")), "\\begin{luzblock}{r}\nP\n\\end{luzblock}"},
		{"epigraph", para(toc("epigraph", false), txt("P")), "\\begin{luzepigraph}\nP\n\\end{luzepigraph}"},
		{"verse", para(toc("verse", false), txt("P")), "\\begin{luzverse}\nP\n\\end{luzverse}"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var e Emitter
			if err := e.EmitBlock(c.block); err != nil {
				t.Fatal(err)
			}
			if got := e.String(); got != c.want+"\n" {
				t.Errorf("got %q, want %q", got, c.want+"\n")
			}
		})
	}
}

func TestEmitBlock_Errors(t *testing.T) {
	cases := []struct {
		name     string
		block    ast.Node
		sentinel error
		attr     string
		path     string
	}{
		{"unknown type", ast.Node{Type: "mystery"}, ErrUnsupportedBlock, "", ""},
		{"inline node as block", txt("loose"), ErrUnsupportedBlock, "", ""},
		{"list without LW-026 emitter", ast.Node{Type: ast.NodeBulletList}, ErrUnsupportedBlock, "", ""},
		{"text inside container", quote(nil, txt("loose")), ErrUnsupportedBlock, "", "content[0]"},
		{"block inside paragraph", para(nil, para(nil)), ErrUnsupportedNode, "", ""},
		{"bad mark in content", para(nil, txt("x", mk("blink"))), ErrInvalidMark, "", ""},
		{"nested bad mark", container(nil, quote(nil, para(nil, txt("x", mk("blink"))))), ErrInvalidMark, "", "content[0].content[0]"},
		{"footnote without hook", para(nil, ast.Node{Type: ast.NodeFootnote}), ErrUnsupportedNode, "", ""},
		{"role not a string", para(attrs{ast.AttrRole: 3}), ErrInvalidBlockAttr, ast.AttrRole, ""},
		{"sectioning role on blockquote", quote(toc("chapter", true), para(nil, txt("x"))), ErrInvalidBlockAttr, ast.AttrRole, ""},
		{"sectioning role on container", container(toc("section", false), para(nil, txt("x"))), ErrInvalidBlockAttr, ast.AttrRole, ""},
		{"includeInToc not bool", para(attrs{ast.AttrIncludeInToc: "yes"}), ErrInvalidBlockAttr, ast.AttrIncludeInToc, ""},
		{"tocLevel 0", para(attrs{ast.AttrTocLevel: 0}), ErrInvalidBlockAttr, ast.AttrTocLevel, ""},
		{"tocLevel 5", para(attrs{ast.AttrTocLevel: 5}), ErrInvalidBlockAttr, ast.AttrTocLevel, ""},
		{"tocLevel fraction", para(attrs{ast.AttrTocLevel: 1.5}), ErrInvalidBlockAttr, ast.AttrTocLevel, ""},
		{"tocLevel string", para(attrs{ast.AttrTocLevel: "2"}), ErrInvalidBlockAttr, ast.AttrTocLevel, ""},
		{"tocTitle not string", para(attrs{ast.AttrTocTitle: true}), ErrInvalidBlockAttr, ast.AttrTocTitle, ""},
		{"anchorId empty", para(attrs{ast.AttrAnchorID: ""}), ErrInvalidBlockAttr, ast.AttrAnchorID, ""},
		{"anchorId not string", para(attrs{ast.AttrAnchorID: 7}), ErrInvalidBlockAttr, ast.AttrAnchorID, ""},
		{"textColor bad", para(attrs{ast.AttrTextColor: "red"}), ErrInvalidBlockAttr, ast.AttrTextColor, ""},
		{"textColor not string", para(attrs{ast.AttrTextColor: 0xff0000}), ErrInvalidBlockAttr, ast.AttrTextColor, ""},
		{"textAlign unknown", para(attrs{ast.AttrTextAlign: "middle"}), ErrInvalidBlockAttr, ast.AttrTextAlign, ""},
		{"heading level 0", head(0, nil, txt("x")), ErrInvalidBlockAttr, "level", ""},
		{"heading level 7", head(7, nil, txt("x")), ErrInvalidBlockAttr, "level", ""},
		{"heading level string", head("1", nil, txt("x")), ErrInvalidBlockAttr, "level", ""},
		{"nested bad attr", quote(nil, para(nil), para(attrs{ast.AttrTextAlign: "middle"})), ErrInvalidBlockAttr, ast.AttrTextAlign, "content[1]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var e Emitter
			e.buf.WriteString("before")
			err := e.EmitBlock(c.block)
			if !errors.Is(err, c.sentinel) {
				t.Fatalf("err = %v, want %v", err, c.sentinel)
			}
			var be *BlockError
			if !errors.As(err, &be) {
				t.Fatalf("err %T is not a *BlockError", err)
			}
			if be.Attr != c.attr || be.Path != c.path {
				t.Errorf("attr/path = %q/%q, want %q/%q", be.Attr, be.Path, c.attr, c.path)
			}
			if be.Error() == "" {
				t.Error("empty error message")
			}
			if e.String() != "before" || len(e.Features()) != 0 {
				t.Errorf("emitter changed on error: %q %v", e.String(), e.Features())
			}
		})
	}
}

// A block after inline output or a partial line still starts after a blank line.
func TestEmitBlock_Separators(t *testing.T) {
	for _, prior := range []string{"inline", "line\n", "para\n\n"} {
		var e Emitter
		e.buf.WriteString(prior)
		if err := e.EmitBlock(para(nil, txt("B"))); err != nil {
			t.Fatal(err)
		}
		want := strings.TrimRight(prior, "\n") + "\n\nB\n"
		if e.String() != want {
			t.Errorf("after %q: got %q, want %q", prior, e.String(), want)
		}
	}
	// An empty paragraph writes nothing, not even a separator.
	var e Emitter
	e.buf.WriteString("x")
	if err := e.EmitBlock(para(nil)); err != nil || e.String() != "x" {
		t.Errorf("empty paragraph: %q, %v", e.String(), err)
	}
}

// The registered emitters of other block types are used, nested too.
func TestEmitBlock_ExtraBlocks(t *testing.T) {
	// extraBlocks is only written at init time in production; this test
	// does not run in parallel and restores it.
	saved := extraBlocks
	t.Cleanup(func() { extraBlocks = saved })
	sentinel := errors.New("boom")
	extraBlocks = map[string]blockFunc{
		ast.NodeSceneBreak: func(*Emitter, ast.Node, string) (string, FeatureSet, error) {
			return `\luzscenebreak{asterism}`, FeatureSet{"custom": true}, nil
		},
		ast.NodeBookImage: func(*Emitter, ast.Node, string) (string, FeatureSet, error) { return "", nil, sentinel },
	}
	var e Emitter
	if err := e.EmitBlock(quote(nil, para(nil, txt("A")), ast.Node{Type: ast.NodeSceneBreak})); err != nil {
		t.Fatal(err)
	}
	want := "\\begin{quote}\nA\n\n\\luzscenebreak{asterism}\n\\end{quote}\n"
	if e.String() != want || !e.Features()["custom"] {
		t.Errorf("got %q %v", e.String(), e.Features())
	}
	err := e.EmitBlock(container(nil, ast.Node{Type: ast.NodeBookImage}))
	var be *BlockError
	if !errors.Is(err, sentinel) || !errors.As(err, &be) || be.Path != "content[0]" {
		t.Errorf("err = %v", err)
	}
}

func TestEmitBlock_Deterministic(t *testing.T) {
	for _, c := range blockCases() {
		a, fa := renderBlocks(t, c.blocks)
		for range 3 {
			b, fb := renderBlocks(t, c.blocks)
			if a != b || strings.Join(fa.Sorted(), ",") != strings.Join(fb.Sorted(), ",") {
				t.Fatalf("%s: output not deterministic", c.name)
			}
		}
	}
}

func TestEmitBlock_DoesNotMutateInput(t *testing.T) {
	n := head(2, toc("none", true, ast.AttrTocTitle, "S", ast.AttrTextColor, "#abcdef"), txt("x", link("https://x.org")))
	before, _ := json.Marshal(n)
	var e Emitter
	if err := e.EmitBlock(n); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(n)
	if string(before) != string(after) {
		t.Errorf("node mutated:\n%s\n%s", before, after)
	}
}
