package exporter

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/exporter/epub"
	"github.com/benyallan/luz-writer/internal/platform/ids"
	"github.com/benyallan/luz-writer/internal/preflight"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

var epNow = time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)

// epProject is the pipeline fixture with EPUB-shaped content: node one holds a chapter with an
// anchor, a TOC section, a PNG and a crossRef to node two; node two holds a chapter and a JPEG.
func epProject(t *testing.T, files map[string]string) (*wsvc.Service, string) {
	t.Helper()
	chapter := func(anchor string) map[string]any {
		return map[string]any{ast.AttrRole: ast.RoleChapter, ast.AttrIncludeInToc: true, ast.AttrAnchorID: anchor}
	}
	img := func(p string) ast.Node {
		return ast.Node{Type: ast.NodeBookImage, Attrs: map[string]any{"assetPath": p, "caption": "A dot", "widthPercent": 50}}
	}
	xref := ast.Mark{Type: ast.MarkCrossRef, Attrs: map[string]any{"targetNodeId": plNodeTwo, "targetAnchorId": "two", "displayMode": "selection"}}
	docs := map[string]ast.NodeDocument{
		plNodeOne: docN(plNodeOne, nil,
			paraN(chapter("one"), txtN("Chapter one")),
			paraN(map[string]any{ast.AttrRole: ast.RoleSection, ast.AttrIncludeInToc: true, ast.AttrAnchorID: "one-a"}, txtN("Section <A>")),
			paraN(nil, txtN("See "), txtN("chapter two", xref), txtN(".")),
			img("assets/fig/one.png"),
		),
		plNodeTwo: docN(plNodeTwo, nil,
			paraN(chapter("two"), txtN("Chapter two")),
			img("assets/photo.jpg"),
		),
		plNodeBlank: docN(plNodeBlank, nil),
	}
	pngData := string(tinyPNG(t))
	all := map[string]string{
		"assets/fig/one.png": pngData,
		"assets/photo.jpg":   "\xff\xd8\xff\xe0 fake jpeg",
		"assets/unused.png":  pngData,
	}
	for id, d := range docs {
		b, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		all["nodes/"+id+".ast.json"] = string(b)
	}
	for k, v := range files {
		all[k] = v
	}
	return plProject(t, all)
}

func epProfile(compID, pattern string) workspace.ExportProfile {
	p := plProfile(compID)
	p.TargetFormat = workspace.FormatEPUB
	p.OutputPattern = pattern
	return p
}

func epPipeline(s *wsvc.Service) Pipeline {
	return NewEPUBPipeline(EPUBDeps{Workspace: s, Now: func() time.Time { return epNow }})
}

// epubBook is an opened .epub: entries in archive order and their contents.
type epubBook struct {
	names []string
	files map[string][]byte
	first *zip.File
}

func openEPUB(t *testing.T, p string) epubBook {
	t.Helper()
	zr, err := zip.OpenReader(p)
	if err != nil {
		t.Fatalf("open epub: %v", err)
	}
	defer zr.Close()
	b := epubBook{files: map[string][]byte{}, first: zr.File[0]}
	for _, f := range zr.File {
		b.names = append(b.names, f.Name)
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		b.files[f.Name] = data
	}
	return b
}

type opfDoc struct {
	Title    string `xml:"metadata>title"`
	Ident    string `xml:"metadata>identifier"`
	Language string `xml:"metadata>language"`
	Items    []struct {
		ID         string `xml:"id,attr"`
		Href       string `xml:"href,attr"`
		MediaType  string `xml:"media-type,attr"`
		Properties string `xml:"properties,attr"`
	} `xml:"manifest>item"`
	Spine []struct {
		IDRef string `xml:"idref,attr"`
	} `xml:"spine>itemref"`
}

func (b epubBook) opf(t *testing.T) opfDoc {
	t.Helper()
	var o opfDoc
	if err := xml.Unmarshal(b.files["EPUB/content.opf"], &o); err != nil {
		t.Fatal(err)
	}
	return o
}

// navList is an ol of the nav document.
type navList struct {
	Items []struct {
		Links []struct {
			Href string `xml:"href,attr"`
			Text string `xml:",chardata"`
		} `xml:"a"`
		Lists []navList `xml:"ol"`
	} `xml:"li"`
}

// nav is the table of contents, one "title -> href" line per entry, indented by its depth.
func (b epubBook) nav(t *testing.T) string {
	t.Helper()
	var doc struct {
		Lists []navList `xml:"body>nav>ol"`
	}
	if err := xml.Unmarshal(b.files["EPUB/nav.xhtml"], &doc); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	var walk func(lists []navList, depth int)
	walk = func(lists []navList, depth int) {
		if len(lists) != 1 {
			t.Errorf("%d lists at depth %d, want one", len(lists), depth)
		}
		for _, l := range lists {
			for _, li := range l.Items {
				if len(li.Links) != 1 {
					t.Fatalf("an entry at depth %d has %d links, want one", depth, len(li.Links))
				}
				fmt.Fprintf(&out, "%s%s -> %s\n", strings.Repeat("  ", depth), li.Links[0].Text, li.Links[0].Href)
				if len(li.Lists) > 0 {
					walk(li.Lists, depth+1)
				}
			}
		}
	}
	walk(doc.Lists, 0)
	return out.String()
}

func wellFormed(t *testing.T, name string, data []byte) {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	for {
		if _, err := dec.Token(); err == io.EOF {
			return
		} else if err != nil {
			t.Fatalf("%s is not well-formed: %v\n%s", name, err, data)
		}
	}
}

func TestEPUBPipeline_MergedBook(t *testing.T) {
	s, dir := epProject(t, nil)
	var prog progressRec
	res := epPipeline(s).Run(context.Background(), epProfile(plCompMerged, "exports/{projectSlug}-{profileSlug}.epub"), prog.fn)
	if res.Err != nil {
		t.Fatalf("Run: %v (preflight %+v)", res.Err, res.Preflight.Diagnostics)
	}
	out := filepath.Join(dir, "exports", "pipeline-book-print.epub")
	if len(res.Artifacts) != 1 || res.Artifacts[0].OutputPath != out || res.Artifacts[0].PageCount != 0 {
		t.Fatalf("artifacts = %+v", res.Artifacts)
	}
	if got := prog.distinct(); !slices.Equal(got, []string{StagePreflight, StageBody, StageCopy}) {
		t.Errorf("stages = %v", got)
	}

	b := openEPUB(t, out)
	if b.first.Name != "mimetype" || b.first.Method != zip.Store {
		t.Fatalf("first entry %q method %d", b.first.Name, b.first.Method)
	}
	want := []string{"mimetype", "EPUB/sections/sec-01.xhtml", "EPUB/sections/sec-02.xhtml", "EPUB/nav.xhtml",
		"EPUB/styles/luz.css", "EPUB/assets/fig/one.png", "EPUB/assets/photo.jpg", "EPUB/content.opf", "META-INF/container.xml"}
	if !slices.Equal(b.names, want) {
		t.Fatalf("entries = %v\nwant      %v", b.names, want)
	}
	for _, name := range []string{"EPUB/sections/sec-01.xhtml", "EPUB/sections/sec-02.xhtml", "EPUB/nav.xhtml", "EPUB/content.opf"} {
		wellFormed(t, name, b.files[name])
	}

	o := b.opf(t)
	if o.Title != "Pipeline Book" || o.Language != "en" || o.Ident != "urn:uuid:"+mustUUID(t, "01JD000000000000000000000P") {
		t.Errorf("metadata = %q %q %q", o.Title, o.Language, o.Ident)
	}
	types := map[string]string{}
	ids := map[string]string{}
	for _, it := range o.Items {
		types[it.Href] = it.MediaType
		ids[it.ID] = it.Href
	}
	if types["assets/fig/one.png"] != "image/png" || types["assets/photo.jpg"] != "image/jpeg" || types["styles/luz.css"] != "text/css" {
		t.Errorf("media types = %v", types)
	}
	var spine []string
	for _, ref := range o.Spine {
		href, ok := ids[ref.IDRef]
		if !ok {
			t.Fatalf("spine item %q is not in the manifest", ref.IDRef)
		}
		spine = append(spine, href)
	}
	if !slices.Equal(spine, []string{"sections/sec-01.xhtml", "sections/sec-02.xhtml"}) {
		t.Errorf("spine = %v", spine)
	}

	// Each node's own chapter heading is its nav entry (LW-245): no "One > Chapter one".
	wantNav := "Chapter one -> sections/sec-01.xhtml#one\n" +
		"  Section <A> -> sections/sec-01.xhtml#one-a\n" +
		"Chapter two -> sections/sec-02.xhtml#two\n"
	if nav := b.nav(t); nav != wantNav {
		t.Errorf("nav =\n%s\nwant\n%s", nav, wantNav)
	}
	sec1 := string(b.files["EPUB/sections/sec-01.xhtml"])
	for _, s := range []string{`href="sec-02.xhtml#two"`, `src="../assets/fig/one.png"`, `href="../styles/luz.css"`, `lang="en"`} {
		if !strings.Contains(sec1, s) {
			t.Errorf("sec-01 lacks %s:\n%s", s, sec1)
		}
	}
}

func TestEPUBPipeline_SplitOneBookPerUnit(t *testing.T) {
	s, dir := epProject(t, nil)
	res := epPipeline(s).Run(context.Background(), epProfile(plCompSplit, "exports/{profileSlug}/{nodeSlug}.epub"), nil)
	if res.Err != nil {
		t.Fatalf("Run: %v", res.Err)
	}
	if len(res.Artifacts) != 2 {
		t.Fatalf("artifacts = %+v", res.Artifacts)
	}
	idents := map[string]bool{}
	for i, slug := range []string{"one", "two"} {
		a := res.Artifacts[i]
		if a.NodeSlug != slug || a.OutputPath != filepath.Join(dir, "exports", "print", slug+".epub") {
			t.Fatalf("artifact %d = %+v", i, a)
		}
		b := openEPUB(t, a.OutputPath)
		o := b.opf(t)
		idents[o.Ident] = true
		if !strings.HasSuffix(o.Title, ": "+strings.ToUpper(slug[:1])+slug[1:]) {
			t.Errorf("title = %q", o.Title)
		}
		if _, ok := b.files["EPUB/sections/sec-02.xhtml"]; ok {
			t.Errorf("%s holds a second section", slug)
		}
	}
	if len(idents) != 2 {
		t.Errorf("split books share an identifier: %v", idents)
	}
	// Book one holds only its own image; the crossRef to node two (another unit) is unlinked.
	b := openEPUB(t, res.Artifacts[0].OutputPath)
	if _, ok := b.files["EPUB/assets/photo.jpg"]; ok {
		t.Error("book one holds book two's image")
	}
	if strings.Contains(string(b.files["EPUB/sections/sec-01.xhtml"]), "sec-02.xhtml") {
		t.Error("crossRef to another unit is linked")
	}
}

func TestEPUBPipeline_FailuresWriteNothing(t *testing.T) {
	cases := []struct {
		name    string
		files   map[string]string
		remove  string
		profile func() workspace.ExportProfile
		want    error
		diag    string
	}{
		{"missing image blocks in preflight", nil, "assets/photo.jpg",
			func() workspace.ExportProfile { return epProfile(plCompMerged, "exports/b.epub") }, ErrPreflightBlocked, "PF-AST-004"},
		{"unsupported image type", map[string]string{"nodes/" + plNodeTwo + ".ast.json": mustDocJSON(t, docN(plNodeTwo, nil,
			paraN(map[string]any{ast.AttrAnchorID: "two"}, txtN("Two")),
			ast.Node{Type: ast.NodeBookImage, Attrs: map[string]any{"assetPath": "assets/fig.pdf"}}))}, "",
			func() workspace.ExportProfile { return epProfile(plCompMerged, "exports/b.epub") }, ErrUnsupportedImage, ""},
		{"mislabelled image in the last book", map[string]string{"assets/photo.jpg": string(tinyPNG(t))}, "",
			func() workspace.ExportProfile { return epProfile(plCompSplit, "exports/{nodeSlug}.epub") }, ErrUnsupportedImage, ""},
		{"output without .epub", nil, "",
			func() workspace.ExportProfile { return epProfile(plCompMerged, "exports/b.pdf") }, ErrInvalidProfile, ""},
		{"output inside assets", nil, "",
			func() workspace.ExportProfile { return epProfile(plCompMerged, "assets/b.epub") }, ErrInvalidProfile, ""},
		{"wrong format", nil, "",
			func() workspace.ExportProfile { return plProfile(plCompMerged) }, ErrInvalidProfile, ""},
		{"two units, one output", nil, "",
			func() workspace.ExportProfile { return epProfile(plCompSplit, "exports/same.epub") }, ErrInvalidProfile, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := tc.files
			if files == nil {
				files = map[string]string{}
			}
			files["assets/fig.pdf"] = "%PDF-1.4"
			s, dir := epProject(t, files)
			if tc.remove != "" {
				if err := os.Remove(filepath.Join(dir, filepath.FromSlash(tc.remove))); err != nil {
					t.Fatal(err)
				}
			}
			res := epPipeline(s).Run(context.Background(), tc.profile(), nil)
			if !errors.Is(res.Err, tc.want) || len(res.Artifacts) != 0 {
				t.Fatalf("Err = %v, artifacts %+v; want %v", res.Err, res.Artifacts, tc.want)
			}
			if tc.diag != "" && !hasDiag(res.Preflight, tc.diag, preflight.SeverityError) {
				t.Errorf("diagnostics = %+v", res.Preflight.Diagnostics)
			}
			if _, err := os.Lstat(filepath.Join(dir, "exports")); err == nil {
				if left := treeFiles(t, filepath.Join(dir, "exports")); len(left) != 0 {
					t.Errorf("files left in exports/: %v", left)
				}
			} else if !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
		})
	}
}

func TestEPUBPipeline_BlankUnitIsAWarning(t *testing.T) {
	s, dir := epProject(t, newNodeDoc(t))
	res := epPipeline(s).Run(context.Background(), epProfile(plCompBlank, "exports/b.epub"), nil)
	if res.Err != nil || len(res.Artifacts) != 0 {
		t.Fatalf("Err = %v, artifacts %+v", res.Err, res.Artifacts)
	}
	if !hasDiag(res.Preflight, preflight.RunnerCode, preflight.SeverityWarning) {
		t.Errorf("diagnostics = %+v", res.Preflight.Diagnostics)
	}
	if _, err := os.Lstat(filepath.Join(dir, "exports")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("exports/ created for a blank unit: %v", err)
	}
}

func TestEPUBPipeline_IgnoresThePreamble(t *testing.T) {
	// A custom preamble that would block a TeX export is irrelevant to an EPUB.
	s, _ := epProject(t, map[string]string{"preambles/custom.tex": "\\directlua{os.exit(1)}\n"})
	res := epPipeline(s).Run(context.Background(), plCustom(epProfile(plCompMerged, "exports/b.epub")), nil)
	if res.Err != nil || len(res.Artifacts) != 1 {
		t.Fatalf("Err = %v, artifacts %+v, diagnostics %+v", res.Err, res.Artifacts, res.Preflight.Diagnostics)
	}
}

func TestEPUBPipeline_ReplacesAnEarlierExport(t *testing.T) {
	s, dir := epProject(t, nil)
	p := epProfile(plCompMerged, "exports/b.epub")
	for range 2 {
		if res := epPipeline(s).Run(context.Background(), p, nil); res.Err != nil {
			t.Fatal(res.Err)
		}
	}
	if got := treeFiles(t, filepath.Join(dir, "exports")); !slices.Equal(got, []string{"b.epub"}) {
		t.Errorf("exports/ = %v", got)
	}
}

func TestEPUBPipeline_CancelledWritesNothing(t *testing.T) {
	s, dir := epProject(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := epPipeline(s).Run(ctx, epProfile(plCompMerged, "exports/b.epub"), nil)
	if !errors.Is(res.Err, context.Canceled) {
		t.Fatalf("Err = %v", res.Err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "exports")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("exports/ created: %v", err)
	}
}

// ctxAfterStaging is cancelled once a file is in dir, that is, once the first book is staged.
type ctxAfterStaging struct {
	context.Context
	dir string
}

func (c ctxAfterStaging) Err() error {
	if entries, _ := os.ReadDir(c.dir); len(entries) > 0 {
		return context.Canceled
	}
	return nil
}

func TestEPUBPipeline_CancelledAfterStaging(t *testing.T) {
	t.Run("before the next book is built", func(t *testing.T) {
		// The second book cannot be built, so building it would give another error.
		s, dir := epProject(t, map[string]string{"assets/photo.jpg": string(tinyPNG(t))})
		exports := filepath.Join(dir, "exports")
		res := epPipeline(s).Run(ctxAfterStaging{context.Background(), exports}, epProfile(plCompSplit, "exports/{nodeSlug}.epub"), nil)
		if !errors.Is(res.Err, context.Canceled) || len(res.Artifacts) != 0 {
			t.Fatalf("Err = %v, artifacts %+v", res.Err, res.Artifacts)
		}
		if left := treeFiles(t, exports); len(left) != 0 {
			t.Errorf("files left in exports/: %v", left)
		}
	})
	t.Run("before the books are put in place", func(t *testing.T) {
		s, dir := epProject(t, nil)
		exports := filepath.Join(dir, "exports")
		res := epPipeline(s).Run(ctxAfterStaging{context.Background(), exports}, epProfile(plCompMerged, "exports/b.epub"), nil)
		if !errors.Is(res.Err, context.Canceled) || len(res.Artifacts) != 0 {
			t.Fatalf("Err = %v, artifacts %+v", res.Err, res.Artifacts)
		}
		if left := treeFiles(t, exports); len(left) != 0 {
			t.Errorf("files left in exports/: %v", left)
		}
	})
}

func TestReadAsset_Limits(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "folder.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int64{"cap.png": maxEPUBAsset, "over.png": maxEPUBAsset + 1} {
		writeTestFile(t, filepath.Join(dir, name), "")
		if err := os.Truncate(filepath.Join(dir, name), size); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if data, err := readAsset(root, "cap.png"); err != nil || len(data) != maxEPUBAsset {
		t.Errorf("an image of exactly the limit: %d bytes, err %v", len(data), err)
	}
	for name, want := range map[string]string{"folder.png": "not a regular file", "over.png": "larger than 64 MiB"} {
		if data, err := readAsset(root, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %d bytes, err %v; want %q", name, len(data), err, want)
		}
	}
}

func mustDocJSON(t *testing.T, d ast.NodeDocument) string {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEPUBPipeline_TwoUnitsOnOneOutputAreRefused(t *testing.T) {
	// A split selection listing one node twice yields two units with one slug (LW-128 will
	// reject such selections); the two books must not overwrite each other.
	s, dir := epProject(t, nil)
	twice := func(m workspace.ProjectManifest, id string) ([]wsvc.ResolvedUnit, error) {
		units, err := wsvc.ResolveComposition(m, id)
		if err != nil || len(units) == 0 {
			return units, err
		}
		return []wsvc.ResolvedUnit{units[0], units[0]}, nil
	}
	pl := NewEPUBPipeline(EPUBDeps{Workspace: s, Compositions: twice, Now: func() time.Time { return epNow }})
	res := pl.Run(context.Background(), epProfile(plCompSplit, "exports/{nodeSlug}.epub"), nil)
	if !errors.Is(res.Err, ErrInvalidProfile) || len(res.Artifacts) != 0 {
		t.Fatalf("Err = %v, artifacts %+v", res.Err, res.Artifacts)
	}
	if _, err := os.Lstat(filepath.Join(dir, "exports")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("exports/ created: %v", err)
	}
}

func TestSectionEntry_MergesOnlyALeadingSectioningHeading(t *testing.T) {
	toc := func(attrs map[string]any, text string) ast.Node {
		a := map[string]any{ast.AttrIncludeInToc: true}
		for k, v := range attrs {
			a[k] = v
		}
		return paraN(a, txtN(text))
	}
	render := func(e epub.NavEntry) string {
		var b strings.Builder
		var walk func(epub.NavEntry, int)
		walk = func(e epub.NavEntry, d int) {
			fmt.Fprintf(&b, "%s%s -> %s\n", strings.Repeat("  ", d), e.Title, e.Href)
			for _, c := range e.Children {
				walk(c, d+1)
			}
		}
		walk(e, 0)
		return b.String()
	}
	cases := []struct {
		name   string
		blocks []ast.Node
		want   string
	}{
		{"no toc blocks keeps the node", []ast.Node{paraN(nil, txtN("text"))},
			"Node -> s.xhtml\n"},
		{"leading chapter becomes the node, later chapter a child", []ast.Node{
			toc(map[string]any{ast.AttrRole: ast.RoleChapter, ast.AttrAnchorID: "c1"}, "First"),
			toc(map[string]any{ast.AttrRole: ast.RoleSection, ast.AttrAnchorID: "s1"}, "Sub"),
			toc(map[string]any{ast.AttrRole: ast.RoleChapter, ast.AttrAnchorID: "c2"}, "Second"),
		}, "First -> s.xhtml#c1\n  Sub -> s.xhtml#s1\n  Second -> s.xhtml#c2\n"},
		{"leading tocLevel block is not a heading", []ast.Node{
			toc(map[string]any{ast.AttrTocLevel: 1, ast.AttrAnchorID: "e"}, "Epigraph"),
			toc(map[string]any{ast.AttrRole: ast.RoleChapter, ast.AttrAnchorID: "c"}, "Chapter"),
		}, "Node -> s.xhtml\n  Epigraph -> s.xhtml#e\n  Chapter -> s.xhtml#c\n"},
		{"leading subsection before a chapter keeps the node", []ast.Node{
			toc(map[string]any{ast.AttrRole: ast.RoleSubsection, ast.AttrAnchorID: "u"}, "Sub"),
			toc(map[string]any{ast.AttrRole: ast.RoleChapter, ast.AttrAnchorID: "c"}, "Chap"),
			toc(map[string]any{ast.AttrRole: ast.RoleSection, ast.AttrAnchorID: "s"}, "Sec"),
		}, "Node -> s.xhtml\n  Sub -> s.xhtml#u\n  Chap -> s.xhtml#c\n    Sec -> s.xhtml#s\n"},
		{"leading section with a later section merges", []ast.Node{
			toc(map[string]any{ast.AttrRole: ast.RoleSection, ast.AttrAnchorID: "a"}, "A"),
			toc(map[string]any{ast.AttrRole: ast.RoleSection, ast.AttrAnchorID: "b"}, "B"),
		}, "A -> s.xhtml#a\n  B -> s.xhtml#b\n"},
		{"blocks inside a blockquote or a container are listed", []ast.Node{
			toc(map[string]any{ast.AttrRole: ast.RoleChapter, ast.AttrAnchorID: "c"}, "Chap"),
			{Type: ast.NodeBlockquote, Content: []ast.Node{
				toc(map[string]any{ast.AttrRole: ast.RoleSection, ast.AttrAnchorID: "q"}, "Quoted"),
				{Type: ast.NodeSemanticContainer, Content: []ast.Node{
					toc(map[string]any{ast.AttrRole: ast.RoleSubsection, ast.AttrAnchorID: "k"}, "Contained"),
				}},
			}},
		}, "Chap -> s.xhtml#c\n  Quoted -> s.xhtml#q\n    Contained -> s.xhtml#k\n"},
		{"the role gives the level, not tocLevel", []ast.Node{
			toc(map[string]any{ast.AttrRole: ast.RoleChapter, ast.AttrTocLevel: 3, ast.AttrAnchorID: "c"}, "Chap"),
			toc(map[string]any{ast.AttrRole: ast.RoleSubsection, ast.AttrTocLevel: 1, ast.AttrAnchorID: "u"}, "Sub"),
			toc(map[string]any{ast.AttrRole: ast.RoleSection, ast.AttrTocLevel: 2, ast.AttrAnchorID: "s"}, "Sec"),
			toc(map[string]any{ast.AttrTocLevel: 3, ast.AttrAnchorID: "e"}, "Epigraph"),
		}, "Chap -> s.xhtml#c\n  Sub -> s.xhtml#u\n  Sec -> s.xhtml#s\n    Epigraph -> s.xhtml#e\n"},
		{"heading without anchor links the section", []ast.Node{
			toc(map[string]any{ast.AttrRole: ast.RoleSection}, "Plain"),
		}, "Plain -> s.xhtml\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := render(sectionEntry("Node", "s.xhtml", tc.blocks)); got != tc.want {
				t.Errorf("got\n%swant\n%s", got, tc.want)
			}
		})
	}
}

func mustUUID(t *testing.T, id string) string {
	t.Helper()
	u, err := ids.UUID(id)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// LW-252: an EPUB section gets the same heading shift as the PDF: a chapter node under a
// chapter node renders its chapter as h2, a section under a chapter stays h2, and a sibling
// chapter returns to h1. The same book checks the nesting of the nav and the language fallback.
func TestBuildEPUB_ChildNodes(t *testing.T) {
	ids := []string{"01JD0000000000000000000N01", "01JD0000000000000000000N02", "01JD0000000000000000000N03", "01JD0000000000000000000N04"}
	roles := []string{ast.RoleChapter, ast.RoleChapter, ast.RoleSection, ast.RoleChapter}
	u := wsvc.ResolvedUnit{Depths: []int{0, 1, 1, 0}}
	docs := map[string]ast.NodeDocument{}
	for i, id := range ids {
		u.Nodes = append(u.Nodes, workspace.NodeItem{ID: id, Title: "n" + id[len(id)-1:]})
		d := ast.NewEmptyDocument(id)
		d.Doc.Content = []ast.Node{paraN(map[string]any{ast.AttrRole: roles[i]}, txtN("T"+id[len(id)-1:]))}
		docs[id] = d
	}
	m := workspace.ProjectManifest{ProjectID: "01JD000000000000000000000P", Title: "B", DefaultLanguage: " "}
	data, err := buildEPUB(nil, m, u, docs, nil, time.Unix(0, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "b.epub")
	if err := os.WriteFile(f, data, 0o600); err != nil {
		t.Fatal(err)
	}
	b := openEPUB(t, f)
	for sec, want := range map[string]string{"01": "<h1>T1</h1>", "02": "<h2>T2</h2>", "03": "<h2>T3</h2>", "04": "<h1>T4</h1>"} {
		if got := b.files["EPUB/sections/sec-"+sec+".xhtml"]; !bytes.Contains(got, []byte(want)) {
			t.Errorf("sec-%s: want %s in\n%s", sec, want, got)
		}
	}
	// The nav follows the node tree: siblings stay on one level.
	wantNav := "n1 -> sections/sec-01.xhtml\n  n2 -> sections/sec-02.xhtml\n  n3 -> sections/sec-03.xhtml\nn4 -> sections/sec-04.xhtml\n"
	if nav := b.nav(t); nav != wantNav {
		t.Errorf("nav =\n%s\nwant\n%s", nav, wantNav)
	}
	if got := b.opf(t).Language; got != "und" {
		t.Errorf("language of a book without one = %q, want und", got)
	}
}
