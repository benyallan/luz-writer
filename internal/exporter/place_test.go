package exporter

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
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
	want := `cannot write "exports/book.pdf": the file is open in another program or is write-protected; close it there and export again`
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
