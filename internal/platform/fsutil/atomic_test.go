package fsutil

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/platform/ids"
)

var errInjected = errors.New("injected failure")

// failingFile wraps a real temp file and fails the chosen step.
type failingFile struct {
	f                              *os.File
	failWrite, failSync, failClose bool
}

func (w *failingFile) Write(p []byte) (int, error) {
	if w.failWrite {
		// Write part of the data first, like a disk-full error would.
		n, _ := w.f.Write(p[:len(p)/2])
		return n, errInjected
	}
	return w.f.Write(p)
}

func (w *failingFile) Sync() error {
	if w.failSync {
		return errInjected
	}
	return w.f.Sync()
}

func (w *failingFile) Close() error {
	err := w.f.Close()
	if w.failClose {
		return errInjected
	}
	return err
}

// tempFiles lists leftover temp files for path.
func tempFiles(t *testing.T, path string) []string {
	t.Helper()
	m, err := filepath.Glob(path + ".tmp.*")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAtomicWriteFile_CreatesAndReplaces(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "project.luz.json")

	if err := AtomicWriteFile(path, []byte("first"), 0o644); err != nil {
		t.Fatalf("create: %v", err)
	}
	if got := readFile(t, path); got != "first" {
		t.Fatalf("content = %q, want %q", got, "first")
	}
	if err := AtomicWriteFile(path, []byte("second, longer content"), 0o644); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if got := readFile(t, path); got != "second, longer content" {
		t.Fatalf("content = %q after replace", got)
	}
	if err := AtomicWriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("empty: %v", err)
	}
	if got := readFile(t, path); got != "" {
		t.Fatalf("content = %q, want empty", got)
	}
	if left := tempFiles(t, path); len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

func TestAtomicWriteFile_AppliesPerm(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits are not meaningful on Windows")
	}
	path := filepath.Join(t.TempDir(), "secret.json")
	if err := AtomicWriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 || mode&0o600 != 0o600 {
		t.Fatalf("mode = %v, want 0600 (after umask)", mode)
	}
}

func TestAtomicWriteFile_TempNameUsesULIDInSameDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "a.ast.json")
	var opened string
	a := osAtomicFS()
	open := a.openFile
	a.openFile = func(name string, flag int, perm fs.FileMode) (tempFile, error) {
		opened = name
		return open(name, flag, perm)
	}
	if err := a.writeFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	prefix := path + ".tmp."
	if !strings.HasPrefix(opened, prefix) || !ids.IsValid(strings.TrimPrefix(opened, prefix)) {
		t.Fatalf("temp file %q is not %s<ulid>", opened, prefix)
	}
}

func TestAtomicWriteFile_FailuresLeaveOriginalAndNoTemp(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		inject func(a *atomicFS)
	}{
		{"write fails", func(a *atomicFS) { wrapOpen(a, func(f *failingFile) { f.failWrite = true }) }},
		{"sync fails", func(a *atomicFS) { wrapOpen(a, func(f *failingFile) { f.failSync = true }) }},
		{"close fails", func(a *atomicFS) { wrapOpen(a, func(f *failingFile) { f.failClose = true }) }},
		{"rename fails", func(a *atomicFS) {
			a.rename = func(string, string) error { return errInjected }
		}},
		{"create fails", func(a *atomicFS) {
			a.openFile = func(string, int, fs.FileMode) (tempFile, error) { return nil, errInjected }
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "project.luz.json")
			if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
				t.Fatal(err)
			}
			a := osAtomicFS()
			tt.inject(&a)

			err := a.writeFile(path, []byte("replacement content"), 0o644)
			if !errors.Is(err, errInjected) {
				t.Fatalf("err = %v, want the injected failure", err)
			}
			if got := readFile(t, path); got != "original" {
				t.Fatalf("original changed to %q", got)
			}
			if left := tempFiles(t, path); len(left) != 0 {
				t.Fatalf("temp files left behind: %v", left)
			}
		})
	}
}

// wrapOpen makes a's openFile return a failingFile configured by cfg.
func wrapOpen(a *atomicFS, cfg func(*failingFile)) {
	a.openFile = func(name string, flag int, perm fs.FileMode) (tempFile, error) {
		f, err := os.OpenFile(name, flag, perm)
		if err != nil {
			return nil, err
		}
		ff := &failingFile{f: f}
		cfg(ff)
		return ff, nil
	}
}

func TestAtomicWriteFile_RemoveFailureIsReported(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "x.json")
	errRemove := errors.New("remove failed")
	a := osAtomicFS()
	a.rename = func(string, string) error { return errInjected }
	a.remove = func(string) error { return errRemove }

	err := a.writeFile(path, []byte("x"), 0o644)
	if !errors.Is(err, errInjected) || !errors.Is(err, errRemove) {
		t.Fatalf("err = %v, want both the rename and the remove failure", err)
	}
}

func TestAtomicWriteFile_RealRenameFailure(t *testing.T) {
	t.Parallel()
	// Renaming a file over a non-empty directory fails on every OS.
	path := filepath.Join(t.TempDir(), "target")
	if err := os.MkdirAll(filepath.Join(path, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWriteFile(path, []byte("x"), 0o644); err == nil {
		t.Fatal("expected rename over a non-empty directory to fail")
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		t.Fatalf("target directory disturbed: %v", err)
	}
	if left := tempFiles(t, path); len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

func TestAtomicWriteFile_MissingDirectory(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "no-such-dir", "f.json")
	err := AtomicWriteFile(path, []byte("x"), 0o644)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want fs.ErrNotExist", err)
	}
}

func TestAtomicWriteFile_ConcurrentWritersSamePath(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "session.json")
	const writers = 50
	payloads := make(map[string]bool, writers)
	for i := 0; i < writers; i++ {
		payloads[strings.Repeat(fmt.Sprintf("writer-%02d;", i), 200+i)] = true
	}

	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for p := range payloads {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			start := time.Now()
			err := AtomicWriteFile(path, []byte(p), 0o644)
			// On Windows the others can keep the file busy for the whole renameRetryTime on a slow
			// machine. Giving up after that is what AtomicWriteFile promises; sooner is a failure.
			if IsInUse(err) && time.Since(start) >= renameRetryTime*9/10 {
				t.Logf("a writer gave up: %v", err)
				err = nil
			}
			errs <- err
		}(p)
	}
	// Readers run alongside and must only ever see a complete payload.
	done := make(chan struct{})
	var readers sync.WaitGroup
	for r := 0; r < 4; r++ {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				if runtime.GOOS == "windows" {
					// An open reader blocks the rename there; readers that never pause
					// would starve the writers.
					time.Sleep(time.Millisecond)
				}
				b, err := os.ReadFile(path)
				if err != nil {
					continue // not created yet
				}
				if !payloads[string(b)] {
					errs <- fmt.Errorf("reader saw a partial file of %d bytes", len(b))
					return
				}
			}
		}()
	}
	wg.Wait()
	close(done)
	readers.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := readFile(t, path); !payloads[got] {
		t.Fatalf("final content (%d bytes) is not one of the payloads", len(got))
	}
	if left := tempFiles(t, path); len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

type goldenDoc struct {
	Version    int                       `json:"version"`
	Title      string                    `json:"title"`
	Empty      []string                  `json:"empty"`
	Tags       []string                  `json:"tags,omitempty"`
	PluginData map[string]map[string]any `json:"pluginData"`
}

const goldenJSON = `{
  "version": 1,
  "title": "Tom & Jerry <draft>",
  "empty": [],
  "pluginData": {
    "com.example.a": {
      "a": 1,
      "m": [
        true,
        null
      ],
      "z": "last"
    },
    "org.example.b": {}
  }
}
`

func TestWriteJSONAtomic_GoldenAndDeterministic(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	build := func(reverse bool) goldenDoc {
		// Insert map keys in different orders; output must not change.
		inner := map[string]any{}
		keys := []string{"z", "a", "m"}
		vals := map[string]any{"z": "last", "a": 1, "m": []any{true, nil}}
		if reverse {
			keys = []string{"m", "a", "z"}
		}
		for _, k := range keys {
			inner[k] = vals[k]
		}
		pd := map[string]map[string]any{}
		if reverse {
			pd["org.example.b"] = map[string]any{}
			pd["com.example.a"] = inner
		} else {
			pd["com.example.a"] = inner
			pd["org.example.b"] = map[string]any{}
		}
		return goldenDoc{Version: 1, Title: "Tom & Jerry <draft>", Empty: []string{}, PluginData: pd}
	}

	for i, reverse := range []bool{false, true, false} {
		path := filepath.Join(dir, fmt.Sprintf("doc-%d.json", i))
		if err := WriteJSONAtomic(path, build(reverse)); err != nil {
			t.Fatalf("WriteJSONAtomic: %v", err)
		}
		got := readFile(t, path)
		if !bytes.Equal([]byte(got), []byte(goldenJSON)) {
			t.Fatalf("run %d output differs from golden:\n--- got ---\n%s--- want ---\n%s", i, got, goldenJSON)
		}
	}
}

func TestWriteJSONAtomic_EncodeErrorWritesNothing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSONAtomic(path, map[string]any{"ch": make(chan int)}); err == nil {
		t.Fatal("expected an encoding error")
	}
	if got := readFile(t, path); got != "original" {
		t.Fatalf("original changed to %q", got)
	}
	if left := tempFiles(t, path); len(left) != 0 {
		t.Fatalf("temp files left behind: %v", left)
	}
}

// LW-291: Windows refuses to rename over a file in use, for a moment.
func TestRetryRename(t *testing.T) {
	t.Parallel()
	busy, denied := errors.New("busy"), errors.New("denied")
	transient := func(err error) bool { return errors.Is(err, busy) }

	calls := 0
	err := retryRename(func(string, string) error {
		if calls++; calls < 4 {
			return busy
		}
		return nil
	}, transient)("a", "b")
	if err != nil || calls != 4 {
		t.Errorf("busy three times: err = %v after %d calls, want success on call 4", err, calls)
	}

	calls = 0
	err = retryRename(func(string, string) error { calls++; return denied }, transient)("a", "b")
	if !errors.Is(err, denied) || calls != 1 {
		t.Errorf("lasting error: err = %v after %d calls, want it at once", err, calls)
	}

	start := time.Now()
	err = retryRename(func(string, string) error { return busy }, transient)("a", "b")
	if d := time.Since(start); !errors.Is(err, busy) || d < renameRetryTime/2 || d > 5*renameRetryTime {
		t.Errorf("always busy: err = %v after %v, want the error after about %v", err, d, renameRetryTime)
	}
}
