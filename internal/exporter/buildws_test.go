package exporter

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

var runIDPattern = regexp.MustCompile(`^\d{8}T\d{6}Z-[0-9a-f]{6}$`)

// newProject returns a project root and a sibling "outside" directory, both inside t.TempDir.
func newProject(t *testing.T) (project, outside string) {
	t.Helper()
	base := t.TempDir()
	project = filepath.Join(base, "proj")
	outside = filepath.Join(base, "outside")
	for _, d := range []string{project, outside, filepath.Join(project, "assets", "fig")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(project, "assets", "a.png"), "A")
	writeTestFile(t, filepath.Join(project, "assets", "fig", "b.png"), "B")
	writeTestFile(t, filepath.Join(outside, "secret.png"), "SECRET")
	return project, outside
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks not available: %v", err)
		}
		t.Fatal(err)
	}
}

// snapshot lists every path below dir (relative, slash-separated) with its content for regular
// files, so a test can assert that nothing changed there.
func snapshot(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		entry := filepath.ToSlash(rel) + " " + d.Type().String()
		if d.Type().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			entry += " " + string(b)
		}
		out = append(out, entry)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

func assertSame(t *testing.T, what string, before, after []string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("%s changed:\nbefore %q\nafter  %q", what, before, after)
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("%s changed:\nbefore %q\nafter  %q", what, before, after)
		}
	}
}

func newWS(t *testing.T, project, profile string) *BuildWorkspace {
	t.Helper()
	ws, err := NewBuildWorkspace(project, profile)
	if err != nil {
		t.Fatalf("NewBuildWorkspace: %v", err)
	}
	t.Cleanup(func() { _ = ws.Cleanup() })
	return ws
}

func assertGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s still exists (err=%v)", path, err)
	}
}

func TestBuildWorkspace_NewCreatesUniqueDirUnderBuild(t *testing.T) {
	t.Parallel()
	project, _ := newProject(t)
	const profile = "01JPROFILE0000000000000000"
	const n = 32

	wss := make([]*BuildWorkspace, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { wss[i], errs[i] = NewBuildWorkspace(project, profile) })
	}
	wg.Wait()

	seen := map[string]bool{}
	for i, ws := range wss {
		if errs[i] != nil {
			t.Fatalf("workspace %d: %v", i, errs[i])
		}
		if ws.ProfileID != profile {
			t.Errorf("ProfileID = %q", ws.ProfileID)
		}
		if !runIDPattern.MatchString(ws.RunID) {
			t.Errorf("RunID %q does not match %s", ws.RunID, runIDPattern)
		}
		want := filepath.Join(project, "build", profile+"-"+ws.RunID)
		if ws.Dir != want {
			t.Errorf("Dir = %q, want %q", ws.Dir, want)
		}
		if seen[ws.Dir] {
			t.Fatalf("two workspaces share %s", ws.Dir)
		}
		seen[ws.Dir] = true
		if info, err := os.Stat(ws.Dir); err != nil || !info.IsDir() {
			t.Fatalf("Dir %s not created: %v", ws.Dir, err)
		}
	}
	for _, ws := range wss {
		if err := ws.Cleanup(); err != nil {
			t.Fatalf("Cleanup: %v", err)
		}
		assertGone(t, ws.Dir)
	}
	entries, err := os.ReadDir(filepath.Join(project, "build"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("build/ not empty after cleanup: %v %v", entries, err)
	}
}

func TestBuildWorkspace_CleanupIdempotentAndClosesWorkspace(t *testing.T) {
	t.Parallel()
	project, _ := newProject(t)
	ws := newWS(t, project, "p")
	if err := ws.WriteFile("main.tex", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := ws.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if err := ws.Cleanup(); err != nil {
		t.Fatalf("second Cleanup: %v", err)
	}
	assertGone(t, ws.Dir)
	if err := ws.WriteFile("main.tex", []byte("x")); !errors.Is(err, ErrWorkspaceClosed) {
		t.Fatalf("WriteFile after Cleanup: %v", err)
	}
	if err := ws.LinkAssets(project, []string{"assets/a.png"}); !errors.Is(err, ErrWorkspaceClosed) {
		t.Fatalf("LinkAssets after Cleanup: %v", err)
	}
	assertGone(t, ws.Dir)
}

func TestBuildWorkspace_CloseKeepsFiles(t *testing.T) {
	t.Parallel()
	project, _ := newProject(t)
	ws := newWS(t, project, "p")
	if err := ws.WriteFile("main.log", []byte("x")); err != nil {
		t.Fatal(err)
	}
	root, buildRoot := ws.root, ws.buildRoot
	for range 2 {
		if err := ws.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for name, r := range map[string]*os.Root{"run directory": root, "build": buildRoot} {
		if _, err := r.Stat("."); !errors.Is(err, os.ErrClosed) {
			t.Errorf("the handle on %s is still open: %v", name, err)
		}
	}
	if err := ws.WriteFile("main.tex", nil); !errors.Is(err, ErrWorkspaceClosed) {
		t.Errorf("WriteFile after Close: %v", err)
	}
	if err := ws.Cleanup(); err != nil {
		t.Errorf("Cleanup after Close: %v", err)
	}
	if got := readFile(t, filepath.Join(ws.Dir, "main.log")); got != "x" {
		t.Errorf("main.log = %q", got)
	}
}

func TestBuildWorkspace_ZeroValueIsClosed(t *testing.T) {
	t.Parallel()
	var ws BuildWorkspace
	if err := ws.WriteFile("main.tex", nil); !errors.Is(err, ErrWorkspaceClosed) {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := ws.LinkAssets(t.TempDir(), nil); !errors.Is(err, ErrWorkspaceClosed) {
		t.Fatalf("LinkAssets: %v", err)
	}
	if err := ws.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
}

func TestBuildWorkspace_NewRejectsBadProfileID(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"", ".", "..", "../x", "a/b", `a\b`, "/abs", "a\x00b"} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			project, outside := newProject(t)
			before := snapshot(t, filepath.Dir(project))
			ws, err := NewBuildWorkspace(project, id)
			if !errors.Is(err, fsutil.ErrPathTraversal) {
				t.Fatalf("NewBuildWorkspace(%q) = %v, %v; want ErrPathTraversal", id, ws, err)
			}
			assertSame(t, "temp tree", before, snapshot(t, filepath.Dir(project)))
			_ = outside
		})
	}
}

func TestBuildWorkspace_NewRejectsBuildSymlinkOutside(t *testing.T) {
	t.Parallel()
	project, outside := newProject(t)
	symlinkOrSkip(t, outside, filepath.Join(project, "build"))
	before := snapshot(t, outside)
	ws, err := NewBuildWorkspace(project, "p")
	if !errors.Is(err, fsutil.ErrPathTraversal) {
		t.Fatalf("NewBuildWorkspace = %v, %v; want ErrPathTraversal", ws, err)
	}
	assertSame(t, "outside", before, snapshot(t, outside))
}

func TestBuildWorkspace_NewFailsOnMissingProject(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "nope")
	if _, err := NewBuildWorkspace(missing, "p"); err == nil {
		t.Fatal("want error for a missing project root")
	}
	if _, err := NewBuildWorkspace("", "p"); err == nil {
		t.Fatal("want error for an empty project root")
	}
	assertGone(t, missing)
}

func TestBuildWorkspace_WriteFile(t *testing.T) {
	t.Parallel()
	project, _ := newProject(t)
	ws := newWS(t, project, "p")
	files := map[string]string{
		"main.tex":               "\\documentclass{book}",
		"preamble.generated.tex": "%p",
		"sub/dir/main-x.tex":     "x",
	}
	for name, content := range files {
		if err := ws.WriteFile(name, []byte(content)); err != nil {
			t.Fatalf("WriteFile(%q): %v", name, err)
		}
	}
	if err := ws.WriteFile("main.tex", []byte("v2")); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	files["main.tex"] = "v2"
	for name, content := range files {
		got, err := os.ReadFile(filepath.Join(ws.Dir, filepath.FromSlash(name)))
		if err != nil || string(got) != content {
			t.Fatalf("%s = %q, %v; want %q", name, got, err, content)
		}
	}
	matches, _ := filepath.Glob(filepath.Join(ws.Dir, "*.tmp.*"))
	if len(matches) != 0 {
		t.Fatalf("temp files left: %v", matches)
	}
}

func TestBuildWorkspace_WriteFileRejectsEscapes(t *testing.T) {
	t.Parallel()
	names := []string{
		"../x.tex",
		"../../outside/secret.png",
		"a/../b.tex",
		"/etc/passwd",
		`C:\x.tex`,
		`\x.tex`,
		"a\x00b",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			project, _ := newProject(t)
			ws := newWS(t, project, "p")
			base := filepath.Dir(project)
			before := snapshot(t, base)
			if err := ws.WriteFile(name, []byte("pwned")); !errors.Is(err, fsutil.ErrPathTraversal) {
				t.Fatalf("WriteFile(%q) = %v; want ErrPathTraversal", name, err)
			}
			assertSame(t, "temp tree", before, snapshot(t, base))
		})
	}
	t.Run("root itself", func(t *testing.T) {
		t.Parallel()
		project, _ := newProject(t)
		ws := newWS(t, project, "p")
		for _, name := range []string{"", "."} {
			if err := ws.WriteFile(name, []byte("x")); err == nil {
				t.Fatalf("WriteFile(%q) succeeded", name)
			}
		}
	})
}

func TestBuildWorkspace_WriteFileRejectsSymlinkedDirOutside(t *testing.T) {
	t.Parallel()
	project, outside := newProject(t)
	ws := newWS(t, project, "p")
	symlinkOrSkip(t, outside, filepath.Join(ws.Dir, "out"))
	before := snapshot(t, outside)
	for _, name := range []string{"out/secret.png", "out/new.tex", "out/deep/new.tex"} {
		if err := ws.WriteFile(name, []byte("pwned")); !errors.Is(err, fsutil.ErrPathTraversal) {
			t.Fatalf("WriteFile(%q) = %v; want ErrPathTraversal", name, err)
		}
	}
	assertSame(t, "outside", before, snapshot(t, outside))
}

func TestBuildWorkspace_LinkAssetsPlacesReadOnlyCopies(t *testing.T) {
	t.Parallel()
	project, _ := newProject(t)
	ws := newWS(t, project, "p")
	if err := ws.LinkAssets(project, []string{"assets/fig/b.png", "assets/a.png", "assets/a.png"}); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]string{"assets/a.png": "A", "assets/fig/b.png": "B"} {
		p := filepath.Join(ws.Dir, filepath.FromSlash(rel))
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			t.Errorf("%s is %s, want a regular file (never a symlink)", rel, info.Mode())
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o444 &&
			info.Mode().Perm()&0o222 != 0 {
			t.Errorf("%s mode %s, want read-only", rel, info.Mode())
		}
		if got, err := os.ReadFile(p); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", rel, got, err, want)
		}
	}
	// Placing the same asset again is an error, not a silent overwrite.
	if err := ws.LinkAssets(project, []string{"assets/a.png"}); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("relink = %v; want ErrExist", err)
	}
	if err := ws.Cleanup(); err != nil {
		t.Fatalf("Cleanup of read-only copies: %v", err)
	}
	assertGone(t, ws.Dir)
}

// TestBuildWorkspace_WriteThroughPlacedAssetKeepsProjectFile reproduces the review finding on
// PR #55: TeX with openout_any=p may still \openout a relative assets/ path in the build
// directory. Whatever is written there must never reach the project file.
func TestBuildWorkspace_WriteThroughPlacedAssetKeepsProjectFile(t *testing.T) {
	t.Parallel()
	project, outside := newProject(t)
	ws := newWS(t, project, "p")
	if err := ws.LinkAssets(project, []string{"assets/a.png", "assets/fig/b.png"}); err != nil {
		t.Fatal(err)
	}
	projAssets := filepath.Join(project, "assets")
	projBefore := snapshot(t, projAssets)
	outBefore := snapshot(t, outside)
	for _, rel := range []string{"assets/a.png", "assets/fig/b.png"} {
		placed := filepath.Join(ws.Dir, filepath.FromSlash(rel))
		src := filepath.Join(project, filepath.FromSlash(rel))
		if pi, err1 := os.Stat(placed); err1 == nil {
			if si, err2 := os.Stat(src); err2 == nil && os.SameFile(pi, si) {
				t.Fatalf("%s in the build dir is the project file itself", rel)
			}
		}
		// Open for writing as TeX would (\openout truncates). As non-root this fails on the
		// read-only copy; as root it succeeds, so force it and check the project afterwards.
		if f, err := os.OpenFile(placed, os.O_WRONLY|os.O_TRUNC, 0); err == nil {
			_, _ = f.WriteString("pwned")
			_ = f.Close()
		}
		if err := os.Chmod(placed, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(placed, []byte("pwned"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(placed); string(got) != "pwned" {
			t.Fatalf("write to placed %s did not land: %q", rel, got)
		}
	}
	assertSame(t, "project assets", projBefore, snapshot(t, projAssets))
	assertSame(t, "outside", outBefore, snapshot(t, outside))
}

func TestBuildWorkspace_LinkAssetsRejectsEscapes(t *testing.T) {
	t.Parallel()
	rels := []string{
		"../outside/secret.png",
		"assets/../../outside/secret.png",
		"assets/../nodes/x.ast.json",
		"/etc/passwd",
		`C:\x.png`,
		`assets\a.png`,
		"assets",
		"assets/",
		"assets//a.png",
		"assets/./a.png",
		"nodes/x.ast.json",
		"project.luz.json",
		"",
	}
	for _, rel := range rels {
		t.Run(rel, func(t *testing.T) {
			t.Parallel()
			project, _ := newProject(t)
			ws := newWS(t, project, "p")
			base := filepath.Dir(project)
			before := snapshot(t, base)
			// A valid entry next to the bad one: nothing at all may be linked.
			err := ws.LinkAssets(project, []string{"assets/a.png", rel})
			if !errors.Is(err, fsutil.ErrPathTraversal) {
				t.Fatalf("LinkAssets(%q) = %v; want ErrPathTraversal", rel, err)
			}
			assertSame(t, "temp tree", before, snapshot(t, base))
		})
	}
}

func TestBuildWorkspace_LinkAssetsRejectsSourceSymlinkOutside(t *testing.T) {
	t.Parallel()
	project, outside := newProject(t)
	symlinkOrSkip(t, filepath.Join(outside, "secret.png"), filepath.Join(project, "assets", "evil.png"))
	symlinkOrSkip(t, outside, filepath.Join(project, "assets", "evildir"))
	ws := newWS(t, project, "p")
	for _, rel := range []string{"assets/evil.png", "assets/evildir/secret.png"} {
		if err := ws.LinkAssets(project, []string{rel}); !errors.Is(err, fsutil.ErrPathTraversal) {
			t.Fatalf("LinkAssets(%q) = %v; want ErrPathTraversal", rel, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(ws.Dir, "assets")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("assets/ created in workspace: %v", err)
	}
}

func TestBuildWorkspace_LinkAssetsRejectsWorkspaceSymlinkOutside(t *testing.T) {
	t.Parallel()
	project, outside := newProject(t)
	ws := newWS(t, project, "p")
	symlinkOrSkip(t, outside, filepath.Join(ws.Dir, "assets"))
	before := snapshot(t, outside)
	if err := ws.LinkAssets(project, []string{"assets/a.png"}); !errors.Is(err, fsutil.ErrPathTraversal) {
		t.Fatalf("LinkAssets = %v; want ErrPathTraversal", err)
	}
	assertSame(t, "outside", before, snapshot(t, outside))
}

func TestBuildWorkspace_LinkAssetsSourceErrors(t *testing.T) {
	t.Parallel()
	project, _ := newProject(t)
	ws := newWS(t, project, "p")
	for _, rel := range []string{"assets/missing.png", "assets/fig"} {
		err := ws.LinkAssets(project, []string{rel})
		if err == nil || errors.Is(err, fsutil.ErrPathTraversal) {
			t.Fatalf("LinkAssets(%q) = %v; want a non-traversal error", rel, err)
		}
	}
}

func TestBuildWorkspace_WriteFileReplacesAssetCopy(t *testing.T) {
	t.Parallel()
	project, _ := newProject(t)
	ws := newWS(t, project, "p")
	if err := ws.LinkAssets(project, []string{"assets/a.png"}); err != nil {
		t.Fatal(err)
	}
	if err := ws.WriteFile("assets/a.png", []byte("new")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(project, "assets", "a.png")); string(got) != "A" {
		t.Fatalf("project asset modified: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(ws.Dir, "assets", "a.png")); string(got) != "new" {
		t.Fatalf("workspace file = %q", got)
	}
}

func TestBuildWorkspace_CleanupAfterErrorKeepsProjectIntact(t *testing.T) {
	t.Parallel()
	project, outside := newProject(t)
	ws := newWS(t, project, "p")
	projBefore := snapshot(t, filepath.Join(project, "assets"))
	outBefore := snapshot(t, outside)

	if err := ws.WriteFile("main.tex", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := ws.LinkAssets(project, []string{"assets/a.png"}); err != nil {
		t.Fatal(err)
	}
	// The second asset fails part way (missing source): a.png from the first call stays linked
	// until Cleanup.
	if err := ws.LinkAssets(project, []string{"assets/fig/b.png", "assets/zzz-missing.png"}); err == nil {
		t.Fatal("want error for a missing asset")
	}
	if err := ws.Cleanup(); err != nil {
		t.Fatal(err)
	}
	assertGone(t, ws.Dir)
	assertSame(t, "project assets", projBefore, snapshot(t, filepath.Join(project, "assets")))
	assertSame(t, "outside", outBefore, snapshot(t, outside))
}

func TestBuildWorkspace_CleanupOnCancel(t *testing.T) {
	t.Parallel()
	project, _ := newProject(t)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan *BuildWorkspace, 1)

	// run mimics a pipeline step: it owns the workspace, defers Cleanup, and stops when ctx is
	// cancelled between steps.
	run := func(ctx context.Context) error {
		ws, err := NewBuildWorkspace(project, "p")
		if err != nil {
			return err
		}
		defer ws.Cleanup()
		if err := ws.LinkAssets(project, []string{"assets/a.png"}); err != nil {
			return err
		}
		started <- ws
		for i := 0; ; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := ws.WriteFile("main.tex", bytes.Repeat([]byte("x"), i%64)); err != nil {
				return err
			}
			time.Sleep(time.Millisecond)
		}
	}
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	ws := <-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("run = %v; want context.Canceled", err)
	}
	assertGone(t, ws.Dir)
	if got, _ := os.ReadFile(filepath.Join(project, "assets", "a.png")); string(got) != "A" {
		t.Fatalf("project asset = %q", got)
	}
}

func TestBuildWorkspace_ConcurrentWritesAndCleanup(t *testing.T) {
	t.Parallel()
	project, _ := newProject(t)
	ws := newWS(t, project, "p")
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			err := ws.WriteFile("main.tex", []byte{byte(i)})
			if err != nil && !errors.Is(err, ErrWorkspaceClosed) {
				t.Errorf("WriteFile: %v", err)
			}
		})
	}
	wg.Go(func() {
		if err := ws.Cleanup(); err != nil {
			t.Errorf("Cleanup: %v", err)
		}
	})
	wg.Wait()
	assertGone(t, ws.Dir)
}

func TestNewRunID(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 15, 4, 5, 0, time.FixedZone("BRT", -3*3600))
	id, err := newRunID(now)
	if err != nil {
		t.Fatal(err)
	}
	if !runIDPattern.MatchString(id) || id[:16] != "20261210T180405Z" {
		t.Fatalf("newRunID = %q", id)
	}
	other, _ := newRunID(now)
	if other == id {
		// 1 in 2^24; a repeat on the second draw almost surely means the suffix is not random.
		t.Fatalf("two run ids for the same instant are equal: %q", id)
	}
}

func TestBuildWorkspace_CleanupOnPanic(t *testing.T) {
	t.Parallel()
	project, _ := newProject(t)
	var dir string
	func() {
		defer func() {
			if r := recover(); r != "boom" {
				t.Fatalf("recover() = %v; want boom", r)
			}
		}()
		ws, err := NewBuildWorkspace(project, "p")
		if err != nil {
			t.Fatal(err)
		}
		defer ws.Cleanup()
		dir = ws.Dir
		if err := ws.LinkAssets(project, []string{"assets/a.png"}); err != nil {
			t.Fatal(err)
		}
		if err := ws.WriteFile("main.tex", []byte("x")); err != nil {
			t.Fatal(err)
		}
		panic("boom")
	}()
	if dir == "" {
		t.Fatal("workspace not created")
	}
	assertGone(t, dir)
	if got, _ := os.ReadFile(filepath.Join(project, "assets", "a.png")); string(got) != "A" {
		t.Fatalf("project asset = %q", got)
	}
}
