package exporter

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// holdOpen opens path the way a viewer does: others can read it, but not replace it.
func holdOpen(t *testing.T, path string) func() {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = syscall.CloseHandle(h) }
}

// LW-293: an output open in another program is replaced once it is closed; while it stays open,
// the author is told so and the old file is kept.
func TestPlaceOutput_FileInUse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	out := filepath.Join(dir, "book.pdf")
	writeTestFile(t, filepath.Join(dir, "new"), "new")
	writeTestFile(t, out, "old")

	release := holdOpen(t, out)
	if err := placeOutput(root, "new", "book.pdf"); !errors.Is(err, ErrOutputInUse) || !strings.Contains(err.Error(), `"book.pdf"`) {
		t.Errorf("open all the time: %v, want ErrOutputInUse naming the file", err)
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != "old" {
		t.Errorf("book.pdf = %q, %v, want it kept", got, err)
	}
	time.AfterFunc(200*time.Millisecond, release)
	if err := placeOutput(root, "new", "book.pdf"); err != nil {
		t.Errorf("closed meanwhile: %v", err)
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != "new" {
		t.Errorf("book.pdf = %q, %v, want the new file", got, err)
	}
}

func TestEPUBPipeline_BookOpenInAnotherProgram(t *testing.T) {
	t.Parallel()
	s, dir := epProject(t, nil)
	plWrite(t, dir, "exports/b.epub", "old")
	defer holdOpen(t, filepath.Join(dir, "exports", "b.epub"))()
	res := epPipeline(s).Run(context.Background(), epProfile(plCompMerged, "exports/b.epub"), nil)
	if !errors.Is(res.Err, ErrOutputInUse) || len(res.Artifacts) != 0 {
		t.Errorf("Err = %v, artifacts %+v; want ErrOutputInUse", res.Err, res.Artifacts)
	}
	if got := treeFiles(t, filepath.Join(dir, "exports")); !slices.Equal(got, []string{"b.epub"}) {
		t.Errorf("exports/ = %v, want only the old book", got)
	}
}
