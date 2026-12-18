package exporter

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// End-to-end export tests (LW-059) on testdata/e2e-project: three chapters (the second with a
// sub-node), a footnote, an image, a table, a crossRef between chapters and an editor comment.
// The project carries one profile per format. Goldens live in testdata/e2e-golden and are
// rewritten with -update.

const (
	e2ePDFProfile    = "01JE2E00000000000000000020"
	e2eEPUBProfile   = "01JE2E00000000000000000021"
	e2eBundleProfile = "01JE2E00000000000000000022"
)

var e2eNow = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

// e2eProject copies the fixture project into a temp dir and opens it.
func e2eProject(t *testing.T) (*wsvc.Service, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "harbour")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "e2e-project"))); err != nil {
		t.Fatal(err)
	}
	s := wsvc.NewService(nil, nil)
	if _, err := s.Open(dir); err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

// e2eProfile returns the profile id stored in the fixture manifest.
func e2eProfile(t *testing.T, s *wsvc.Service, id string) workspace.ExportProfile {
	t.Helper()
	m, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range m.ExportProfiles {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("profile %s not in the fixture", id)
	return workspace.ExportProfile{}
}

// checkGolden compares got with testdata/e2e-golden/name, rewriting it under -update.
func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", "e2e-golden", name)
	if *updateAssemble {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if got != string(want) {
		t.Errorf("%s differs from the golden (rerun with -update and review the diff)\n--- got:\n%s", name, got)
	}
}

// sections renders named files as one text: "=== name" then the content.
func sections(names []string, content func(string) string) string {
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "=== %s\n%s", n, content(n))
		if s := content(n); s != "" && !strings.HasSuffix(s, "\n") {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func TestE2E_PDFGeneratesTheExpectedTeX(t *testing.T) {
	s, dir := e2eProject(t)
	tex := &fakeTex{}
	pp := plPipeline(t, s, tex, 5)
	// Snapshot every .tex the engine would see, then let the fake write the PDF.
	snap := map[string]string{}
	pp.runTex = func(ctx context.Context, r engines.CommandRunner, bin string, ws *BuildWorkspace, main string, opts TexRunOptions) (TexRunResult, error) {
		err := filepath.WalkDir(ws.Dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".tex") {
				return err
			}
			rel, _ := filepath.Rel(ws.Dir, p)
			b, err := os.ReadFile(p)
			snap[filepath.ToSlash(rel)] = string(b)
			return err
		})
		if err != nil {
			return TexRunResult{}, err
		}
		return tex.run(ctx, r, bin, ws, main, opts)
	}

	res := pp.Run(context.Background(), e2eProfile(t, s, e2ePDFProfile), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v (diagnostics %+v)", res.Err, res.Preflight.Diagnostics)
	}
	want := filepath.Join(dir, "exports", "the-harbour-town-print.pdf")
	if len(res.Artifacts) != 1 || res.Artifacts[0].OutputPath != want || res.Artifacts[0].PageCount != 5 {
		t.Fatalf("artifacts = %+v, want %s", res.Artifacts, want)
	}
	if got := readFile(t, want); got != fakePDF {
		t.Errorf("output is not the engine's PDF")
	}
	names := make([]string, 0, len(snap))
	for n := range snap {
		names = append(names, n)
	}
	slices.Sort(names)
	if !slices.Contains(names, "main.tex") {
		t.Fatalf("no main.tex in the build dir: %v", names)
	}
	checkGolden(t, "pdf-tex.golden", sections(names, func(n string) string { return snap[n] }))
}

func TestE2E_EPUBMatchesGoldens(t *testing.T) {
	s, dir := e2eProject(t)
	pl := NewEPUBPipeline(EPUBDeps{Workspace: s, Now: func() time.Time { return e2eNow }})
	res := pl.Run(context.Background(), e2eProfile(t, s, e2eEPUBProfile), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v (diagnostics %+v)", res.Err, res.Preflight.Diagnostics)
	}
	want := filepath.Join(dir, "exports", "the-harbour-town-ebook.epub")
	if len(res.Artifacts) != 1 || res.Artifacts[0].OutputPath != want || res.Artifacts[0].PageCount != 0 {
		t.Fatalf("artifacts = %+v, want %s", res.Artifacts, want)
	}
	book := openEPUB(t, want)
	for _, n := range book.names {
		if strings.HasSuffix(n, ".xhtml") || strings.HasSuffix(n, ".opf") {
			wellFormed(t, n, book.files[n])
		}
	}
	var texts []string
	for _, n := range book.names {
		if strings.HasSuffix(n, ".xhtml") || strings.HasSuffix(n, ".opf") || n == "META-INF/container.xml" {
			texts = append(texts, n)
		}
	}
	got := "=== entries\n" + strings.Join(book.names, "\n") + "\n" +
		sections(texts, func(n string) string { return string(book.files[n]) })
	checkGolden(t, "epub.golden", got)
	if string(book.files["EPUB/assets/map.png"]) != readFile(t, filepath.Join(dir, "assets", "map.png")) {
		t.Error("the image in the book differs from the project asset")
	}
}

func TestE2E_TexBundleFileListIsExact(t *testing.T) {
	s, dir := e2eProject(t)
	res := tbPipeline(t, s).Run(context.Background(), e2eProfile(t, s, e2eBundleProfile), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v (diagnostics %+v)", res.Err, res.Preflight.Diagnostics)
	}
	out := filepath.Join(dir, "exports", "the-harbour-town-source")
	if len(res.Artifacts) != 1 || res.Artifacts[0].OutputPath != out {
		t.Fatalf("artifacts = %+v, want %s", res.Artifacts, out)
	}
	files := treeFiles(t, out)
	checkGolden(t, "tex-bundle-files.golden", strings.Join(files, "\n")+"\n")
	// The bundle holds the same TeX the PDF export would compile.
	main, err := os.ReadFile(filepath.Join(out, "main.tex"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(main), `\begin{document}`) {
		t.Errorf("main.tex has no document body:\n%s", main)
	}
	if !slices.Contains(files, "assets/map.png") {
		t.Errorf("bundle misses the image: %v", files)
	}
}
