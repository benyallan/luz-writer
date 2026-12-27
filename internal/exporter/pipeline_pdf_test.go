package exporter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/platform/ids"
	"github.com/benyallan/luz-writer/internal/preflight"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// Ids of the pipeline fixture project.
const (
	plNodeOne   = "01JD000000000000000000000B"
	plNodeTwo   = "01JD000000000000000000000C"
	plNodeGroup = "01JD000000000000000000000D" // a group with no content
	plNodeBlank = "01JD000000000000000000000E" // content node with an empty document

	plCompMerged     = "01JD0000000000000000000010" // merged: one, two
	plCompSplit      = "01JD0000000000000000000011" // split: one, two
	plCompSplitEmpty = "01JD0000000000000000000012" // split: one, the empty group
	plCompEmpty      = "01JD0000000000000000000013" // merged: the empty group
	plCompBlank      = "01JD0000000000000000000014" // merged: the blank node
	plCompSplitBlank = "01JD0000000000000000000015" // split: one, the blank node

	plProfileID = "01JD0000000000000000000020"
)

const plManifest = `{
  "schemaVersion": "1.0.0",
  "projectId": "01JD000000000000000000000P",
  "title": "Pipeline Book",
  "authors": [],
  "defaultLanguage": "en",
  "engineConfig": {"defaultEngine": "lualatex", "preambleOptions": {}, "customPreambleFile": null},
  "tree": [
    {"id": "01JD000000000000000000000B", "title": "One", "slug": "one", "hasContent": true, "excludeFromDefaultBuild": false, "children": []},
    {"id": "01JD000000000000000000000C", "title": "Two", "slug": "two", "hasContent": true, "excludeFromDefaultBuild": false, "children": []},
    {"id": "01JD000000000000000000000D", "title": "Group", "slug": "group", "hasContent": false, "excludeFromDefaultBuild": false, "children": []},
    {"id": "01JD000000000000000000000E", "title": "Blank", "slug": "blank", "hasContent": true, "excludeFromDefaultBuild": false, "children": []}
  ],
  "compositions": [
    {"id": "01JD0000000000000000000010", "name": "Merged", "mode": "merged",
     "selection": {"strategy": "explicit", "nodeIds": ["01JD000000000000000000000B", "01JD000000000000000000000C"], "respectExcludeFlag": false}},
    {"id": "01JD0000000000000000000011", "name": "Split", "mode": "split_per_node",
     "selection": {"strategy": "explicit", "nodeIds": ["01JD000000000000000000000B", "01JD000000000000000000000C"], "respectExcludeFlag": false}},
    {"id": "01JD0000000000000000000012", "name": "Split with empty", "mode": "split_per_node",
     "selection": {"strategy": "explicit", "nodeIds": ["01JD000000000000000000000B", "01JD000000000000000000000D"], "respectExcludeFlag": false}},
    {"id": "01JD0000000000000000000013", "name": "Empty", "mode": "merged",
     "selection": {"strategy": "explicit", "nodeIds": ["01JD000000000000000000000D"], "respectExcludeFlag": false}},
    {"id": "01JD0000000000000000000014", "name": "Blank", "mode": "merged",
     "selection": {"strategy": "explicit", "nodeIds": ["01JD000000000000000000000E"], "respectExcludeFlag": false}},
    {"id": "01JD0000000000000000000015", "name": "Split with blank", "mode": "split_per_node",
     "selection": {"strategy": "explicit", "nodeIds": ["01JD000000000000000000000B", "01JD000000000000000000000E"], "respectExcludeFlag": false}}
  ],
  "exportProfiles": []
}`

// plCustomPreamble is a clean custom preamble (no \documentclass, D-37).
const plCustomPreamble = "\\usepackage{xcolor}\n\\newcommand{\\luzpipeline}{x}\n"

// plProject writes the fixture project, with files (slash paths) on top, and opens it.
func plProject(t *testing.T, files map[string]string) (*wsvc.Service, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "book")
	chapter := map[string]any{ast.AttrRole: ast.RoleChapter}
	docs := map[string]ast.NodeDocument{
		plNodeOne: docN(plNodeOne, nil,
			paraN(chapter, txtN("Chapter one")),
			paraN(nil, txtN("The first chapter has some text.")),
		),
		plNodeTwo: docN(plNodeTwo, nil,
			paraN(chapter, txtN("Chapter two")),
			paraN(nil, txtN("The second chapter has some more text.")),
		),
		plNodeBlank: docN(plNodeBlank, nil),
	}
	all := map[string]string{"project.luz.json": plManifest, "preambles/custom.tex": plCustomPreamble}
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
	for name, data := range all {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, p, data)
	}
	s := wsvc.NewService(nil, nil)
	if _, err := s.Open(dir); err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

// plProfile is a lualatex pdf profile of the fixture.
func plProfile(compID string) workspace.ExportProfile {
	p := workspace.NewDefaultPDFProfile(plProfileID, "Print", "print", compID)
	p.OutputPattern = "exports/{projectSlug}-{profileSlug}.pdf"
	return p
}

func plSplit(p workspace.ExportProfile) workspace.ExportProfile {
	p.OutputPattern = "exports/{profileSlug}/{nodeSlug}.pdf"
	return p
}

func plCustom(p workspace.ExportProfile) workspace.ExportProfile {
	p.PreambleSource = workspace.PreambleSourceCustomFile
	p.CustomPreamblePath = "preambles/custom.tex"
	return p
}

// texCallRec is one call of the fake TeX runner.
type texCallRec struct {
	binary, main string
	opts         TexRunOptions
}

// fakeTex plays RunTex: it records the call and writes <stem>.pdf into the workspace, unless
// fail returns an error for that main file.
type fakeTex struct {
	mu    sync.Mutex
	calls []texCallRec
	pdf   string
	fail  func(main string) (TexRunResult, error)
	seen  func(ws *BuildWorkspace) // looks at the build directory of each run
}

func (f *fakeTex) run(_ context.Context, _ engines.CommandRunner, binary string, ws *BuildWorkspace, main string, opts TexRunOptions) (TexRunResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, texCallRec{binary: binary, main: main, opts: opts})
	f.mu.Unlock()
	if f.seen != nil {
		f.seen(ws)
	}
	if f.fail != nil {
		if res, err := f.fail(main); err != nil {
			return res, err
		}
	}
	name := strings.TrimSuffix(main, ".tex") + ".pdf"
	data := f.pdf
	if data == "" {
		data = fakePDF
	}
	if err := ws.WriteFile(name, []byte(data)); err != nil {
		return TexRunResult{}, err
	}
	return TexRunResult{PDFPath: filepath.Join(ws.Dir, name), Passes: 1}, nil
}

func (f *fakeTex) mains() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = c.main
	}
	return out
}

// progressRec records progress callbacks.
type progressRec struct {
	mu     sync.Mutex
	stages []string
	pcts   []int
}

func (r *progressRec) fn(stage string, pct int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stages = append(r.stages, stage)
	r.pcts = append(r.pcts, pct)
}

// distinct returns the stages without consecutive repeats.
func (r *progressRec) distinct() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Compact(slices.Clone(r.stages))
}

// plPipeline builds a pdf pipeline on s with a fake TeX runner and a fake page counter
// returning pages.
func plPipeline(t *testing.T, s *wsvc.Service, tex *fakeTex, pages int) *pdfPipeline {
	t.Helper()
	pp := NewPDFPipeline(PDFDeps{
		Workspace:    s,
		Solver:       coreSolver(t),
		Runner:       &fakeTexRunner{},
		EngineBinary: func(context.Context, string) (string, error) { return fakeBinary, nil },
		Now:          func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) },
	}).(*pdfPipeline)
	pp.runTex = tex.run
	pp.countPages = func(r io.ReaderAt, size int64) (int, error) {
		head := make([]byte, 5)
		if _, err := r.ReadAt(head, 0); err != nil || string(head) != "%PDF-" || size <= 0 {
			return 0, errors.New("counter did not get the PDF")
		}
		return pages, nil
	}
	return pp
}

// buildEntries lists <dir>/build.
func buildEntries(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(dir, "build"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func hasDiag(rep preflight.Report, code string, sev preflight.DiagnosticSeverity) bool {
	return slices.ContainsFunc(rep.Diagnostics, func(d preflight.PreFlightDiagnostic) bool {
		return d.RuleCode == code && d.Severity == sev
	})
}

// --- fakes -------------------------------------------------------------------

func TestPDFPipeline_HappyPathMerged(t *testing.T) {
	s, dir := plProject(t, nil)
	tex := &fakeTex{}
	pp := plPipeline(t, s, tex, 7)
	var prog progressRec

	res := pp.Run(context.Background(), plProfile(plCompMerged), prog.fn)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if res.ProfileID != plProfileID || res.Preflight.ProfileID != plProfileID || res.Preflight.Blocked {
		t.Errorf("result ids/preflight = %q %+v", res.ProfileID, res.Preflight)
	}
	want := filepath.Join(dir, "exports", "pipeline-book-print.pdf")
	if len(res.Artifacts) != 1 {
		t.Fatalf("artifacts = %+v, want 1", res.Artifacts)
	}
	a := res.Artifacts[0]
	if a.OutputPath != want || a.PageCount != 7 || a.NodeSlug != "" || a.DurationMs < 0 {
		t.Errorf("artifact = %+v, want %s with 7 pages", a, want)
	}
	if got := readFile(t, want); got != fakePDF {
		t.Errorf("output = %q, want the PDF the engine wrote", got)
	}
	if got := tex.mains(); !slices.Equal(got, []string{"main.tex"}) {
		t.Errorf("tex runs = %v, want [main.tex]", got)
	}
	c := tex.calls[0]
	if c.binary != fakeBinary || c.opts.HasCustomTeX {
		t.Errorf("tex call = %+v, want the engine binary and no custom TeX", c)
	}
	if got, want := prog.distinct(), []string{StagePreflight, StagePreamble, StageBody, StageTex, StageMetrics, StageCopy}; !slices.Equal(got, want) {
		t.Errorf("stages = %v, want %v", got, want)
	}
	if !slices.IsSorted(prog.pcts) || prog.pcts[0] != 0 || prog.pcts[len(prog.pcts)-1] != 100 {
		t.Errorf("percentages = %v, want non-decreasing 0..100", prog.pcts)
	}
	if ents := buildEntries(t, dir); len(ents) != 0 {
		t.Errorf("build dir not cleaned on success: %v", ents)
	}
	// No temp file of the atomic copy is left next to the output.
	if ents, _ := os.ReadDir(filepath.Join(dir, "exports")); len(ents) != 1 {
		t.Errorf("exports = %v, want only the PDF", ents)
	}
}

func TestPDFPipeline_SplitPerNodeOneArtifactPerUnit(t *testing.T) {
	s, dir := plProject(t, nil)
	tex := &fakeTex{}
	res := plPipeline(t, s, tex, 3).Run(context.Background(), plSplit(plProfile(plCompSplit)), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if got := tex.mains(); !slices.Equal(got, []string{"main-one.tex", "main-two.tex"}) {
		t.Errorf("tex runs = %v", got)
	}
	if len(res.Artifacts) != 2 {
		t.Fatalf("artifacts = %+v, want 2", res.Artifacts)
	}
	for i, slug := range []string{"one", "two"} {
		a := res.Artifacts[i]
		want := filepath.Join(dir, "exports", "print", slug+".pdf")
		if a.NodeSlug != slug || a.OutputPath != want || a.PageCount != 3 {
			t.Errorf("artifact %d = %+v, want %s", i, a, want)
		}
		if readFile(t, want) != fakePDF {
			t.Errorf("%s has the wrong content", want)
		}
	}
}

func TestPDFPipeline_EmptyUnitsAreSkippedWithAWarning(t *testing.T) {
	s, dir := plProject(t, nil)
	tex := &fakeTex{}
	res := plPipeline(t, s, tex, 1).Run(context.Background(), plSplit(plProfile(plCompSplitEmpty)), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if !hasDiag(res.Preflight, preflight.RunnerCode, preflight.SeverityWarning) {
		t.Errorf("no PF-RUN-000 warning: %+v", res.Preflight.Diagnostics)
	}
	if got := tex.mains(); !slices.Equal(got, []string{"main-one.tex"}) {
		t.Errorf("tex runs = %v, want only the unit with content", got)
	}
	if len(res.Artifacts) != 1 || res.Artifacts[0].NodeSlug != "one" {
		t.Errorf("artifacts = %+v", res.Artifacts)
	}

	// A composition with only empty units: nothing to build, no error, no build dir.
	tex2 := &fakeTex{}
	res = plPipeline(t, s, tex2, 1).Run(context.Background(), plProfile(plCompEmpty), nil)
	if res.Err != nil || len(res.Artifacts) != 0 || len(tex2.calls) != 0 {
		t.Errorf("empty composition: err %v, artifacts %+v, tex calls %d", res.Err, res.Artifacts, len(tex2.calls))
	}
	if !hasDiag(res.Preflight, preflight.RunnerCode, preflight.SeverityWarning) {
		t.Errorf("no PF-RUN-000 warning: %+v", res.Preflight.Diagnostics)
	}
	if ents := buildEntries(t, dir); len(ents) != 0 {
		t.Errorf("build entries = %v", ents)
	}
}

func TestPDFPipeline_NoPagesUnitIsAWarning(t *testing.T) {
	s, _ := plProject(t, nil)
	tex := &fakeTex{fail: func(main string) (TexRunResult, error) {
		if main != "main-two.tex" {
			return TexRunResult{}, nil
		}
		return TexRunResult{Log: "warning  (pdf backend): no pages of output.\n"}, &TexError{Kind: ErrTexReadBack, Diagnostic: "the engine produced no PDF", Err: fs.ErrNotExist}
	}}
	res := plPipeline(t, s, tex, 2).Run(context.Background(), plSplit(plProfile(plCompSplit)), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if len(res.Artifacts) != 1 || res.Artifacts[0].NodeSlug != "one" {
		t.Errorf("artifacts = %+v, want only one", res.Artifacts)
	}
	if !slices.ContainsFunc(res.Preflight.Diagnostics, func(d preflight.PreFlightDiagnostic) bool {
		return d.RuleCode == preflight.RunnerCode && d.FilePath == "main-two.tex" && d.Severity == preflight.SeverityWarning
	}) {
		t.Errorf("no PF-RUN-000 warning for the unit with no pages: %+v", res.Preflight.Diagnostics)
	}
}

// newNodeDoc is the document of the blank fixture node as the app creates it: one empty
// paragraph.
func newNodeDoc(t *testing.T) map[string]string {
	t.Helper()
	b, err := json.Marshal(ast.NewEmptyDocument(plNodeBlank))
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"nodes/" + plNodeBlank + ".ast.json": string(b)}
}

func TestPDFPipeline_BlankUnitNeverRunsTeX(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		p     workspace.ExportProfile
		slugs []string
	}{
		{"no block, split", nil, plSplit(plProfile(plCompSplitBlank)), []string{"one"}},
		{"new node, split", newNodeDoc(t), plSplit(plProfile(plCompSplitBlank)), []string{"one"}},
		{"new node, merged", newNodeDoc(t), plProfile(plCompBlank), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, dir := plProject(t, c.files)
			tex := &fakeTex{}
			var prog progressRec
			res := plPipeline(t, s, tex, 1).Run(context.Background(), c.p, prog.fn)
			if res.Err != nil {
				t.Fatalf("Err = %v", res.Err)
			}
			var slugs []string
			for _, a := range res.Artifacts {
				slugs = append(slugs, a.NodeSlug)
			}
			if !slices.Equal(slugs, c.slugs) || len(tex.calls) != len(c.slugs) {
				t.Errorf("artifacts %v after %d TeX runs, want %v", slugs, len(tex.calls), c.slugs)
			}
			if !hasDiag(res.Preflight, preflight.RunnerCode, preflight.SeverityWarning) {
				t.Errorf("no PF-RUN-000 warning: %+v", res.Preflight.Diagnostics)
			}
			if ents := buildEntries(t, dir); len(ents) != 0 {
				t.Errorf("build entries = %v", ents)
			}
			if len(c.slugs) == 0 && slices.Contains(prog.distinct(), StagePreamble) {
				t.Errorf("stages = %v: a build started with nothing to build", prog.distinct())
			}
		})
	}
}

func TestBlankUnit(t *testing.T) {
	para := func(role string, content ...ast.Node) ast.Node {
		n := ast.Node{Type: ast.NodeParagraph, Content: content}
		if role != "" {
			n.Attrs = map[string]any{ast.AttrRole: role}
		}
		return n
	}
	in := func(typ string, content ...ast.Node) ast.Node { return ast.Node{Type: typ, Content: content} }
	toc := func(typ string, title any) ast.Node {
		return ast.Node{Type: typ, Attrs: map[string]any{ast.AttrIncludeInToc: true, ast.AttrTocTitle: title}}
	}
	br := ast.Node{Type: ast.NodeHardBreak}
	marked := func(text string, marks ...ast.Mark) ast.Node {
		n := txtN(text)
		n.Marks = marks
		return n
	}
	ref := func(mode string) ast.Mark {
		return ast.Mark{Type: ast.MarkCrossRef, Attrs: map[string]any{"displayMode": mode}}
	}
	for _, c := range []struct {
		name string
		docs [][]ast.Node
		want bool
	}{
		{"no node", nil, true},
		{"no block", [][]ast.Node{nil}, true},
		{"empty paragraphs", [][]ast.Node{{para(""), para(ast.RoleNone)}, nil}, true},
		{"text", [][]ast.Node{{para(""), para("", txtN("a"))}}, false},
		{"text in the second node", [][]ast.Node{{para("")}, {para("", txtN("a"))}}, false},
		{"empty chapter title", [][]ast.Node{{para(ast.RoleChapter)}}, false},
		{"scene break", [][]ast.Node{{{Type: ast.NodeSceneBreak}}}, false},
		// LW-263
		{"spaces and line breaks", [][]ast.Node{{para("", txtN(" \t"), br, txtN("\u00a0"))}}, true},
		// LW-269: a line or a generated reference prints over spaces too.
		{"underlined spaces", [][]ast.Node{{para("", marked("  ", ast.Mark{Type: ast.MarkUnderline}))}}, false},
		{"struck spaces", [][]ast.Node{{para("", marked("  ", ast.Mark{Type: ast.MarkBold}, ast.Mark{Type: ast.MarkStrike}))}}, false},
		{"bold spaces", [][]ast.Node{{para("", marked("  ", ast.Mark{Type: ast.MarkBold}))}}, true},
		{"page number over a space", [][]ast.Node{{para("", marked(" ", ref("page-number")))}}, false},
		{"reference that shows its own spaces", [][]ast.Node{{para("", marked(" ", ref("selection")))}}, true},
		{"empty block with a plugin role", [][]ast.Node{{para("org.example.box")}}, false},
		{"empty epigraph", [][]ast.Node{{para(ast.RoleEpigraph)}}, true},
		{"empty list", [][]ast.Node{{in(ast.NodeBulletList, in(ast.NodeListItem, para("")))}}, true},
		{"empty nested list", [][]ast.Node{{in(ast.NodeOrderedList, in(ast.NodeListItem, para(""), in(ast.NodeBulletList, in(ast.NodeListItem, para("", txtN(" "))))))}}, true},
		{"empty quote", [][]ast.Node{{in(ast.NodeBlockquote, para("")), in(ast.NodeSemanticContainer, para(""))}}, true},
		{"list with text", [][]ast.Node{{in(ast.NodeBulletList, in(ast.NodeListItem, para("")), in(ast.NodeListItem, para("", txtN("a"))))}}, false},
		{"quote with a chapter title", [][]ast.Node{{in(ast.NodeBlockquote, para(ast.RoleChapter))}}, false},
		{"footnote alone", [][]ast.Node{{para("", in(ast.NodeFootnote))}}, false},
		{"annotation anchor", [][]ast.Node{{para("", in(ast.NodeAnnotationAnchor))}}, false},
		{"empty heading", [][]ast.Node{{in(ast.NodeHeading)}}, false},
		{"image", [][]ast.Node{{in(ast.NodeBookImage)}}, false},
		{"empty table", [][]ast.Node{{in(ast.NodeTable, in(ast.NodeTableRow, in(ast.NodeTableCell, para(""))))}}, false},
		{"TOC entry with a title", [][]ast.Node{{toc(ast.NodeParagraph, "Part")}}, false},
		{"TOC entry of a quote", [][]ast.Node{{toc(ast.NodeBlockquote, "Part")}}, false},
		{"TOC title of a paragraph left out of the TOC", [][]ast.Node{{{Type: ast.NodeParagraph, Attrs: map[string]any{ast.AttrTocTitle: "Part"}}}}, true},
		{"TOC entry with no title", [][]ast.Node{{toc(ast.NodeParagraph, nil), toc(ast.NodeParagraph, " ")}}, true},
	} {
		var u wsvc.ResolvedUnit
		docs := map[string]ast.NodeDocument{}
		for i, content := range c.docs {
			id := strconv.Itoa(i)
			u.Nodes = append(u.Nodes, workspace.NodeItem{ID: id})
			docs[id] = docN(id, nil, content...)
		}
		if got := blankUnit(u, docs); got != c.want {
			t.Errorf("%s: blankUnit = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPDFPipeline_BlockedPreflightNeverRunsTeX(t *testing.T) {
	s, dir := plProject(t, map[string]string{"preambles/custom.tex": "\\directlua{os.exit(1)}\n"})
	tex := &fakeTex{}
	var prog progressRec
	res := plPipeline(t, s, tex, 1).Run(context.Background(), plCustom(plProfile(plCompMerged)), prog.fn)
	if !errors.Is(res.Err, ErrPreflightBlocked) {
		t.Fatalf("Err = %v, want ErrPreflightBlocked", res.Err)
	}
	if !res.Preflight.Blocked || !hasDiag(res.Preflight, "PF-DOC-006", preflight.SeverityError) {
		t.Errorf("preflight = %+v, want blocked by PF-DOC-006", res.Preflight)
	}
	if len(tex.calls) != 0 {
		t.Errorf("TeX ran %d times on a blocked profile", len(tex.calls))
	}
	if len(res.Artifacts) != 0 {
		t.Errorf("artifacts = %+v", res.Artifacts)
	}
	if ents := buildEntries(t, dir); len(ents) != 0 {
		t.Errorf("a build dir was created for a blocked profile: %v", ents)
	}
	if got := prog.distinct(); !slices.Equal(got, []string{StagePreflight}) {
		t.Errorf("stages = %v, want only preflight", got)
	}
}

func TestPDFPipeline_TexFailureKeepsBuildDir(t *testing.T) {
	s, dir := plProject(t, nil)
	tex := &fakeTex{fail: func(main string) (TexRunResult, error) {
		if main == "main-two.tex" {
			return TexRunResult{}, &TexError{Pass: 1, Diagnostic: "Undefined control sequence"}
		}
		return TexRunResult{}, nil
	}}
	res := plPipeline(t, s, tex, 1).Run(context.Background(), plSplit(plProfile(plCompSplit)), nil)
	if !errors.Is(res.Err, ErrTexFailed) {
		t.Fatalf("Err = %v, want ErrTexFailed", res.Err)
	}
	if len(res.Artifacts) != 0 {
		t.Errorf("artifacts = %+v, want none on failure", res.Artifacts)
	}
	ents := buildEntries(t, dir)
	if len(ents) != 1 || !strings.HasPrefix(ents[0], plProfileID+"-") {
		t.Fatalf("build entries = %v, want the kept run directory", ents)
	}
	kept := filepath.Join(dir, "build", ents[0])
	for _, f := range []string{"preamble.generated.tex", "main-one.tex", "main-two.tex", "main-one.pdf"} {
		if _, err := os.Stat(filepath.Join(kept, f)); err != nil {
			t.Errorf("kept build dir lacks %s: %v", f, err)
		}
	}
	if !strings.Contains(res.Err.Error(), kept) {
		t.Errorf("error does not name the kept dir %s: %v", kept, res.Err)
	}
	// Outputs are copied only after every unit built: the first unit's PDF is not exported.
	if _, err := os.Stat(filepath.Join(dir, "exports", "print")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a failed profile wrote exports: %v", err)
	}
}

func TestPDFPipeline_PageCountFailureKeepsBuildDir(t *testing.T) {
	s, dir := plProject(t, nil)
	tex := &fakeTex{pdf: "not a pdf"}
	pp := plPipeline(t, s, tex, 1)
	res := pp.Run(context.Background(), plProfile(plCompMerged), nil)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "count pages") {
		t.Fatalf("Err = %v, want a page count error", res.Err)
	}
	if ents := buildEntries(t, dir); len(ents) != 1 {
		t.Errorf("build entries = %v, want the kept run directory", ents)
	}
}

func TestPDFPipeline_AssemblerErrorFailsTheProfile(t *testing.T) {
	// A custom preamble named like a unit file: preflight passes, AssembleTex refuses it.
	s, dir := plProject(t, map[string]string{"preambles/main.tex": plCustomPreamble})
	p := plCustom(plProfile(plCompMerged))
	p.CustomPreamblePath = "preambles/main.tex"
	tex := &fakeTex{}
	res := plPipeline(t, s, tex, 1).Run(context.Background(), p, nil)
	if !errors.Is(res.Err, ErrInvalidAssembly) {
		t.Fatalf("Err = %v, want ErrInvalidAssembly", res.Err)
	}
	if len(tex.calls) != 0 || len(buildEntries(t, dir)) != 0 {
		t.Errorf("tex calls %d, build entries %v", len(tex.calls), buildEntries(t, dir))
	}
}

func TestPDFPipeline_CustomTeXTrustGate(t *testing.T) {
	s, _ := plProject(t, nil)
	for _, tc := range []struct {
		name   string
		p      workspace.ExportProfile
		custom bool
	}{
		{"solver", plProfile(plCompMerged), false},
		{"custom_file", plCustom(plProfile(plCompMerged)), true},
		{"plugin_preset", func() workspace.ExportProfile {
			p := plProfile(plCompMerged)
			p.PreambleSource = workspace.PreambleSourcePluginPreset
			return p
		}(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tex := &fakeTex{}
			pp := plPipeline(t, s, tex, 1)
			asked := ""
			pp.deps.TrustConfirmed = func(level string) bool { asked = level; return true }
			res := pp.Run(context.Background(), tc.p, nil)
			if res.Err != nil {
				t.Fatalf("Err = %v", res.Err)
			}
			opts := tex.calls[0].opts
			if opts.HasCustomTeX != tc.custom || opts.TrustConfirmed == nil {
				t.Fatalf("HasCustomTeX = %v (want %v), TrustConfirmed set = %v", opts.HasCustomTeX, tc.custom, opts.TrustConfirmed != nil)
			}
			if !opts.TrustConfirmed("none") || asked != "none" {
				t.Errorf("the trust callback is not the one of PDFDeps")
			}
		})
	}
}

func TestPDFPipeline_UntrustedWithoutSandboxFails(t *testing.T) {
	// The real RunTex refuses custom TeX without an OS sandbox and without trust. Where a
	// sandbox exists this is exercised by RunTex's own tests; here only the error mapping.
	s, dir := plProject(t, nil)
	tex := &fakeTex{fail: func(string) (TexRunResult, error) {
		return TexRunResult{SandboxLevel: engines.SandboxLevelNone}, ErrTexUntrusted
	}}
	res := plPipeline(t, s, tex, 1).Run(context.Background(), plCustom(plProfile(plCompMerged)), nil)
	if !errors.Is(res.Err, ErrTexUntrusted) {
		t.Fatalf("Err = %v, want ErrTexUntrusted", res.Err)
	}
	if tex.calls[0].opts.TrustConfirmed != nil {
		t.Errorf("a nil PDFDeps.TrustConfirmed must stay nil (not confirmed)")
	}
	if len(buildEntries(t, dir)) != 1 {
		t.Errorf("build dir not kept")
	}
}

func TestPDFPipeline_ProfileErrorsBeforeAnyBuild(t *testing.T) {
	s, dir := plProject(t, nil)
	cases := map[string]struct {
		p    workspace.ExportProfile
		want error
	}{
		"epub": {func() workspace.ExportProfile {
			p := plProfile(plCompMerged)
			p.TargetFormat = workspace.FormatEPUB
			return p
		}(), ErrInvalidProfile},
		"traversal": {func() workspace.ExportProfile {
			p := plProfile(plCompMerged)
			p.OutputPattern = "../{profileSlug}.pdf"
			return p
		}(), fsutil.ErrPathTraversal},
		"split without nodeSlug": {plProfile(plCompSplit), ErrMissingNodeSlugToken},
		"unknown composition":    {plProfile("01JD00000000000000000000ZZ"), ErrInvalidProfile},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			tex := &fakeTex{}
			res := plPipeline(t, s, tex, 1).Run(context.Background(), c.p, nil)
			if !errors.Is(res.Err, c.want) {
				t.Fatalf("Err = %v, want %v", res.Err, c.want)
			}
			if len(tex.calls) != 0 || len(buildEntries(t, dir)) != 0 {
				t.Errorf("tex calls %d, build entries %v", len(tex.calls), buildEntries(t, dir))
			}
		})
	}
}

func TestPDFPipeline_EngineUnavailable(t *testing.T) {
	s, dir := plProject(t, nil)
	tex := &fakeTex{}
	pp := plPipeline(t, s, tex, 1)
	pp.deps.EngineBinary = EngineBinaryFromProbe(engines.NewEngineProbe(&fakeTexRunner{}))
	res := pp.Run(context.Background(), plProfile(plCompMerged), nil)
	if !errors.Is(res.Err, ErrEngineUnavailable) {
		t.Fatalf("Err = %v, want ErrEngineUnavailable", res.Err)
	}
	if len(tex.calls) != 0 || len(buildEntries(t, dir)) != 0 {
		t.Errorf("tex calls %d, build entries %v", len(tex.calls), buildEntries(t, dir))
	}
	if _, err := EngineBinaryFromProbe(engines.NewEngineProbe(&fakeTexRunner{}))(context.Background(), "nope"); !errors.Is(err, ErrEngineUnavailable) {
		t.Errorf("unknown engine: err = %v", err)
	}
}

func TestPDFPipeline_MissingDeps(t *testing.T) {
	res := NewPDFPipeline(PDFDeps{}).Run(context.Background(), plProfile(plCompMerged), nil)
	if res.Err == nil || res.ProfileID != plProfileID {
		t.Fatalf("result = %+v, want an error", res)
	}
}

func TestPDFPipeline_ReplacesExistingOutput(t *testing.T) {
	s, dir := plProject(t, map[string]string{"exports/pipeline-book-print.pdf": "old"})
	res := plPipeline(t, s, &fakeTex{}, 1).Run(context.Background(), plProfile(plCompMerged), nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	if got := readFile(t, filepath.Join(dir, "exports", "pipeline-book-print.pdf")); got != fakePDF {
		t.Errorf("output = %q", got)
	}
}

func TestPDFPipeline_OutputSymlinkIsNotFollowedOutOfTheProject(t *testing.T) {
	outside := t.TempDir()
	s, dir := plProject(t, nil)
	if err := os.Symlink(outside, filepath.Join(dir, "exports")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	res := plPipeline(t, s, &fakeTex{}, 1).Run(context.Background(), plProfile(plCompMerged), nil)
	if !errors.Is(res.Err, fsutil.ErrPathTraversal) {
		t.Fatalf("Err = %v, want ErrPathTraversal", res.Err)
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("wrote outside the project: %v", ents)
	}
}

func TestPDFPipeline_FontSet(t *testing.T) {
	p := plProfile(plCompMerged)
	p.PreambleValues = map[string]any{solver.CoreMainFontID: "TeX Gyre Pagella"}
	if got := profileFontSet(p); !slices.Equal(got.Names, []string{"TeX Gyre Pagella"}) {
		t.Errorf("names = %v", got.Names)
	}
	p.PreambleValues[solver.CoreMainFontID] = `bad\name`
	if got := profileFontSet(p); len(got.Names) != 0 {
		t.Errorf("an invalid name was kept: %v", got.Names)
	}
	if got := profileFontSet(plCustom(plProfile(plCompMerged))); len(got.Names) != 0 {
		t.Errorf("custom_file font set = %v", got)
	}
}

func TestPDFPipeline_ConcurrentProfiles(t *testing.T) {
	s, _ := plProject(t, nil)
	tex := &fakeTex{}
	pp := plPipeline(t, s, tex, 1)
	profiles := []workspace.ExportProfile{plProfile(plCompMerged), plSplit(plProfile(plCompSplit))}
	profiles[1].ID = "01JD0000000000000000000021"
	profiles[1].Slug = "split"
	var wg sync.WaitGroup
	results := make([]ProfileResult, len(profiles))
	for i, p := range profiles {
		wg.Go(func() { results[i] = pp.Run(context.Background(), p, nil) })
	}
	wg.Wait()
	if results[0].Err != nil || results[1].Err != nil || len(results[0].Artifacts) != 1 || len(results[1].Artifacts) != 2 {
		t.Errorf("results = %+v", results)
	}
}

// --- LUZ_TEX_SMOKE: the real pipeline on lualatex -----------------------------

// pdfinfoPages returns the page count pdfinfo reports, or -1 without pdfinfo.
func pdfinfoPages(t *testing.T, path string) int {
	t.Helper()
	bin, err := exec.LookPath("pdfinfo")
	if err != nil {
		return -1
	}
	out, err := exec.Command(bin, path).Output()
	if err != nil {
		t.Fatalf("pdfinfo %s: %v", path, err)
	}
	m := regexp.MustCompile(`(?m)^Pages:\s+(\d+)`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("pdfinfo: no page count in\n%s", out)
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

func TestPDFPipelineSmoke_Lualatex(t *testing.T) {
	bin := texSmoke(t, "lualatex")
	s, dir := plProject(t, nil)
	pp := NewPDFPipeline(PDFDeps{
		Workspace:    s,
		Solver:       coreSolver(t),
		Runner:       engines.ExecRunner{},
		EngineBinary: func(_ context.Context, id string) (string, error) { return bin, nil },
		TexOptions:   TexRunOptions{LuaCache: smokeLuaCache(t)},
		// Only reached where there is no OS sandbox.
		TrustConfirmed: func(string) bool { return true },
	})
	custom := plCustom(plProfile(plCompMerged))
	custom.PreambleValues = map[string]any{solver.CoreDocumentClassID: "report"}
	cases := []struct {
		name  string
		p     workspace.ExportProfile
		slugs []string
	}{
		{"merged", plProfile(plCompMerged), []string{""}},
		{"split_per_node", plSplit(plProfile(plCompSplit)), []string{"one", "two"}},
		{"custom_file", custom, []string{""}},
		{"no pages", plSplit(plProfile(plCompSplitBlank)), []string{"one"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var prog progressRec
			start := time.Now()
			res := pp.Run(context.Background(), c.p, prog.fn)
			if res.Err != nil {
				t.Fatalf("Err = %v\npreflight: %+v", res.Err, res.Preflight.Diagnostics)
			}
			if len(res.Artifacts) != len(c.slugs) {
				t.Fatalf("artifacts = %+v, want %d", res.Artifacts, len(c.slugs))
			}
			for i, a := range res.Artifacts {
				if a.NodeSlug != c.slugs[i] {
					t.Errorf("artifact %d slug = %q, want %q", i, a.NodeSlug, c.slugs[i])
				}
				head := readFile(t, a.OutputPath)
				if !strings.HasPrefix(head, "%PDF-") {
					t.Fatalf("%s is not a PDF", a.OutputPath)
				}
				if a.PageCount < 1 {
					t.Errorf("%s: PageCount = %d", a.OutputPath, a.PageCount)
				}
				if want := pdfinfoPages(t, a.OutputPath); want >= 0 && a.PageCount != want {
					t.Errorf("%s: PageCount = %d, pdfinfo says %d", a.OutputPath, a.PageCount, want)
				}
				t.Logf("%s: %d pages, %d ms", a.OutputPath, a.PageCount, a.DurationMs)
			}
			if c.name == "no pages" && !hasDiag(res.Preflight, preflight.RunnerCode, preflight.SeverityWarning) {
				t.Errorf("no PF-RUN-000 warning for the blank unit: %+v", res.Preflight.Diagnostics)
			}
			if ents := buildEntries(t, dir); len(ents) != 0 {
				t.Errorf("build dir not cleaned: %v", ents)
			}
			t.Logf("%s: %v, stages %v", c.name, time.Since(start).Round(time.Millisecond), prog.distinct())
		})
	}
}

// --- output target safety (review of PR #83) ---------------------------------

func TestPDFPipeline_RefusesOutputsThatReplaceProjectFiles(t *testing.T) {
	nodeFile := "nodes/" + plNodeOne + ".ast.json"
	cases := []struct {
		name    string
		pattern string
		keep    string // a project file (slash path) that must stay untouched
		setup   func(t *testing.T, dir string)
		anyErr  bool // refused earlier, by ResolveOutputPath, with another error
	}{
		{name: "manifest", pattern: "project.luz.json", keep: "project.luz.json"},
		{name: "manifest other case", pattern: "Project.Luz.JSON", keep: "project.luz.json"},
		{name: "node document", pattern: nodeFile, keep: nodeFile},
		{name: "custom preamble", pattern: "preambles/custom.tex", keep: "preambles/custom.tex"},
		{name: "pdf in nodes", pattern: "nodes/{profileSlug}.pdf", keep: nodeFile},
		{name: "pdf in preambles", pattern: "preambles/{profileSlug}.pdf", keep: "preambles/custom.tex"},
		{name: "imported asset", pattern: "assets/fig.pdf", keep: "assets/fig.pdf"},
		{name: "assets other case", pattern: "Assets/fig.pdf", keep: "assets/fig.pdf"},
		{name: "build dir", pattern: "build/{profileSlug}.pdf", keep: "project.luz.json"},
		{name: "not a pdf", pattern: "exports/{profileSlug}.txt", keep: "project.luz.json"},
		{name: "no extension", pattern: "exports/{profileSlug}", keep: "project.luz.json"},
		{name: "existing directory", pattern: "exports/print.pdf", keep: "exports/print.pdf/keep.txt", setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "exports/print.pdf/keep.txt", "dir content")
		}},
		{name: "existing symlink", pattern: "exports/print.pdf", keep: "exports/real.pdf", setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "exports/real.pdf", "real")
			plSymlink(t, "real.pdf", filepath.Join(dir, "exports", "print.pdf"))
		}},
		{name: "symlinked directory into nodes", pattern: "out/{profileSlug}.pdf", keep: nodeFile, setup: func(t *testing.T, dir string) {
			plSymlink(t, "nodes", filepath.Join(dir, "out"))
		}},
		{name: "below a file", pattern: "exports/x/{profileSlug}.pdf", keep: "exports/x", anyErr: true, setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "exports/x", "a file")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, dir := plProject(t, map[string]string{"assets/fig.pdf": "%PDF-figure"})
			if c.setup != nil {
				c.setup(t, dir)
			}
			before := readFile(t, filepath.Join(dir, filepath.FromSlash(c.keep)))
			p := plProfile(plCompMerged)
			p.OutputPattern = c.pattern
			tex := &fakeTex{}
			res := plPipeline(t, s, tex, 1).Run(context.Background(), p, nil)
			if c.anyErr && res.Err == nil || !c.anyErr && !errors.Is(res.Err, ErrInvalidProfile) {
				t.Fatalf("Err = %v, want ErrInvalidProfile", res.Err)
			}
			if len(tex.calls) != 0 || len(buildEntries(t, dir)) != 0 || len(res.Artifacts) != 0 {
				t.Errorf("tex calls %d, build entries %v, artifacts %+v: the refusal must come before any build",
					len(tex.calls), buildEntries(t, dir), res.Artifacts)
			}
			if after := readFile(t, filepath.Join(dir, filepath.FromSlash(c.keep))); after != before {
				t.Errorf("%s changed: %q -> %q", c.keep, before, after)
			}
		})
	}
}

func TestPDFPipeline_PDFExtensionIsCaseInsensitive(t *testing.T) {
	s, dir := plProject(t, nil)
	p := plProfile(plCompMerged)
	p.OutputPattern = "exports/{profileSlug}.PDF"
	res := plPipeline(t, s, &fakeTex{}, 1).Run(context.Background(), p, nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if got := readFile(t, filepath.Join(dir, "exports", "print.PDF")); got != fakePDF {
		t.Errorf("output = %q", got)
	}
}

func TestPDFPipeline_TempNameFormatIsSweepable(t *testing.T) {
	// stageFile names its temp file <output>.tmp.<ids.New()>. A crash between create and
	// rename leaves such a file next to the export: SweepTempFiles must remove it, and keep the
	// export.
	s, dir := plProject(t, nil)
	res := plPipeline(t, s, &fakeTex{}, 1).Run(context.Background(), plProfile(plCompMerged), nil)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	writeTestFile(t, filepath.Join(dir, "exports", "pipeline-book-print.pdf.tmp."+plULID(t)), "partial")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if n, err := fsutil.SweepTempFiles(root, "exports"); err != nil || n != 1 {
		t.Errorf("swept %d (err %v), want 1", n, err)
	}
	if got := readFile(t, filepath.Join(dir, "exports", "pipeline-book-print.pdf")); got != fakePDF {
		t.Errorf("the sweep touched the export: %q", got)
	}
}

func TestPDFPipeline_FailedBuildClosesTheKeptDir(t *testing.T) {
	s, dir := plProject(t, nil)
	pp := plPipeline(t, s, &fakeTex{fail: func(string) (TexRunResult, error) { return TexRunResult{}, errors.New("boom") }}, 1)
	var kept *BuildWorkspace
	run := pp.runTex
	pp.runTex = func(ctx context.Context, r engines.CommandRunner, binary string, ws *BuildWorkspace, mainFile string, opts TexRunOptions) (TexRunResult, error) {
		kept = ws
		return run(ctx, r, binary, ws, mainFile, opts)
	}
	if res := pp.Run(context.Background(), plProfile(plCompMerged), nil); res.Err == nil {
		t.Fatal("no error")
	}
	if err := kept.WriteFile("x", nil); !errors.Is(err, ErrWorkspaceClosed) {
		t.Errorf("the kept build directory is still open: %v", err)
	}
	if len(buildEntries(t, dir)) != 1 {
		t.Error("the build directory was not kept")
	}
}

// A token can give a reserved name that no check of the pattern alone sees.
func TestPDFPipeline_TokenValueInReservedDir(t *testing.T) {
	s, dir := plProject(t, nil)
	p := plProfile(plCompMerged)
	p.Slug, p.OutputPattern = "assets", "{profileSlug}/x.pdf"
	res := plPipeline(t, s, &fakeTex{}, 1).Run(context.Background(), p, nil)
	if !errors.Is(res.Err, ErrInvalidProfile) {
		t.Errorf("Err = %v, want ErrInvalidProfile", res.Err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "assets", "x.pdf")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an export was written in assets/: %v", err)
	}
}

// A killed export leaves <output>.tmp.<ulid>; the next export to that output removes it (LW-179).
func TestExports_RemoveStaleTemps(t *testing.T) {
	const old = "01JD0000000000000000000099"
	zip, folder := tbProfile(plCompMerged, "exports/out"), tbProfile(plCompMerged, "exports/out")
	zip.OutputPattern = "exports/out.zip"
	pdf := plProfile(plCompMerged)
	pdf.OutputPattern = "exports/out.pdf"
	for _, c := range []struct {
		name, out string
		dirs      bool
		run       func(s *wsvc.Service) ProfileResult
	}{
		{"pdf", "out.pdf", false, func(s *wsvc.Service) ProfileResult {
			return plPipeline(t, s, &fakeTex{}, 1).Run(context.Background(), pdf, nil)
		}},
		{"epub", "out.epub", false, func(s *wsvc.Service) ProfileResult {
			return epPipeline(s).Run(context.Background(), epProfile(plCompMerged, "exports/out.epub"), nil)
		}},
		{"zip", "out.zip", false, func(s *wsvc.Service) ProfileResult { return tbPipeline(t, s).Run(context.Background(), zip, nil) }},
		{"folder", "out", true, func(s *wsvc.Service) ProfileResult {
			return tbPipeline(t, s).Run(context.Background(), folder, nil)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, dir := plProject(t, nil)
			live := ids.New()         // as another profile of the batch would name it
			files := map[string]bool{ // name -> must survive
				c.out + ".tmp." + old:                false,
				c.out + ".tmp." + live:               true,
				c.out + ".tmp.bak":                   true,
				"other-" + c.out + ".tmp." + old:     true,
				c.out + ".tmp." + old + ".x":         true,
				c.out + ".tmp." + old[:25] + "A/f.x": !c.dirs,
			}
			for name := range files {
				plWrite(t, dir, "exports/"+name, "partial")
			}
			if res := c.run(s); res.Err != nil {
				t.Fatal(res.Err)
			}
			for name, keep := range files {
				_, err := os.Lstat(filepath.Join(dir, "exports", filepath.FromSlash(name)))
				if keep != (err == nil) {
					t.Errorf("%s: kept = %v, want %v", name, err == nil, keep)
				}
			}
		})
	}
}

func TestPDFPipeline_CancelAfterLastTexWritesNoExport(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    workspace.ExportProfile
		last string
	}{
		{"merged", plProfile(plCompMerged), "main.tex"},
		{"split", plSplit(plProfile(plCompSplit)), "main-two.tex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dir := plProject(t, nil)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tex := &fakeTex{fail: func(main string) (TexRunResult, error) {
				if main == tc.last {
					cancel() // the engine finished, then the user cancelled
				}
				return TexRunResult{}, nil
			}}
			counted := false
			pp := plPipeline(t, s, tex, 1)
			pp.countPages = func(io.ReaderAt, int64) (int, error) { counted = true; return 1, nil }
			var prog progressRec
			res := pp.Run(ctx, tc.p, prog.fn)
			if !errors.Is(res.Err, context.Canceled) {
				t.Fatalf("Err = %v, want context.Canceled", res.Err)
			}
			if counted || len(res.Artifacts) != 0 {
				t.Errorf("counted %v, artifacts %+v after cancellation", counted, res.Artifacts)
			}
			if _, err := os.Stat(filepath.Join(dir, "exports")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("exports written after cancellation: %v", err)
			}
			if slices.Contains(prog.stages, StageMetrics) || slices.Contains(prog.stages, StageCopy) {
				t.Errorf("stages = %v, want none after tex", prog.distinct())
			}
			if len(buildEntries(t, dir)) != 1 {
				t.Errorf("build dir not kept on cancellation")
			}
		})
	}
}

func plWrite(t *testing.T, dir, rel, data string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, p, data)
}

func plSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
}

func plULID(t *testing.T) string {
	t.Helper()
	id := ids.New()
	if !ids.IsValid(id) {
		t.Fatalf("ids.New() = %q is not a ULID", id)
	}
	return id
}

func TestPDFPipeline_RealTrustGateWithoutSandbox(t *testing.T) {
	// The real RunTex (fake engine): with the Landlock derivation failing (level none, LW-175),
	// custom TeX needs PDFDeps.TrustConfirmed; generated TeX does not.
	old := sandboxLevelFor
	sandboxLevelFor = func(string, string, []string) string { return engines.SandboxLevelNone }
	t.Cleanup(func() { sandboxLevelFor = old })
	for _, tc := range []struct {
		name    string
		p       workspace.ExportProfile
		trust   func(string) bool
		wantErr error
	}{
		{"solver runs untrusted", plProfile(plCompMerged), nil, nil},
		{"custom_file refused untrusted", plCustom(plProfile(plCompMerged)), nil, ErrTexUntrusted},
		{"custom_file refused when declined", plCustom(plProfile(plCompMerged)), func(string) bool { return false }, ErrTexUntrusted},
		{"custom_file runs when confirmed", plCustom(plProfile(plCompMerged)), func(string) bool { return true }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dir := plProject(t, nil)
			runner := &fakeTexRunner{pass: okPass(t)}
			pp := plPipeline(t, s, &fakeTex{}, 1)
			pp.runTex = RunTex
			pp.deps.Runner = runner
			pp.deps.TrustConfirmed = tc.trust
			res := pp.Run(context.Background(), tc.p, nil)
			if tc.wantErr != nil {
				if !errors.Is(res.Err, tc.wantErr) || runner.count() != 0 {
					t.Fatalf("Err = %v, engine calls %d; want %v before any engine", res.Err, runner.count(), tc.wantErr)
				}
				return
			}
			if res.Err != nil || len(res.Artifacts) != 1 || runner.count() == 0 {
				t.Fatalf("Err = %v, artifacts %+v, engine calls %d", res.Err, res.Artifacts, runner.count())
			}
			if len(buildEntries(t, dir)) != 0 {
				t.Errorf("build dir not cleaned")
			}
		})
	}
}
