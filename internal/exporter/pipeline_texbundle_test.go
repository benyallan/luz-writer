package exporter

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/preflight"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// tbProject is the pipeline fixture with an image in each chapter: node one shows
// assets/fig/one.png, node two shows assets/two.png, and assets/unused.png is referenced by
// no node. files are written on top.
func tbProject(t *testing.T, files map[string]string) (*wsvc.Service, string) {
	t.Helper()
	chapter := map[string]any{ast.AttrRole: ast.RoleChapter}
	img := func(p string) ast.Node {
		return ast.Node{Type: ast.NodeBookImage, Attrs: map[string]any{"assetPath": p, "caption": "A dot", "widthPercent": 10}}
	}
	docs := map[string]ast.NodeDocument{
		plNodeOne: docN(plNodeOne, nil, paraN(chapter, txtN("Chapter one")), paraN(nil, txtN("Text one.")), img("assets/fig/one.png")),
		plNodeTwo: docN(plNodeTwo, nil, paraN(chapter, txtN("Chapter two")), paraN(nil, txtN("Text two.")), img("assets/two.png")),
	}
	pngData := string(tinyPNG(t))
	all := map[string]string{
		"assets/fig/one.png": pngData,
		"assets/two.png":     pngData,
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

// tbProfile is a tex-bundle profile of the fixture writing to pattern.
func tbProfile(compID, pattern string) workspace.ExportProfile {
	p := plProfile(compID)
	p.TargetFormat = workspace.FormatTexBundle
	p.OutputPattern = pattern
	return p
}

func tbPipeline(t *testing.T, s *wsvc.Service) Pipeline {
	t.Helper()
	return NewTexBundlePipeline(TexBundleDeps{
		Workspace: s,
		Solver:    coreSolver(t),
		Now:       func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) },
	})
}

// treeFiles lists the regular files below dir as slash paths, failing on anything else.
func treeFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			t.Errorf("%s is not a regular file (%s)", p, d.Type())
		}
		rel, _ := filepath.Rel(dir, p)
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// zipEntries returns the entry names, in archive order, and contents of the zip at p.
func zipEntries(t *testing.T, p string) ([]string, map[string]string) {
	t.Helper()
	zr, err := zip.OpenReader(p)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()
	var names []string
	data := map[string]string{}
	for _, f := range zr.File {
		names = append(names, f.Name)
		if !f.Modified.Equal(bundleModTime) {
			t.Errorf("%s: modified %v, want %v", f.Name, f.Modified, bundleModTime)
		}
		if !validEntryName(f.Name) {
			t.Errorf("unsafe entry name %q", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		data[f.Name] = string(b)
	}
	return names, data
}

func TestTexBundle_DirectoryHoldsExactlyTheReferencedFiles(t *testing.T) {
	s, dir := tbProject(t, nil)
	var prog progressRec
	res := tbPipeline(t, s).Run(context.Background(), tbProfile(plCompMerged, "exports/{projectSlug}-{profileSlug}"), prog.fn)
	if res.Err != nil {
		t.Fatalf("Err = %v\n%+v", res.Err, res.Preflight.Diagnostics)
	}
	out := filepath.Join(dir, "exports", "pipeline-book-print")
	if len(res.Artifacts) != 1 || res.Artifacts[0].OutputPath != out || res.Artifacts[0].NodeSlug != "" || res.Artifacts[0].PageCount != 0 {
		t.Fatalf("artifacts = %+v", res.Artifacts)
	}
	want := []string{"assets/fig/one.png", "assets/two.png", "main.tex", GeneratedPreambleFile}
	if got := treeFiles(t, out); !slices.Equal(got, want) {
		t.Errorf("bundle files = %v, want %v (assets/unused.png must be absent)", got, want)
	}
	main := readFile(t, filepath.Join(out, "main.tex"))
	if !strings.Contains(main, `\input{`+GeneratedPreambleFile+`}`) || !strings.Contains(main, "assets/fig/one.png") {
		t.Errorf("main.tex does not input the preamble or show the image:\n%s", main)
	}
	if got, want := readFile(t, filepath.Join(out, "assets", "two.png")), string(tinyPNG(t)); got != want {
		t.Error("asset content differs from the project file")
	}
	if ents := buildEntries(t, dir); len(ents) != 0 {
		t.Errorf("a build dir was created: %v", ents)
	}
	if got := prog.distinct(); slices.Contains(got, StageTex) || slices.Contains(got, StageMetrics) || got[0] != StagePreflight || got[len(got)-1] != StageCopy {
		t.Errorf("stages = %v", got)
	}
	tbNoTemp(t, filepath.Join(dir, "exports"))
}

func TestTexBundle_ZipIsByteIdenticalAcrossRuns(t *testing.T) {
	s, dir := tbProject(t, nil)
	p := tbProfile(plCompMerged, "exports/{profileSlug}.zip")
	out := filepath.Join(dir, "exports", "print.zip")

	res := tbPipeline(t, s).Run(context.Background(), p, nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if len(res.Artifacts) != 1 || res.Artifacts[0].OutputPath != out {
		t.Fatalf("artifacts = %+v", res.Artifacts)
	}
	first := readFile(t, out)
	// Different mtimes on the sources must not leak into the archive.
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(filepath.Join(dir, "assets", "two.png"), later, later)
	time.Sleep(10 * time.Millisecond)

	res = tbPipeline(t, s).Run(context.Background(), p, nil)
	if res.Err != nil {
		t.Fatalf("second run: Err = %v", res.Err)
	}
	if second := readFile(t, out); second != first {
		t.Error("the zip differs between two runs")
	}
	names, data := zipEntries(t, out)
	want := []string{"assets/fig/one.png", "assets/two.png", "main.tex", GeneratedPreambleFile}
	if !slices.Equal(names, want) {
		t.Errorf("entries = %v, want sorted %v", names, want)
	}
	if !strings.Contains(data["main.tex"], `\begin{document}`) {
		t.Errorf("main.tex = %q", data["main.tex"])
	}
	if ents := buildEntries(t, dir); len(ents) != 0 {
		t.Errorf("a build dir was created (no TeX may run): %v", ents)
	}
	tbNoTemp(t, filepath.Join(dir, "exports"))
}

func TestTexBundle_ZipExtensionIsCaseInsensitive(t *testing.T) {
	s, dir := tbProject(t, nil)
	res := tbPipeline(t, s).Run(context.Background(), tbProfile(plCompMerged, "exports/{profileSlug}.ZIP"), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if names, _ := zipEntries(t, filepath.Join(dir, "exports", "print.ZIP")); len(names) != 4 {
		t.Errorf("entries = %v", names)
	}
}

func TestTexBundle_SplitPerNodeBundlesOnlyTheUnitsAssets(t *testing.T) {
	for _, ext := range []string{"", ".zip"} {
		t.Run("ext="+ext, func(t *testing.T) {
			s, dir := tbProject(t, nil)
			res := tbPipeline(t, s).Run(context.Background(), tbProfile(plCompSplit, "exports/{profileSlug}/{nodeSlug}"+ext), nil)
			if res.Err != nil {
				t.Fatalf("Err = %v", res.Err)
			}
			if len(res.Artifacts) != 2 || res.Artifacts[0].NodeSlug != "one" || res.Artifacts[1].NodeSlug != "two" {
				t.Fatalf("artifacts = %+v", res.Artifacts)
			}
			want := map[string][]string{
				"one": {"assets/fig/one.png", "main-one.tex", GeneratedPreambleFile},
				"two": {"assets/two.png", "main-two.tex", GeneratedPreambleFile},
			}
			for _, a := range res.Artifacts {
				var got []string
				if ext == "" {
					got = treeFiles(t, a.OutputPath)
				} else {
					got, _ = zipEntries(t, a.OutputPath)
				}
				if !slices.Equal(got, want[a.NodeSlug]) {
					t.Errorf("%s: files = %v, want %v", a.NodeSlug, got, want[a.NodeSlug])
				}
			}
			tbNoTemp(t, filepath.Join(dir, "exports", "print"))
		})
	}
}

func TestTexBundle_CustomPreambleIsCopied(t *testing.T) {
	s, _ := tbProject(t, nil)
	res := tbPipeline(t, s).Run(context.Background(), plCustom(tbProfile(plCompMerged, "exports/{profileSlug}.zip")), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	names, data := zipEntries(t, res.Artifacts[0].OutputPath)
	if !slices.Equal(names, []string{"assets/fig/one.png", "assets/two.png", "custom.tex", "main.tex"}) {
		t.Errorf("entries = %v", names)
	}
	if data["custom.tex"] != plCustomPreamble {
		t.Errorf("custom.tex = %q, want the project file verbatim", data["custom.tex"])
	}
	if !strings.Contains(data["main.tex"], `\documentclass`) || !strings.Contains(data["main.tex"], `\input{custom.tex}`) {
		t.Errorf("main.tex = %q", data["main.tex"])
	}
}

func TestTexBundle_EmptyAndBlankUnitsAreSkippedWithAWarning(t *testing.T) {
	s, dir := plProject(t, nil)
	for _, c := range []struct {
		name  string
		comp  string
		slugs []string
	}{
		{"empty group", plCompSplitEmpty, []string{"one"}},
		{"blank node", plCompSplitBlank, []string{"one"}},
		{"only empty", plCompEmpty, nil},
		{"only blank", plCompBlank, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			pattern := "exports/" + c.name + "/{nodeSlug}.zip"
			if len(c.slugs) == 0 {
				pattern = "exports/" + c.name + ".zip"
			}
			res := tbPipeline(t, s).Run(context.Background(), tbProfile(c.comp, pattern), nil)
			if res.Err != nil {
				t.Fatalf("Err = %v", res.Err)
			}
			var slugs []string
			for _, a := range res.Artifacts {
				slugs = append(slugs, a.NodeSlug)
			}
			if !slices.Equal(slugs, c.slugs) {
				t.Errorf("artifacts = %v, want %v", slugs, c.slugs)
			}
			if !hasDiag(res.Preflight, preflight.RunnerCode, preflight.SeverityWarning) {
				t.Errorf("no PF-RUN-000 warning: %+v", res.Preflight.Diagnostics)
			}
			if len(c.slugs) == 0 {
				if _, err := os.Lstat(filepath.Join(dir, "exports", c.name+".zip")); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("a bundle was written for a composition with no content: %v", err)
				}
			}
		})
	}
}

func TestTexBundle_BlockedPreflightWritesNothing(t *testing.T) {
	s, dir := tbProject(t, map[string]string{"preambles/custom.tex": "\\directlua{os.exit(1)}\n"})
	var prog progressRec
	res := tbPipeline(t, s).Run(context.Background(), plCustom(tbProfile(plCompMerged, "exports/{profileSlug}.zip")), prog.fn)
	if !errors.Is(res.Err, ErrPreflightBlocked) {
		t.Fatalf("Err = %v, want ErrPreflightBlocked", res.Err)
	}
	if !hasDiag(res.Preflight, "PF-DOC-006", preflight.SeverityError) || len(res.Artifacts) != 0 {
		t.Errorf("preflight %+v, artifacts %+v", res.Preflight, res.Artifacts)
	}
	if _, err := os.Lstat(filepath.Join(dir, "exports")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("exports/ was created for a blocked profile: %v", err)
	}
	if got := prog.distinct(); !slices.Equal(got, []string{StagePreflight}) {
		t.Errorf("stages = %v", got)
	}
}

func TestTexBundle_MissingAssetBlocksThroughPreflight(t *testing.T) {
	s, dir := tbProject(t, nil)
	if err := os.Remove(filepath.Join(dir, "assets", "two.png")); err != nil {
		t.Fatal(err)
	}
	res := tbPipeline(t, s).Run(context.Background(), tbProfile(plCompMerged, "exports/{profileSlug}.zip"), nil)
	if !errors.Is(res.Err, ErrPreflightBlocked) || !hasDiag(res.Preflight, "PF-AST-004", preflight.SeverityError) {
		t.Fatalf("Err = %v, diagnostics %+v", res.Err, res.Preflight.Diagnostics)
	}
}

func TestTexBundle_AssetSymlinkOutOfTheProjectIsRefused(t *testing.T) {
	s, dir := tbProject(t, nil)
	outside := filepath.Join(t.TempDir(), "secret.png")
	writeTestFile(t, outside, "secret")
	link := filepath.Join(dir, "assets", "two.png")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	plSymlink(t, outside, link)
	res := tbPipeline(t, s).Run(context.Background(), tbProfile(plCompMerged, "exports/{profileSlug}.zip"), nil)
	if res.Err == nil || len(res.Artifacts) != 0 {
		t.Fatalf("Err = %v, artifacts %+v: an asset leading outside the project must fail the export", res.Err, res.Artifacts)
	}
	if _, err := os.Lstat(filepath.Join(dir, "exports", "print.zip")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a bundle was written: %v", err)
	}
	tbNoTemp(t, filepath.Join(dir, "exports"))
}

func TestTexBundle_DirectoryOutputSafety(t *testing.T) {
	nodeFile := "nodes/" + plNodeOne + ".ast.json"
	cases := []struct {
		name    string
		pattern string
		keep    string // a file (slash path) that must stay untouched
		setup   func(t *testing.T, dir string)
		ok      bool
	}{
		{name: "missing", pattern: "exports/{profileSlug}", keep: "project.luz.json", ok: true},
		{name: "empty directory", pattern: "exports/{profileSlug}", keep: "project.luz.json", ok: true, setup: func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "exports", "print"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "non-empty directory", pattern: "exports/{profileSlug}", keep: "exports/print/keep.txt", setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "exports/print/keep.txt", "mine")
		}},
		{name: "previous bundle", pattern: "exports/{profileSlug}", keep: "exports/print/main.tex", setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "exports/print/main.tex", "old bundle")
		}},
		{name: "existing file", pattern: "exports/{profileSlug}", keep: "exports/print", setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "exports/print", "a file")
		}},
		{name: "symlink to empty directory", pattern: "exports/{profileSlug}", keep: "project.luz.json", setup: func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "exports", "real"), 0o755); err != nil {
				t.Fatal(err)
			}
			plSymlink(t, "real", filepath.Join(dir, "exports", "print"))
		}},
		{name: "symlinked parent into nodes", pattern: "out/{profileSlug}", keep: nodeFile, setup: func(t *testing.T, dir string) {
			plSymlink(t, "nodes", filepath.Join(dir, "out"))
		}},
		{name: "assets dir itself", pattern: "assets", keep: "assets/unused.png"},
		{name: "assets other case", pattern: "Assets", keep: "assets/unused.png"},
		{name: "nodes dir itself", pattern: "nodes", keep: nodeFile},
		{name: "inside preambles", pattern: "preambles/{profileSlug}", keep: "preambles/custom.tex"},
		{name: "inside build", pattern: "build/{profileSlug}", keep: "project.luz.json"},
		{name: "manifest", pattern: "project.luz.json", keep: "project.luz.json"},
		{name: "zip in nodes", pattern: "nodes/{profileSlug}.zip", keep: nodeFile},
		{name: "zip over a directory", pattern: "exports/{profileSlug}.zip", keep: "exports/print.zip/keep.txt", setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "exports/print.zip/keep.txt", "dir")
		}},
		{name: "zip over a symlink", pattern: "exports/{profileSlug}.zip", keep: "exports/real.zip", setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "exports/real.zip", "real")
			plSymlink(t, "real.zip", filepath.Join(dir, "exports", "print.zip"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, dir := tbProject(t, nil)
			if c.setup != nil {
				c.setup(t, dir)
			}
			before := readFile(t, filepath.Join(dir, filepath.FromSlash(c.keep)))
			res := tbPipeline(t, s).Run(context.Background(), tbProfile(plCompMerged, c.pattern), nil)
			if c.ok {
				if res.Err != nil || len(res.Artifacts) != 1 {
					t.Fatalf("Err = %v, artifacts %+v", res.Err, res.Artifacts)
				}
				if got := treeFiles(t, res.Artifacts[0].OutputPath); len(got) != 4 {
					t.Errorf("bundle = %v", got)
				}
			} else {
				if !errors.Is(res.Err, ErrInvalidProfile) || len(res.Artifacts) != 0 {
					t.Fatalf("Err = %v, artifacts %+v, want ErrInvalidProfile", res.Err, res.Artifacts)
				}
			}
			if after := readFile(t, filepath.Join(dir, filepath.FromSlash(c.keep))); after != before {
				t.Errorf("%s changed: %q -> %q", c.keep, before, after)
			}
			if ents := buildEntries(t, dir); len(ents) != 0 {
				t.Errorf("build entries = %v", ents)
			}
		})
	}
}

func TestTexBundle_PlaceRefusesANonEmptyDirectoryThatAppearedAfterTheCheck(t *testing.T) {
	_, dir := tbProject(t, nil)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	u := &bundleUnit{file: "main.tex", output: filepath.Join(dir, "exports", "print"), rel: filepath.Join("exports", "print"),
		files: []bundleFile{{name: "main.tex", data: []byte("x")}}}
	if err := stageBundle(context.Background(), root, u); err != nil {
		t.Fatal(err)
	}
	plWrite(t, dir, "exports/print/keep.txt", "mine")
	if err := placeBundle(root, u); err == nil {
		t.Fatal("placeBundle merged into a non-empty directory")
	}
	if got := treeFiles(t, filepath.Join(dir, "exports", "print")); !slices.Equal(got, []string{"keep.txt"}) {
		t.Errorf("destination = %v", got)
	}
	_ = root.RemoveAll(u.tmp)
}

// tbSnapshot describes every entry below dir: its kind and, for a file, its content.
func tbSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		got[p] = d.Type().String()
		if d.Type().IsRegular() {
			got[p] += readFile(t, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The second unit cannot be placed, because something appears at its output after the check: the
// first one is taken back (LW-182).
func TestTexBundle_AFailedPlacementTakesBackTheUnitsAlreadyPlaced(t *testing.T) {
	cases := []struct {
		name, ext, blocker string
		setup              func(t *testing.T, dir string)
	}{
		{name: "new directories", blocker: "two/keep.txt"},
		{name: "empty directory", blocker: "two/keep.txt", setup: func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, "one"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "new zips", ext: ".zip", blocker: "two.zip/keep.txt"},
		{name: "previous zip", ext: ".zip", blocker: "two.zip/keep.txt", setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "one.zip", "old")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, dir := tbProject(t, nil)
			out := filepath.Join(dir, "exports", "print")
			plWrite(t, out, "mine.txt", "mine")
			if c.setup != nil {
				c.setup(t, out)
			}
			first := filepath.Join(out, "one"+c.ext)
			prev, _ := os.Lstat(first)
			var before map[string]string
			progress := func(stage string, _ int) {
				if stage == StageCopy && before == nil {
					plWrite(t, out, c.blocker, "mine")
					before = map[string]string{}
					for p, v := range tbSnapshot(t, out) {
						if !strings.Contains(p, ".tmp.") {
							before[p] = v
						}
					}
				}
			}
			res := tbPipeline(t, s).Run(context.Background(), tbProfile(plCompSplit, "exports/{profileSlug}/{nodeSlug}"+c.ext), progress)
			if res.Err == nil || !strings.Contains(res.Err.Error(), "main-two.tex") || len(res.Artifacts) != 0 {
				t.Fatalf("Err = %v, artifacts %+v, want a failure of the second unit", res.Err, res.Artifacts)
			}
			if after := tbSnapshot(t, out); !maps.Equal(before, after) {
				t.Errorf("output directory changed:\n%v\nwant\n%v", after, before)
			}
			if c.ext != "" && prev != nil {
				if now, err := os.Lstat(first); err != nil || !os.SameFile(prev, now) {
					t.Errorf("%s is not the file that was there (%v)", first, err)
				}
			}
		})
	}
}

func TestTexBundle_ReplacedZipsLeaveNothingBehind(t *testing.T) {
	s, dir := tbProject(t, nil)
	out := filepath.Join(dir, "exports", "print")
	plWrite(t, out, "one.zip", "old")
	plWrite(t, out, "two.zip", "old")
	res := tbPipeline(t, s).Run(context.Background(), tbProfile(plCompSplit, "exports/{profileSlug}/{nodeSlug}.zip"), nil)
	if res.Err != nil || len(res.Artifacts) != 2 {
		t.Fatalf("Err = %v, artifacts %+v", res.Err, res.Artifacts)
	}
	for _, a := range res.Artifacts {
		zipEntries(t, a.OutputPath)
	}
	if got := treeFiles(t, out); !slices.Equal(got, []string{"one.zip", "two.zip"}) {
		t.Errorf("output directory = %v", got)
	}
}

func TestTexBundle_TakeBack(t *testing.T) {
	setup := func(t *testing.T) (*os.Root, string, *bundleUnit) {
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = root.Close() })
		writeTestFile(t, filepath.Join(dir, "a.zip"), "old")
		writeTestFile(t, filepath.Join(dir, "staged"), "new")
		u := &bundleUnit{file: "main.tex", output: filepath.Join(dir, "a.zip"), rel: "a.zip", zip: true, tmp: "staged"}
		if err := recordPrevious(root, u, true); err != nil {
			t.Fatal(err)
		}
		return root, dir, u
	}
	want := func(t *testing.T, dir, content string, names ...string) {
		t.Helper()
		if got := readFile(t, filepath.Join(dir, "a.zip")); got != content {
			t.Errorf("a.zip = %q, want %q", got, content)
		}
		if got := treeFiles(t, dir); !slices.Equal(got, names) {
			t.Errorf("files = %v, want %v", got, names)
		}
	}
	t.Run("not placed", func(t *testing.T) {
		root, dir, u := setup(t)
		if err := takeBackBundle(root, u); err != nil {
			t.Fatal(err)
		}
		want(t, dir, "old", "a.zip", "staged")
	})
	t.Run("moved away, as without hard links", func(t *testing.T) {
		root, dir, u := setup(t)
		if err := root.Remove("a.zip"); err != nil {
			t.Fatal(err)
		}
		if err := takeBackBundle(root, u); err != nil {
			t.Fatal(err)
		}
		want(t, dir, "old", "a.zip", "staged")
	})
	t.Run("replaced by someone else", func(t *testing.T) {
		root, dir, u := setup(t)
		if err := placeBundle(root, u); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(dir, "other"), "theirs")
		if err := root.Rename("other", "a.zip"); err != nil {
			t.Fatal(err)
		}
		if err := takeBackBundle(root, u); err != nil {
			t.Fatal(err)
		}
		want(t, dir, "theirs", "a.zip")
	})
	t.Run("previous file lost", func(t *testing.T) {
		root, _, u := setup(t)
		if err := placeBundle(root, u); err != nil {
			t.Fatal(err)
		}
		if err := root.Remove(u.prevFile); err != nil {
			t.Fatal(err)
		}
		if err := takeBackBundle(root, u); err == nil || !strings.Contains(err.Error(), u.prevFile) {
			t.Errorf("err = %v, want one naming %s", err, u.prevFile)
		}
	})
}

func TestCheckOutputTarget_DirectoryRefusesTheProjectRootAndReservedNames(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, out := range []string{dir, dir + string(filepath.Separator) + ".", filepath.Join(dir, "NODES"), filepath.Join(dir, "build"), filepath.Join(dir, "Preambles")} {
		if err := checkOutputTarget(root, dir, filepath.Clean(out), outputKind{dir: true}); !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("%s: err = %v, want ErrInvalidProfile", out, err)
		}
	}
	// A file output named like a reserved directory is only refused by its extension, as before.
	if err := checkOutputTarget(root, dir, filepath.Join(dir, "exports", "a.zip"), outputKind{ext: zipExt}); err != nil {
		t.Errorf("plain zip refused: %v", err)
	}
}

func TestTexBundle_OverlappingOutputsAreRefused(t *testing.T) {
	a := &bundleUnit{file: "main-one.tex", output: filepath.FromSlash("/p/exports/one")}
	b := &bundleUnit{file: "main-two.tex", output: filepath.FromSlash("/p/exports/one/two.zip")}
	c := &bundleUnit{file: "main-three.tex", output: filepath.FromSlash("/p/exports/ONE")}
	if err := checkDistinctBundles([]*bundleUnit{a, b}); !errors.Is(err, ErrInvalidProfile) {
		t.Errorf("nested: %v", err)
	}
	if err := checkDistinctBundles([]*bundleUnit{a, c}); !errors.Is(err, ErrInvalidProfile) {
		t.Errorf("same name in another case: %v", err)
	}
	d := &bundleUnit{file: "main-four.tex", output: filepath.FromSlash("/p/exports/one-two")}
	if err := checkDistinctBundles([]*bundleUnit{a, d}); err != nil {
		t.Errorf("siblings sharing a prefix: %v", err)
	}
}

func TestTexBundle_EntryNames(t *testing.T) {
	for name, want := range map[string]bool{
		"main.tex": true, "assets/a.png": true, "assets/fig/a.png": true,
		"": false, "/main.tex": false, "../main.tex": false, "assets/../x": false, "assets/./x": false,
		"assets//x": false, `assets\x`: false, "a\x00b": false, "assets/": false, ".": false,
	} {
		if got := validEntryName(name); got != want {
			t.Errorf("validEntryName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestTexBundle_BundleFilesRefusesUnsafeNames(t *testing.T) {
	asm := &TexAssembly{PreambleFile: GeneratedPreambleFile, Assets: []string{"assets/a.png"}}
	for _, c := range []struct {
		name   string
		unit   string
		pre    string
		assets []string
	}{
		{"traversal asset", "main.tex", GeneratedPreambleFile, []string{"assets/../project.luz.json"}},
		{"asset outside assets", "main.tex", GeneratedPreambleFile, []string{"nodes/x"}},
		{"unassembled asset", "main.tex", GeneratedPreambleFile, []string{"assets/b.png"}},
		{"preamble named assets", "main.tex", "Assets", nil},
		{"preamble path", "main.tex", "../p.tex", nil},
		{"same names", "main.tex", "MAIN.tex", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := *asm
			a.PreambleFile = c.pre
			if _, err := bundleFiles(TexUnit{FileName: c.unit}, &a, c.assets); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestTexBundle_ProfileErrors(t *testing.T) {
	s, dir := tbProject(t, nil)
	pdf := plProfile(plCompMerged)
	if res := tbPipeline(t, s).Run(context.Background(), pdf, nil); !errors.Is(res.Err, ErrInvalidProfile) {
		t.Errorf("pdf profile: %v", res.Err)
	}
	bad := tbProfile(plCompMerged, "../outside")
	if res := tbPipeline(t, s).Run(context.Background(), bad, nil); !errors.Is(res.Err, fsutil.ErrPathTraversal) {
		t.Errorf("escaping pattern: %v", res.Err)
	}
	if res := NewTexBundlePipeline(TexBundleDeps{}).Run(context.Background(), tbProfile(plCompMerged, "x"), nil); res.Err == nil {
		t.Error("missing deps accepted")
	}
	if _, err := os.Lstat(filepath.Join(dir, "exports")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("exports/ created: %v", err)
	}
}

func TestTexBundle_CancelledContextWritesNothing(t *testing.T) {
	s, dir := tbProject(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := tbPipeline(t, s).Run(ctx, tbProfile(plCompMerged, "exports/{profileSlug}.zip"), nil)
	if res.Err == nil || len(res.Artifacts) != 0 {
		t.Fatalf("Err = %v, artifacts %+v", res.Err, res.Artifacts)
	}
	if _, err := os.Lstat(filepath.Join(dir, "exports", "print.zip")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a bundle was written: %v", err)
	}
}

func TestTexBundle_ConcurrentRuns(t *testing.T) {
	s, dir := tbProject(t, nil)
	pl := tbPipeline(t, s)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pattern := "exports/{profileSlug}.zip" // every run replaces the same archive
			if i%2 == 1 {
				pattern = "exports/dir-" + string(rune('a'+i)) + "/{profileSlug}"
			}
			errs[i] = pl.Run(context.Background(), tbProfile(plCompMerged, pattern), nil).Err
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("run %d: %v", i, err)
		}
	}
	if names, _ := zipEntries(t, filepath.Join(dir, "exports", "print.zip")); len(names) != 4 {
		t.Errorf("entries = %v", names)
	}
	tbNoTemp(t, filepath.Join(dir, "exports"))
}

// TestTexBundleSmoke_ZipCompilesOutsideTheApp unpacks a zip bundle into an empty directory and
// compiles it with lualatex run directly (no app runner, no build workspace), proving the
// bundle is self-contained.
func TestTexBundleSmoke_ZipCompilesOutsideTheApp(t *testing.T) {
	bin := texSmoke(t, "lualatex")
	for _, c := range []struct {
		name string
		p    workspace.ExportProfile
		main string
	}{
		{"merged", tbProfile(plCompMerged, "exports/{profileSlug}.zip"), "main.tex"},
		{"custom_file", plCustom(tbProfile(plCompMerged, "exports/custom.zip")), "main.tex"},
		{"split", tbProfile(plCompSplit, "exports/split/{nodeSlug}.zip"), "main-two.tex"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// A custom preamble brings its own packages (D-37): this one loads graphicx for the images.
			s, _ := tbProject(t, map[string]string{"preambles/custom.tex": "\\usepackage{graphicx}\n" + plCustomPreamble})
			res := tbPipeline(t, s).Run(context.Background(), c.p, nil)
			if res.Err != nil {
				t.Fatalf("Err = %v", res.Err)
			}
			out := t.TempDir()
			tbUnzip(t, res.Artifacts[len(res.Artifacts)-1].OutputPath, out)
			cmd := exec.Command(bin, "-no-shell-escape", "-interaction=nonstopmode", "-halt-on-error", c.main)
			cmd.Dir = out
			cmd.Env = append(os.Environ(), "TEXMFVAR="+filepath.Join(out, ".texmf-var"))
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("lualatex: %v\n%s", err, tail(string(b), 3000))
			}
			pdf := strings.TrimSuffix(c.main, ".tex") + ".pdf"
			if head := readFile(t, filepath.Join(out, pdf)); !strings.HasPrefix(head, "%PDF-") {
				t.Fatalf("%s is not a PDF", pdf)
			}
		})
	}
}

// tbUnzip extracts the zip at p into dir, refusing any unsafe entry name.
func tbUnzip(t *testing.T, p, dir string) {
	t.Helper()
	zr, err := zip.OpenReader(p)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !validEntryName(f.Name) {
			t.Fatalf("unsafe entry %q", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		_, err = io.Copy(&b, rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// tbNoTemp fails if a staged .tmp. entry is left below dir.
func tbNoTemp(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.Contains(d.Name(), ".tmp.") {
			t.Errorf("staged entry left behind: %s", p)
		}
		return nil
	})
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
