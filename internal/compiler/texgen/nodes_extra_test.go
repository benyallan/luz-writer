package texgen

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
)

// --- builders -------------------------------------------------------------

func fnote(content ...ast.Node) ast.Node {
	return ast.Node{Type: ast.NodeFootnote, Attrs: attrs{"id": "01HZY3J9Q8W6V5T4S3R2P1N0FN"}, Content: content}
}

func sceneBreak(orn any) ast.Node {
	if orn == nil {
		return ast.Node{Type: ast.NodeSceneBreak}
	}
	return ast.Node{Type: ast.NodeSceneBreak, Attrs: attrs{"ornament": orn}}
}

func img(path string, caption, width, anchor any) ast.Node {
	return ast.Node{Type: ast.NodeBookImage, Attrs: attrs{
		"assetPath": path, "caption": caption, "widthPercent": width, ast.AttrAnchorID: anchor,
	}}
}

func item(blocks ...ast.Node) ast.Node {
	return ast.Node{Type: ast.NodeListItem, Content: blocks}
}

func bullets(items ...ast.Node) ast.Node {
	return ast.Node{Type: ast.NodeBulletList, Content: items}
}

func ordered(start any, items ...ast.Node) ast.Node {
	n := ast.Node{Type: ast.NodeOrderedList, Content: items}
	if start != nil {
		n.Attrs = attrs{"start": start}
	}
	return n
}

// li is a list item holding one paragraph of text.
func li(s string) ast.Node { return item(para(nil, txt(s))) }

func table(rows ...ast.Node) ast.Node   { return ast.Node{Type: ast.NodeTable, Content: rows} }
func row(cells ...ast.Node) ast.Node    { return ast.Node{Type: ast.NodeTableRow, Content: cells} }
func th(blocks ...ast.Node) ast.Node    { return ast.Node{Type: ast.NodeTableHeader, Content: blocks} }
func td(blocks ...ast.Node) ast.Node    { return ast.Node{Type: ast.NodeTableCell, Content: blocks} }
func tdText(s string) ast.Node          { return td(para(nil, txt(s))) }
func thText(s string) ast.Node          { return th(para(nil, txt(s))) }
func docOf(blocks ...ast.Node) ast.Node { return ast.Node{Type: ast.NodeDoc, Content: blocks} }

func nodeDoc(blocks ...ast.Node) ast.NodeDocument {
	return ast.NodeDocument{SchemaVersion: ast.SchemaVersion, NodeID: "01HZY3J9Q8W6V5T4S3R2P1N0MK", Doc: docOf(blocks...)}
}

// --- golden cases -----------------------------------------------------------

type docCase struct {
	name   string
	blocks []ast.Node
	opts   EmitOptions
}

func extraCases() []docCase {
	richNote := fnote(
		txt("Plain, "),
		txt("italic", italic),
		txt(" and "),
		txt("a bold link", bold, link("https://example.com/a?b=1&c=50%")),
		txt(", see "),
		txt("chapter one", xref("cap-01", "selection")),
		txt(" or page "),
		txt("x", xref("cap-01", "page-number")),
		txt("; code "),
		txt(`a&b\c{}`, code),
		hardBreak(),
		anchorNode("01HZY3J9Q8W6V5T4S3R2P1N0AA"),
		txt("second line 100% #1 ~ $x^2_y$."),
	)
	return []docCase{
		// Footnotes.
		{"footnote-rich", []ast.Node{para(nil, txt("Text"), richNote, txt(" continues."))}, EmitOptions{}},
		{"footnote-glued-after-marks", []ast.Node{para(nil, txt("bold", bold), fnote(txt("n")), txt(".", bold))}, EmitOptions{}},
		{"footnote-empty", []ast.Node{para(nil, txt("Empty note"), fnote())}, EmitOptions{}},
		{"footnote-in-chapter-toc", []ast.Node{para(toc("chapter", true), txt("Title"), fnote(txt("About "), txt("this", link("https://example.com")), txt(".")))}, EmitOptions{}},
		{"footnote-in-chapter-starred", []ast.Node{para(toc("chapter", false), txt("Starred"), fnote(txt("Star note.")))}, EmitOptions{}},
		{"footnote-in-colored-section", []ast.Node{head(2, attrs{ast.AttrIncludeInToc: true, ast.AttrTextColor: "#aa3300"}, txt("Coloured"), fnote(txt("Note.")))}, EmitOptions{}},
		{"footnote-in-list-and-quote", []ast.Node{quote(nil, bullets(item(para(nil, txt("Quoted item"), fnote(txt("Deep note.", italic))))))}, EmitOptions{}},
		// Scene breaks.
		{"scenebreak-asterism", []ast.Node{para(nil, txt("Before.")), sceneBreak("asterism"), para(nil, txt("After."))}, EmitOptions{}},
		{"scenebreak-blank", []ast.Node{para(nil, txt("Before.")), sceneBreak("blank"), para(nil, txt("After."))}, EmitOptions{}},
		{"scenebreak-line", []ast.Node{para(nil, txt("Before.")), sceneBreak("line"), para(nil, txt("After."))}, EmitOptions{}},
		{"scenebreak-default", []ast.Node{sceneBreak(nil)}, EmitOptions{}},
		// Images.
		{"image-caption", []ast.Node{img("assets/fig.png", "A figure: 50% & #1 \\ x_y ~", 80, "fig-1")}, EmitOptions{}},
		{"image-no-caption", []ast.Node{img("assets/fig.png", nil, nil, nil)}, EmitOptions{}},
		{"image-no-caption-anchor", []ast.Node{img("assets/fig.png", "", json.Number("50"), "fig-2")}, EmitOptions{}},
		{"image-width-decimal", []ast.Node{img("assets/fig.png", "Third", 33.333, nil)}, EmitOptions{}},
		{"image-path-space-underscore", []ast.Node{img("assets/my fig_1.png", "Spaced", 40, nil)}, EmitOptions{}},
		{"image-path-unicode", []ast.Node{img("assets/sub/ação.png", "Acentos", 100, nil)}, EmitOptions{}},
		// Lists.
		{"list-nested", []ast.Node{bullets(
			li("One"),
			item(para(nil, txt("Two")), ordered(nil,
				li("Two-a"),
				item(para(nil, txt("Two-b")), bullets(li("Deep"))),
			)),
			li("Three"),
		)}, EmitOptions{}},
		{"list-ordered-start", []ast.Node{ordered(3, li("Third"), item(para(nil, txt("Fourth")), ordered(json.Number("2"), li("b")))), ordered(1, li("Plain start"))}, EmitOptions{}},
		{"list-item-bracket", []ast.Node{bullets(li("[a] starts with a bracket"), item(para(nil)), item(para(nil), para(nil, txt("after empty"))))}, EmitOptions{}},
		{"list-item-blocks", []ast.Node{ordered(nil, item(para(nil, txt("Lead")), para(nil, txt("Second paragraph.")), quote(nil, para(nil, txt("Quoted.")))))}, EmitOptions{}},
		// Tables.
		{"table-header", []ast.Node{table(
			row(thText("Name"), thText("Value & unit"), thText("Notes")),
			row(tdText("a&b"), td(para(nil, txt(`back\slash`), hardBreak(), txt("line two"))), td()),
			row(tdText("short row")),
		)}, EmitOptions{}},
		{"table-no-header", []ast.Node{table(row(tdText("A"), tdText("B")), row(tdText("C"), tdText("D")))}, EmitOptions{}},
		{"table-row-header", []ast.Node{table(row(thText("H"), tdText("C")), row(thText("H2"), tdText("C2")))}, EmitOptions{}},
		{"table-header-only", []ast.Node{table(row(thText("Only"), thText("Header")))}, EmitOptions{}},
		{"table-rich-cells", []ast.Node{table(
			row(thText("Blocks"), thText("Inline")),
			row(
				td(para(nil, txt("First.")), para(nil, txt("Second.")), bullets(li("i"), item(para(nil, txt("j"), hardBreak(), txt("k"))))),
				td(para(nil, txt("Noted"), fnote(txt("Cell note."))), para(nil, txt("bold", bold))),
			),
		)}, EmitOptions{}},
		{"table-row-start-bracket-star", []ast.Node{table(
			row(thText("[h] header"), thText("*h")),
			row(tdText("[b] after midrule"), tdText("x")),
			row(tdText("*star after a row end"), tdText("y")),
			row(tdText("[c] after a row end"), tdText("*z")),
		)}, EmitOptions{}},
		{"table-row-start-no-header", []ast.Node{table(row(tdText("[a] after toprule"), tdText("b")), row(tdText("*c"), td()))}, EmitOptions{}},
		{"table-link-ampersand", []ast.Node{table(
			row(thText("Link"), thText("Note")),
			row(
				td(para(nil, txt("query", link("https://e.x/?a=1&b=2")))),
				td(para(nil, txt("see"), fnote(txt("note link", link("https://e.x/?c=3&d=4#frag"))))),
			),
		)}, EmitOptions{}},
		// Annotation anchors emit nothing.
		{"annotation-anchor", []ast.Node{para(nil, anchorNode("A1")), para(nil, txt("Before"), anchorNode("A2"), txt("after."))}, EmitOptions{AnnotationModes: map[string]string{"work-notes": "footnote"}}},
		// BaseHeadingOffset.
		{"heading-offset-1", []ast.Node{
			para(toc("chapter", true, ast.AttrAnchorID, "c1"), txt("Chapter")),
			para(toc("subsection", false), txt("Sub")),
			head(1, nil, txt("Level one")),
			head(6, nil, txt("Level six")),
			quote(nil, head(2, attrs{ast.AttrIncludeInToc: true}, txt("Quoted heading"))),
			para(toc("epigraph", false), txt("Not sectioning.")),
		}, EmitOptions{BaseHeadingOffset: 1}},
	}
}

func goldenCompare(t *testing.T, path, got string) {
	t.Helper()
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
}

func TestEmitDocument_ExtraGolden(t *testing.T) {
	for _, c := range extraCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			body, fs, err := EmitDocument(nodeDoc(c.blocks...), c.opts)
			if err != nil {
				t.Fatal(err)
			}
			goldenCompare(t, filepath.Join("testdata", "extra", c.name+".golden"), goldenText(body, fs))
		})
	}
}

func loadSpec02(t *testing.T) ast.NodeDocument {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "ast", "testdata", "spec02_example.ast.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc ast.NodeDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// The spec 02 example: the expected body (golden) and the exact FeatureSet.
func TestEmitDocument_Spec02Example(t *testing.T) {
	t.Parallel()
	doc := loadSpec02(t)
	body, fs, err := EmitDocument(doc, EmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	goldenCompare(t, filepath.Join("testdata", "extra", "spec02-example.golden"), goldenText(body, fs))

	wantFS := []string{FeatureBooktabs, FeatureGraphicx, FeatureHyperref, FeatureTabularx, FeatureXcolor}
	if got := fs.Sorted(); !slices.Equal(got, wantFS) {
		t.Errorf("features = %v, want %v", got, wantFS)
	}
	for _, want := range []string{
		`\chapter{Capítulo I — O Princípio}\label{cap-01}`,
		`Era uma vez\footnote{Texto comum da nota de rodapé, com suporte a \emph{itálico}, links e referências cruzadas.}\\`,
		`\luzscenebreak{asterism}`,
		`\includegraphics[width=0.8\linewidth]{assets/fig.png}`,
		"\\caption{Figura}\n\\label{fig-1}",
		"\\begin{itemize}\n\\item item\n\\end{itemize}",
		"\\begin{tabularx}{\\linewidth}{XX}\n\\toprule\n{H} & {C} \\\\\n\\bottomrule\n\\end{tabularx}",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q\nbody:\n%s", want, body)
		}
	}
	// The annotation body and the annotationAnchor id never reach the TeX (D-31).
	for _, banned := range []string{"Revisar", "M01", "ANN1", "work-notes"} {
		if strings.Contains(body, banned) {
			t.Errorf("body leaks %q", banned)
		}
	}
}

// annotationAnchor emits nothing, wherever it sits.
func TestEmitDocument_AnnotationAnchorEmitsNothing(t *testing.T) {
	t.Parallel()
	with := nodeDoc(
		para(nil, txt("Before"), anchorNode("A1"), txt("after"), anchorNode("A2")),
		para(nil, txt("Note"), fnote(txt("in"), anchorNode("A3"), txt("side"))),
		bullets(item(para(nil, anchorNode("A4"), txt("item")))),
		table(row(td(para(nil, anchorNode("A5"), txt("cell"))))),
	)
	with.Annotations = []ast.Annotation{{ID: "N1", Layer: "l", AnchorID: "A1", AuthorType: "user", AuthorID: "u", Kind: "comment", Body: "SECRET"}}
	without := nodeDoc(
		para(nil, txt("Beforeafter")),
		para(nil, txt("Note"), fnote(txt("inside"))),
		bullets(item(para(nil, txt("item")))),
		table(row(td(para(nil, txt("cell"))))),
	)
	opts := EmitOptions{AnnotationModes: map[string]string{"l": "footnote"}}
	got, gfs, err := EmitDocument(with, opts)
	if err != nil {
		t.Fatal(err)
	}
	want, wfs, err := EmitDocument(without, opts)
	if err != nil {
		t.Fatal(err)
	}
	if got != want || !reflect.DeepEqual(gfs, wfs) {
		t.Errorf("anchors changed the output:\n got %q %v\nwant %q %v", got, gfs, want, wfs)
	}
	if strings.Contains(got, "SECRET") {
		t.Error("annotation body emitted")
	}
	only, fs, err := EmitDocument(nodeDoc(para(nil, anchorNode("A1"))), EmitOptions{})
	if err != nil || only != "" || len(fs) != 0 || fs == nil {
		t.Errorf("anchor-only doc = %q %v %v, want empty body and empty non-nil features", only, fs, err)
	}
}

// Key forms asserted literally, independent of the golden files.
func TestEmitDocument_ExtraLiteral(t *testing.T) {
	cases := []struct {
		name   string
		blocks []ast.Node
		want   string
		fs     []string
	}{
		{"footnote glued", []ast.Node{para(nil, txt("word"), fnote(txt("n")), txt(" next"))}, "word\\footnote{n} next\n", nil},
		{"scene asterism", []ast.Node{sceneBreak("asterism")}, "\\luzscenebreak{asterism}\n", nil},
		{"scene blank", []ast.Node{sceneBreak("blank")}, "\\luzscenebreak{blank}\n", nil},
		{"scene line", []ast.Node{sceneBreak("line")}, "\\luzscenebreak{line}\n", nil},
		{"image full", []ast.Node{img("assets/a.png", "Cap", 80, "f")},
			"\\begin{figure}[htbp]\n\\centering\n\\includegraphics[width=0.8\\linewidth]{assets/a.png}\n\\caption{Cap}\n\\label{f}\n\\end{figure}\n",
			[]string{FeatureGraphicx}},
		{"image bare", []ast.Node{img("assets/a.png", nil, nil, nil)},
			"\\begin{figure}[htbp]\n\\centering\n\\includegraphics[width=\\linewidth]{assets/a.png}\n\\end{figure}\n",
			[]string{FeatureGraphicx}},
		{"image anchor no caption", []ast.Node{img("assets/a.png", nil, 1, "f")},
			"\\begin{figure}[htbp]\n\\centering\n\\includegraphics[width=0.01\\linewidth]{assets/a.png}\n\\phantomsection\\label{f}\n\\end{figure}\n",
			[]string{FeatureGraphicx, FeatureHyperref}},
		{"image tiny width", []ast.Node{img("assets/a.png", nil, 0.25, nil)},
			"\\begin{figure}[htbp]\n\\centering\n\\includegraphics[width=0.0025\\linewidth]{assets/a.png}\n\\end{figure}\n",
			[]string{FeatureGraphicx}},
		{"bullets", []ast.Node{bullets(li("a"), li("b"))}, "\\begin{itemize}\n\\item a\n\\item b\n\\end{itemize}\n", nil},
		{"enumerate start", []ast.Node{ordered(5, li("e"))}, "\\begin{enumerate}\n\\setcounter{\\csname @enumctr\\endcsname}{4}\n\\item e\n\\end{enumerate}\n", nil},
		{"item bracket", []ast.Node{bullets(li("[x]"))}, "\\begin{itemize}\n\\item{}[x]\n\\end{itemize}\n", nil},
		{"table", []ast.Node{table(row(thText("H1"), thText("H2")), row(tdText("a & b"), td()))},
			"\\begin{tabularx}{\\linewidth}{XX}\n\\toprule\n{H1} & {H2} \\\\\n\\midrule\n{a \\& b} & {} \\\\\n\\bottomrule\n\\end{tabularx}\n",
			[]string{FeatureBooktabs, FeatureTabularx}},
		{"cell break", []ast.Node{table(row(td(para(nil, txt("a"), hardBreak(), txt("b")))))},
			"\\begin{tabularx}{\\linewidth}{X}\n\\toprule\n{a\\newline{}b} \\\\\n\\bottomrule\n\\end{tabularx}\n",
			[]string{FeatureBooktabs, FeatureTabularx}},
		{"cell literal backslashes", []ast.Node{table(row(tdText(`\\ & \`)))},
			"\\begin{tabularx}{\\linewidth}{X}\n\\toprule\n{\\textbackslash{}\\textbackslash{} \\& \\textbackslash{}} \\\\\n\\bottomrule\n\\end{tabularx}\n",
			[]string{FeatureBooktabs, FeatureTabularx}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			body, fs, err := EmitDocument(nodeDoc(c.blocks...), EmitOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if body != c.want {
				t.Errorf("body\n got %q\nwant %q", body, c.want)
			}
			want := c.fs
			if want == nil {
				want = []string{}
			}
			if got := fs.Sorted(); !slices.Equal(got, want) {
				t.Errorf("features = %v, want %v", got, want)
			}
		})
	}
}

// FeatureSet holds graphicx, booktabs and tabularx exactly when the body
// uses \includegraphics or a table, nested or not.
func TestEmitDocument_FeatureSetExact(t *testing.T) {
	cases := []struct {
		name   string
		blocks []ast.Node
		want   []string
	}{
		{"plain", []ast.Node{para(nil, txt("x")), sceneBreak("line"), bullets(li("a"))}, []string{}},
		{"nested image", []ast.Node{quote(nil, bullets(item(para(nil, txt("x")), img("assets/a.png", "c", nil, nil))))}, []string{FeatureGraphicx}},
		{"nested table", []ast.Node{container(nil, table(row(tdText("x"))))}, []string{FeatureBooktabs, FeatureTabularx}},
		{"footnote marks", []ast.Node{para(nil, txt("x"), fnote(txt("u", under), txt("c", span(nil, "#112233", nil))))}, []string{FeatureUlem, FeatureXcolor}},
		{"footnote link in table", []ast.Node{table(row(td(para(nil, txt("x"), fnote(txt("l", link("https://a.b")))))))}, []string{FeatureBooktabs, FeatureHyperref, FeatureTabularx}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, fs, err := EmitDocument(nodeDoc(c.blocks...), EmitOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got := fs.Sorted(); !slices.Equal(got, c.want) {
				t.Errorf("features = %v, want %v", got, c.want)
			}
		})
	}
}

func TestAssetPathTeX(t *testing.T) {
	ok := []string{"assets/a.png", "assets/my fig_1.png", "assets/sub/ação.png", "assets/a.b.c.pdf", "assets/-x.jpg"}
	for _, p := range ok {
		if got, err := assetPathTeX(p); err != nil || got != p {
			t.Errorf("assetPathTeX(%q) = %q, %v", p, got, err)
		}
	}
	bad := []string{
		"", "a.png", "/etc/passwd", "/assets/a.png", "C:/assets/a.png", "//host/assets/a.png",
		"assets/../secret.png", "assets/sub/../../x.png", "assets/./a.png", "assets/", "assets//a.png", "assets/a/",
		"./assets/a.png", "../assets/a.png", `assets\a.png`, "assets/a#1.png", "assets/50%.png", "assets/a~b.png",
		"assets/a^b.png", "assets/a$b.png", "assets/a&b.png", "assets/{a}.png", `assets/a"b.png`,
		"assets/a\nb.png", "assets/a\x00.png", "assets/a\u0085.png", "assets/\xff.png", "ASSETS/a.png",
	}
	for _, p := range bad {
		if _, err := assetPathTeX(p); !errors.Is(err, ErrInvalidAssetPath) {
			t.Errorf("assetPathTeX(%q) err = %v, want ErrInvalidAssetPath", p, err)
		}
	}
}

func TestEmitDocument_Errors(t *testing.T) {
	cases := []struct {
		name     string
		blocks   []ast.Node
		sentinel error
		attr     string
		path     string
	}{
		{"footnote in footnote", []ast.Node{para(nil, txt("a"), fnote(txt("b"), fnote(txt("c"))))}, ErrUnsupportedNode, "", "content[0]"},
		{"unknown ornament", []ast.Node{para(nil), sceneBreak("stars")}, ErrInvalidBlockAttr, "ornament", "content[1]"},
		{"ornament not string", []ast.Node{sceneBreak(3)}, ErrInvalidBlockAttr, "ornament", "content[0]"},
		{"asset traversal", []ast.Node{img("assets/../x.png", nil, nil, nil)}, ErrInvalidBlockAttr, "assetPath", "content[0]"},
		{"asset absolute", []ast.Node{img("/abs/x.png", nil, nil, nil)}, ErrInvalidBlockAttr, "assetPath", "content[0]"},
		{"asset missing", []ast.Node{{Type: ast.NodeBookImage}}, ErrInvalidBlockAttr, "assetPath", "content[0]"},
		{"asset not string", []ast.Node{{Type: ast.NodeBookImage, Attrs: attrs{"assetPath": 1}}}, ErrInvalidBlockAttr, "assetPath", "content[0]"},
		{"width 0", []ast.Node{img("assets/a.png", nil, 0, nil)}, ErrInvalidBlockAttr, "widthPercent", "content[0]"},
		{"width 101", []ast.Node{img("assets/a.png", nil, 101, nil)}, ErrInvalidBlockAttr, "widthPercent", "content[0]"},
		{"width negative", []ast.Node{img("assets/a.png", nil, -5, nil)}, ErrInvalidBlockAttr, "widthPercent", "content[0]"},
		{"width string", []ast.Node{img("assets/a.png", nil, "50", nil)}, ErrInvalidBlockAttr, "widthPercent", "content[0]"},
		{"width rounds to 0", []ast.Node{img("assets/a.png", nil, 0.001, nil)}, ErrInvalidBlockAttr, "widthPercent", "content[0]"},
		{"caption not string", []ast.Node{img("assets/a.png", 3, nil, nil)}, ErrInvalidBlockAttr, "caption", "content[0]"},
		{"image anchor empty", []ast.Node{img("assets/a.png", nil, nil, "")}, ErrInvalidBlockAttr, ast.AttrAnchorID, "content[0]"},
		{"empty list", []ast.Node{bullets()}, ErrUnsupportedBlock, "", "content[0]"},
		{"list child not item", []ast.Node{bullets(para(nil, txt("x")))}, ErrUnsupportedBlock, "", "content[0].content[0]"},
		{"start not int", []ast.Node{ordered("3", li("a"))}, ErrInvalidBlockAttr, "start", "content[0]"},
		{"bad mark in item", []ast.Node{para(nil), bullets(li("a"), item(para(nil, txt("x", mk("blink")))))}, ErrInvalidMark, "", "content[1].content[1].content[0]"},
		{"empty table", []ast.Node{table()}, ErrUnsupportedBlock, "", "content[0]"},
		{"empty row", []ast.Node{table(row())}, ErrUnsupportedBlock, "", "content[0].content[0]"},
		{"row child not cell", []ast.Node{table(row(para(nil)))}, ErrUnsupportedBlock, "", "content[0].content[0].content[0]"},
		{"table child not row", []ast.Node{table(tdText("x"))}, ErrUnsupportedBlock, "", "content[0].content[0]"},
		{"colspan", []ast.Node{table(row(ast.Node{Type: ast.NodeTableCell, Attrs: attrs{"colspan": 2}}))}, ErrInvalidBlockAttr, "colspan", "content[0].content[0].content[0]"},
		{"rowspan", []ast.Node{table(row(ast.Node{Type: ast.NodeTableHeader, Attrs: attrs{"rowspan": 3.0}}))}, ErrInvalidBlockAttr, "rowspan", "content[0].content[0].content[0]"},
		{"image in cell", []ast.Node{table(row(td(bullets(item(para(nil), img("assets/a.png", nil, nil, nil))))))}, ErrUnsupportedBlock, "", "content[0].content[0].content[0].content[0].content[0].content[1]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			body, fs, err := EmitDocument(nodeDoc(c.blocks...), EmitOptions{})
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
			if body != "" || fs != nil {
				t.Errorf("partial output on error: %q %v", body, fs)
			}
		})
	}
}

func TestEmitDocument_InvalidInput(t *testing.T) {
	t.Parallel()
	for _, off := range []int{-1, 6} {
		if _, _, err := EmitDocument(nodeDoc(), EmitOptions{BaseHeadingOffset: off}); !errors.Is(err, ErrInvalidOptions) {
			t.Errorf("offset %d: err = %v", off, err)
		}
	}
	bad := ast.NodeDocument{Doc: para(nil)}
	if _, _, err := EmitDocument(bad, EmitOptions{}); !errors.Is(err, ErrUnsupportedBlock) {
		t.Errorf("root paragraph: err = %v", err)
	}
	body, fs, err := EmitDocument(nodeDoc(), EmitOptions{})
	if err != nil || body != "" || fs == nil || len(fs) != 0 {
		t.Errorf("empty doc = %q %v %v", body, fs, err)
	}
}

// Every offset moves chapter/section/subsection and heading levels down, capped at 6.
func TestEmitDocument_HeadingOffset(t *testing.T) {
	t.Parallel()
	for off := 0; off <= maxHeadingOffset; off++ {
		body, _, err := EmitDocument(nodeDoc(
			para(toc("chapter", false), txt("C")),
			para(toc("section", false), txt("S")),
			head(3, nil, txt("H")),
		), EmitOptions{BaseHeadingOffset: off})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			`\` + sectionByLevel[min(1+off, 6)] + `*{C}`,
			`\` + sectionByLevel[min(2+off, 6)] + `*{S}`,
			`\` + sectionByLevel[min(3+off, 6)] + `*{H}`,
		}
		if got := strings.Split(strings.TrimSpace(body), "\n\n"); !slices.Equal(got, want) {
			t.Errorf("offset %d: got %q, want %q", off, got, want)
		}
	}
}

func TestEmitDocument_DoesNotMutateInput(t *testing.T) {
	t.Parallel()
	build := func() ast.NodeDocument {
		var blocks []ast.Node
		for _, c := range extraCases() {
			blocks = append(blocks, c.blocks...)
		}
		return nodeDoc(blocks...)
	}
	doc := build()
	if _, _, err := EmitDocument(doc, EmitOptions{BaseHeadingOffset: 2}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(doc, build()) {
		t.Error("EmitDocument modified its input")
	}
}

func TestEmitDocument_Deterministic(t *testing.T) {
	t.Parallel()
	doc := loadSpec02(t)
	first, ffs, err := EmitDocument(doc, EmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		again, fs, err := EmitDocument(doc, EmitOptions{})
		if err != nil || again != first || !reflect.DeepEqual(fs, ffs) {
			t.Fatalf("output changed between runs")
		}
	}
}

// Many documents emitted at once share no state (run with -race).
func TestEmitDocument_Concurrent(t *testing.T) {
	t.Parallel()
	doc := loadSpec02(t)
	want, _, err := EmitDocument(doc, EmitOptions{})
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 32)
	for range 32 {
		go func() {
			got, _, err := EmitDocument(doc, EmitOptions{})
			if err == nil && got != want {
				err = errors.New("concurrent output differs")
			}
			errs <- err
		}()
	}
	for range 32 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

// --- TeX smoke test -----------------------------------------------------------

// smokePreamble is the real core preamble for a body using every feature:
// the EmitByEngine strings of the solver catalog for xcolor, graphicx,
// booktabs, tabularx, ulem, luz_macros and hyperref, in catalog weight order.
func smokePreamble(t *testing.T, engine string) string {
	t.Helper()
	ids := []string{solver.CoreXcolor, solver.CoreGraphicx, solver.CoreBooktabs, solver.CoreTabularx, solver.CoreUlem, solver.CoreLuzMacros, solver.CoreHyperref}
	byID := map[string]solver.PreambleOption{}
	for _, o := range solver.CoreOptionsB() {
		byID[o.ID] = o
	}
	var b strings.Builder
	b.WriteString("\\documentclass{book}\n")
	for _, id := range ids {
		o, ok := byID[id]
		if !ok {
			t.Fatalf("catalog has no %s", id)
		}
		s, ok := o.EmitByEngine[engine]
		if !ok {
			s = o.EmitByEngine[solver.EmitFallbackEngine]
		}
		b.WriteString(s + "\n")
	}
	return b.String()
}

var includeGraphicsRE = regexp.MustCompile(`\\includegraphics\[[^]]*\]\{([^}]*)\}`)

// TestExtraGoldens_TeXSmoke compiles every testdata/extra golden in a book
// document whose preamble is the real core catalog. Opt-in:
//
//	LUZ_TEX_SMOKE=1 go test -run TeXSmoke ./internal/compiler/texgen/
func TestExtraGoldens_TeXSmoke(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to compile the goldens with lualatex")
	}
	bin, err := exec.LookPath("lualatex")
	if err != nil {
		t.Skip("lualatex not installed")
	}
	goldens, err := filepath.Glob(filepath.Join("testdata", "extra", "*.golden"))
	if err != nil || len(goldens) == 0 {
		t.Fatalf("no goldens: %v", err)
	}
	preamble := smokePreamble(t, "lualatex")
	for _, g := range goldens {
		name := strings.TrimSuffix(filepath.Base(g), ".golden")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(g)
			if err != nil {
				t.Fatal(err)
			}
			body := string(raw)
			dir := t.TempDir()
			for _, m := range includeGraphicsRE.FindAllStringSubmatch(body, -1) {
				writeTestPNG(t, filepath.Join(dir, filepath.FromSlash(m[1])))
			}
			// Sectioning commands below chapter need a chapter to hang on
			// for the book class; the body is compiled as is.
			src := preamble + "\\begin{document}\n" + body + "\\end{document}\n"
			if err := os.WriteFile(filepath.Join(dir, "main.tex"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			for pass := 1; pass <= 2; pass++ {
				cmd := exec.CommandContext(ctx, bin, "-interaction=nonstopmode", "-halt-on-error", "-no-shell-escape", "main.tex")
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("lualatex pass %d: %v\n%s", pass, err, tail(string(out), 40))
				}
			}
			log, _ := os.ReadFile(filepath.Join(dir, "main.log"))
			for _, bad := range []string{"Token not allowed in a PDF string", "Undefined control sequence", "There's no line here to end"} {
				if strings.Contains(string(log), bad) {
					t.Errorf("log reports %q", bad)
				}
			}
		})
	}
}

func writeTestPNG(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for x := range 8 {
		for y := range 6 {
			img.Set(x, y, color.RGBA{R: 200, G: uint8(30 * y), B: 40, A: 255})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func tail(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
