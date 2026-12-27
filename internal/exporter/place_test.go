package exporter

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

func TestOutputError(t *testing.T) {
	t.Parallel()
	rel := filepath.Join("exports", "book.pdf")
	cause := errors.New("access denied")
	inUse := func(err error) bool { return errors.Is(err, cause) }

	if err := outputError(rel, nil, inUse); err != nil {
		t.Errorf("no failure: %v", err)
	}
	err := outputError(rel, cause, inUse)
	want := `cannot write "exports/book.pdf": it is open in another program or write-protected; close it there and export again`
	if !errors.Is(err, ErrOutputInUse) || err.Error() != want {
		t.Errorf("in use: %v, want %s", err, want)
	}
	other := errors.New("disk full")
	if err := outputError(rel, other, inUse); errors.Is(err, ErrOutputInUse) || !errors.Is(err, other) {
		t.Errorf("other failure: %v, want it wrapped as it is", err)
	}
}

// Where the OS replaces an open file, an export over a book open in a viewer just works.
func TestPlaceOutput_ReplacesTheFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	writeTestFile(t, filepath.Join(dir, "new"), "new")
	writeTestFile(t, filepath.Join(dir, "book.pdf"), "old")
	if err := placeOutput(root, "new", "book.pdf"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "book.pdf")); err != nil || string(got) != "new" {
		t.Errorf("book.pdf = %q, %v", got, err)
	}
	if err := placeOutput(root, "missing", "book.pdf"); !errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrOutputInUse) {
		t.Errorf("missing staged file: %v", err)
	}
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
// first one is taken back (LW-182, LW-302).
func TestPipelines_AFailedPlacementTakesBackTheUnitsAlreadyPlaced(t *testing.T) {
	pdf := func(t *testing.T, s *wsvc.Service) Pipeline { return plPipeline(t, s, &fakeTex{}, 1) }
	pdfProfile := func(compID, pattern string) workspace.ExportProfile {
		p := plProfile(compID)
		p.OutputPattern = pattern
		return p
	}
	epub := func(_ *testing.T, s *wsvc.Service) Pipeline { return epPipeline(s) }
	cases := []struct {
		name, ext, blocker string
		setup              func(t *testing.T, dir string)
		pipeline           func(t *testing.T, s *wsvc.Service) Pipeline
		profile            func(compID, pattern string) workspace.ExportProfile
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
		{name: "new PDFs", ext: ".pdf", blocker: "two.pdf/keep.txt", pipeline: pdf, profile: pdfProfile},
		{name: "previous PDF", ext: ".pdf", blocker: "two.pdf/keep.txt", pipeline: pdf, profile: pdfProfile, setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "one.pdf", "old")
		}},
		{name: "new EPUBs", ext: ".epub", blocker: "two.epub/keep.txt", pipeline: epub, profile: epProfile},
		{name: "previous EPUB", ext: ".epub", blocker: "two.epub/keep.txt", pipeline: epub, profile: epProfile, setup: func(t *testing.T, dir string) {
			plWrite(t, dir, "one.epub", "old")
		}},
	}
	for _, c := range cases {
		if c.pipeline == nil {
			c.pipeline, c.profile = tbPipeline, tbProfile
		}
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
			res := c.pipeline(t, s).Run(context.Background(), c.profile(plCompSplit, "exports/{profileSlug}/{nodeSlug}"+c.ext), progress)
			if res.Err == nil || !strings.Contains(res.Err.Error(), "unit ") || len(res.Artifacts) != 0 {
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

// placeFixture is a project root holding a.zip ("old") and a staged file ("new") for it.
func placeFixture(t *testing.T) (*os.Root, string, *stagedOutput) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	writeTestFile(t, filepath.Join(dir, "a.zip"), "old")
	writeTestFile(t, filepath.Join(dir, "staged"), "new")
	return root, dir, &stagedOutput{output: filepath.Join(dir, "a.zip"), rel: "a.zip", tmp: "staged"}
}

func TestTakeBack(t *testing.T) {
	links := map[string]func(*os.Root, *stagedOutput) error{
		"hard link":    func(r *os.Root, o *stagedOutput) error { return recordPrevious(r, o, true) },
		"no hard link": movePrevious,
	}
	for name, record := range links {
		setup := func(t *testing.T) (*os.Root, string, *stagedOutput) {
			root, dir, o := placeFixture(t)
			if err := record(root, o); err != nil || o.prevFile == "" {
				t.Fatalf("previous version %q, err %v", o.prevFile, err)
			}
			return root, dir, o
		}
		place := func(t *testing.T, root *os.Root, o *stagedOutput) {
			t.Helper()
			if err := placeStaged(root, o); err != nil {
				t.Fatal(err)
			}
		}
		want := func(t *testing.T, dir string, files map[string]string) {
			t.Helper()
			got := map[string]string{}
			for _, f := range treeFiles(t, dir) {
				got[f] = readFile(t, filepath.Join(dir, f))
			}
			if !maps.Equal(got, files) {
				t.Errorf("files = %v, want %v", got, files)
			}
		}
		// kept fails unless the error names the previous version by a name no export removes.
		kept := func(t *testing.T, o *stagedOutput, err error) {
			t.Helper()
			if err == nil || !strings.Contains(err.Error(), o.prevFile) || !strings.HasPrefix(o.prevFile, "a.previous-") || filepath.Ext(o.prevFile) != ".zip" {
				t.Fatalf("err = %v, previous version %q", err, o.prevFile)
			}
		}
		t.Run(name+"/not placed", func(t *testing.T) {
			root, dir, o := setup(t)
			if err := takeBack(root, o); err != nil {
				t.Fatal(err)
			}
			want(t, dir, map[string]string{"a.zip": "old", "staged": "new"})
		})
		t.Run(name+"/placed", func(t *testing.T) {
			root, dir, o := setup(t)
			place(t, root, o)
			if err := takeBack(root, o); err != nil {
				t.Fatal(err)
			}
			want(t, dir, map[string]string{"a.zip": "old"})
		})
		t.Run(name+"/placed and gone", func(t *testing.T) {
			root, dir, o := setup(t)
			place(t, root, o)
			if err := root.Remove("a.zip"); err != nil {
				t.Fatal(err)
			}
			if err := takeBack(root, o); err != nil {
				t.Fatal(err)
			}
			want(t, dir, map[string]string{"a.zip": "old"})
		})
		t.Run(name+"/replaced by someone else", func(t *testing.T) {
			root, dir, o := setup(t)
			place(t, root, o)
			writeTestFile(t, filepath.Join(dir, "other"), "theirs")
			if err := root.Rename("other", "a.zip"); err != nil {
				t.Fatal(err)
			}
			err := takeBack(root, o)
			kept(t, o, err)
			want(t, dir, map[string]string{"a.zip": "theirs", o.prevFile: "old"})
		})
		// As on a disk where the file id says nothing: in doubt, both files stay.
		t.Run(name+"/not recognised", func(t *testing.T) {
			root, dir, o := setup(t)
			place(t, root, o)
			o.ours = nil
			err := takeBack(root, o)
			kept(t, o, err)
			want(t, dir, map[string]string{"a.zip": "new", o.prevFile: "old"})
			removeStaleTemps(root, "a.zip", false)
			want(t, dir, map[string]string{"a.zip": "new", o.prevFile: "old"})
		})
	}
	t.Run("nothing there before, not recognised", func(t *testing.T) {
		root, dir, o := placeFixture(t)
		if err := root.Remove("a.zip"); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(recordPrevious(root, o, true), placeStaged(root, o)); err != nil {
			t.Fatal(err)
		}
		o.ours = nil
		if err := takeBack(root, o); err == nil || !strings.Contains(err.Error(), `"a.zip"`) {
			t.Errorf("err = %v, want one naming the file that stays", err)
		}
		if got := readFile(t, filepath.Join(dir, "a.zip")); got != "new" {
			t.Errorf("a.zip = %q", got)
		}
	})
	t.Run("previous file lost", func(t *testing.T) {
		root, _, o := placeFixture(t)
		if err := recordPrevious(root, o, true); err != nil {
			t.Fatal(err)
		}
		if err := placeStaged(root, o); err != nil {
			t.Fatal(err)
		}
		if err := root.Remove(o.prevFile); err != nil {
			t.Fatal(err)
		}
		if err := takeBack(root, o); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("err = %v, want fs.ErrNotExist", err)
		}
	})
	t.Run("directory with special modes", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows has no such modes")
		}
		root, dir, o := placeFixture(t)
		mode := 0o777 | fs.ModeSetgid
		if err := root.Mkdir("d", 0o700); err != nil {
			t.Fatal(err)
		}
		if err := root.Mkdir("staged-d", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(dir, "d"), mode); err != nil {
			t.Fatal(err)
		}
		o.rel, o.tmp, o.dir = "d", "staged-d", true
		before, err := root.Lstat("d")
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(recordPrevious(root, o, true), placeStaged(root, o), takeBack(root, o)); err != nil {
			t.Fatal(err)
		}
		if after, err := root.Lstat("d"); err != nil || after.Mode() != before.Mode() {
			t.Errorf("mode = %v (%v), want %v", after.Mode(), err, before.Mode())
		}
	})
}

// The error of a file that cannot be moved aside names the output, not the new name.
func TestMovePrevious_ErrorNamesTheOutput(t *testing.T) {
	root, _, o := placeFixture(t)
	if err := root.Remove("a.zip"); err != nil {
		t.Fatal(err)
	}
	if err := movePrevious(root, o); err == nil || !strings.Contains(err.Error(), "write a.zip: ") || o.prevFile != "" {
		t.Errorf("err = %v, previous version %q", err, o.prevFile)
	}
}
