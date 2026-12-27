package fsutil_test

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// newRoot returns a fresh project root inside a temp dir, plus a sibling "outside" dir that
// symlink tests point at.
func newRoot(t *testing.T) (root, outside string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "project")
	outside = filepath.Join(base, "outside")
	for _, d := range []string{root, outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, outside
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks not supported here: %v", err)
	}
}

func TestSafeJoin_AcceptsNestedPaths(t *testing.T) {
	t.Parallel()
	root, _ := newRoot(t)
	if err := os.MkdirAll(filepath.Join(root, "nodes", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		rel  string
		want string // relative to root, slash-separated
	}{
		{"single file", "project.luz.json", "project.luz.json"},
		{"existing nested", "nodes/sub", "nodes/sub"},
		{"node document", "nodes/01JABCDEFGHJKMNPQRSTVWXYZ0.ast.json", "nodes/01JABCDEFGHJKMNPQRSTVWXYZ0.ast.json"},
		{"missing deep path", "assets/img/new/cover.png", "assets/img/new/cover.png"},
		{"dot segments cleaned", "./nodes/./sub/x", "nodes/sub/x"},
		{"double separators cleaned", "nodes//sub///x", "nodes/sub/x"},
		{"trailing separator", "nodes/", "nodes"},
		{"dots inside a name", "a..b/..c/d..e", "a..b/..c/d..e"},
		{"device-like names", "assets/console.png", "assets/console.png"},
		{"device prefix in a longer name", "assets/aux-notes.txt", "assets/aux-notes.txt"},
		{"COM0 and LPT10 are not devices", "COM0/LPT10.txt", "COM0/LPT10.txt"},
		{"dollar names", "CONIN/conout$x", "CONIN/conout$x"},
		{"hidden file", ".luz-workspace.json", ".luz-workspace.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := fsutil.SafeJoin(root, tt.rel)
			if err != nil {
				t.Fatalf("SafeJoin(%q) error: %v", tt.rel, err)
			}
			want := filepath.Join(root, filepath.FromSlash(tt.want))
			if got != want {
				t.Fatalf("SafeJoin(%q) = %q, want %q", tt.rel, got, want)
			}
		})
	}
}

func TestSafeJoin_EmptyAndDotNameRoot(t *testing.T) {
	t.Parallel()
	root, _ := newRoot(t)
	for _, rel := range []string{"", "."} {
		got, err := fsutil.SafeJoin(root, rel)
		if err != nil {
			t.Fatalf("SafeJoin(%q) error: %v", rel, err)
		}
		if got != root {
			t.Fatalf("SafeJoin(%q) = %q, want root %q", rel, got, root)
		}
	}
	// Root given with a trailing separator and dot segments is cleaned.
	got, err := fsutil.SafeJoin(root+string(filepath.Separator)+".", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != root {
		t.Fatalf("SafeJoin(root/., \"\") = %q, want %q", got, root)
	}
}

func TestSafeJoin_EmptyRootIsAnErrorButNotTraversal(t *testing.T) {
	t.Parallel()
	_, err := fsutil.SafeJoin("", "a")
	if err == nil {
		t.Fatal("SafeJoin(\"\", \"a\") error = nil")
	}
	if errors.Is(err, fsutil.ErrPathTraversal) {
		t.Fatalf("empty root reported as traversal: %v", err)
	}
}

func TestSafeJoin_RejectsLexicalEscapes(t *testing.T) {
	t.Parallel()
	root, _ := newRoot(t)

	tests := []struct {
		name string
		rel  string
	}{
		{"parent", ".."},
		{"parent file", "../x"},
		{"nested escape", "a/../../x"},
		{"dotdot that stays inside", "a/../b"},
		{"trailing dotdot", "a/.."},
		{"deep escape", "a/b/../../../../etc/passwd"},
		{"unix absolute", "/etc/passwd"},
		{"unix absolute into root", filepath.ToSlash(root) + "/x"},
		{"windows rooted", `\Windows\System32`},
		{"windows drive absolute", `C:\Windows\System32`},
		{"windows drive forward slash", "C:/Windows"},
		{"windows drive relative", "c:secret"},
		{"windows UNC", `\\server\share\x`},
		{"windows device path", `\\?\C:\x`},
		{"backslash parent", `..\x`},
		{"backslash nested escape", `a\..\..\x`},
		{"mixed separators escape", `a/..\..\x`},
		{"NUL byte", "a\x00b"},
		// LW-124: Win32 aliases and backslashes, refused on every OS.
		{"trailing dot", "assets/x."},
		{"trailing dot on a directory", "assets./x"},
		{"trailing space", "assets/x "},
		{"dotdot with a space", "assets/.. /x"},
		{"alternate data stream", "assets/a:b"},
		{"colon at the end", "notes:"},
		{"device", "assets/CON"},
		{"device lowercase", "assets/con"},
		{"device with extension", "assets/nul.txt"},
		{"device with two extensions", "aux.tar.gz"},
		{"device with trailing space before the dot", "assets/PRN .png"},
		{"COM port", "COM1"},
		{"LPT port with extension", "x/lpt9.log"},
		{"console input", "CONIN$"},
		{"console output mixed case", "a/ConOut$.txt"},
		{"superscript COM port", "com².txt"},
		{"superscript LPT port", "x/LPT³"},
		{"backslash inside", `nodes\x.json`},
		{"backslash only between names", `a\b`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := fsutil.SafeJoin(root, tt.rel)
			if !errors.Is(err, fsutil.ErrPathTraversal) {
				t.Fatalf("SafeJoin(%q) = (%q, %v), want ErrPathTraversal", tt.rel, got, err)
			}
			if got != "" {
				t.Fatalf("SafeJoin(%q) returned path %q alongside an error", tt.rel, got)
			}
		})
	}
}

func TestSafeJoin_Symlinks(t *testing.T) {
	t.Parallel()
	root, outside := newRoot(t)
	if err := os.MkdirAll(filepath.Join(root, "inner", "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "inner", "file.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := func(target, name string) { symlinkOrSkip(t, target, filepath.Join(root, name)) }

	link(outside, "out-dir")                                         // absolute link to a dir outside
	link(filepath.Join(outside, "secret.txt"), "out-file")           // final component escapes
	link(filepath.Join("..", "outside"), "out-rel")                  // relative link escaping
	link(filepath.Join(outside, "missing", "new.txt"), "out-dangle") // dangling, outside
	link(filepath.Join(root, "inner", "dir"), "in-dir")              // absolute link inside
	link(filepath.Join("inner", "file.txt"), "in-file")              // relative link inside
	link(filepath.Join("inner", "not-yet.txt"), "in-dangle")         // dangling, inside
	link("out-dir", "chain-out")                                     // inside -> inside -> outside
	link("in-dir", "chain-in")                                       // inside -> inside -> inside
	link("in-dangle", "chain-dangle-in")                             // inside -> dangling inside
	link("out-dangle", "chain-dangle-out")                           // inside -> dangling outside
	link("loop-b", "loop-a")                                         // cycle
	link("loop-a", "loop-b")

	t.Run("escapes are rejected", func(t *testing.T) {
		t.Parallel()
		for _, rel := range []string{
			"out-dir",              // existing prefix is the whole path
			"out-dir/secret.txt",   // existing prefix escapes
			"out-dir/new/file.txt", // existing prefix escapes, rest missing
			"out-file",             // final component escapes
			"out-rel",              // relative escaping link
			"out-rel/secret.txt",   //
			"out-dangle",           // dangling final component pointing outside
			"out-dangle/child",     //
			"chain-out/secret.txt", // chained links
			"chain-dangle-out",     // chain ending in a dangling outside link
		} {
			got, err := fsutil.SafeJoin(root, rel)
			if !errors.Is(err, fsutil.ErrPathTraversal) {
				t.Errorf("SafeJoin(%q) = (%q, %v), want ErrPathTraversal", rel, got, err)
			}
		}
	})

	t.Run("links that stay inside are accepted", func(t *testing.T) {
		t.Parallel()
		for _, rel := range []string{
			"in-dir",
			"in-dir/new.txt",
			"in-file",
			"in-dangle",
			"chain-in/x",
			"chain-dangle-in",
		} {
			got, err := fsutil.SafeJoin(root, rel)
			if err != nil {
				t.Errorf("SafeJoin(%q) error: %v", rel, err)
				continue
			}
			if want := filepath.Join(root, filepath.FromSlash(rel)); got != want {
				t.Errorf("SafeJoin(%q) = %q, want %q", rel, got, want)
			}
		}
	})

	t.Run("symlink cycle is an error", func(t *testing.T) {
		t.Parallel()
		if _, err := fsutil.SafeJoin(root, "loop-a/x"); err == nil {
			t.Fatal("SafeJoin through a symlink cycle returned no error")
		}
	})
}

func TestSafeJoin_RootThroughSymlink(t *testing.T) {
	t.Parallel()
	root, outside := newRoot(t)
	alias := filepath.Join(filepath.Dir(root), "alias")
	symlinkOrSkip(t, root, alias)
	symlinkOrSkip(t, outside, filepath.Join(root, "escape"))

	got, err := fsutil.SafeJoin(alias, "nodes/a.ast.json")
	if err != nil {
		t.Fatalf("SafeJoin via symlinked root: %v", err)
	}
	if want := filepath.Join(alias, "nodes", "a.ast.json"); got != want {
		t.Fatalf("got %q, want %q (spelled under the given root)", got, want)
	}
	if _, err := fsutil.SafeJoin(alias, "escape/secret.txt"); !errors.Is(err, fsutil.ErrPathTraversal) {
		t.Fatalf("escape via symlinked root: err = %v, want ErrPathTraversal", err)
	}
}

func TestSafeJoin_RootDoesNotExistYet(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "new-project")
	got, err := fsutil.SafeJoin(root, "project.luz.json")
	if err != nil {
		t.Fatalf("SafeJoin with missing root: %v", err)
	}
	if want := filepath.Join(root, "project.luz.json"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSafeJoin_FileUsedAsDirectoryIsNotTraversal(t *testing.T) {
	t.Parallel()
	root, _ := newRoot(t)
	if err := os.WriteFile(filepath.Join(root, "f"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := fsutil.SafeJoin(root, "f/x")
	if errors.Is(err, fsutil.ErrPathTraversal) {
		t.Fatalf("file-as-directory reported as traversal: %v", err)
	}
	if !errors.Is(err, syscall.ENOTDIR) {
		t.Fatalf("err = %v, want ENOTDIR", err)
	}
}

// LW-229: every symlink loop wraps ErrTooManySymlinks, so callers can tell a path
// problem from an I/O failure; neither is a traversal.
func TestSafeJoin_SymlinkLoopsAreTyped(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, l := range [][2]string{{"self", "self"}, {"a", "b"}, {"b", "a"}} {
		if err := os.Symlink(l[1], filepath.Join(root, l[0])); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
	}
	for _, rel := range []string{"self", "self/x.tex", "a", "a/x.tex"} {
		_, err := fsutil.SafeJoin(root, rel)
		if err == nil {
			t.Fatalf("%s: no error", rel)
		}
		if !errors.Is(err, fsutil.ErrTooManySymlinks) {
			t.Errorf("%s: %v, want ErrTooManySymlinks", rel, err)
		}
		if errors.Is(err, fsutil.ErrPathTraversal) {
			t.Errorf("%s: a loop is not a traversal: %v", rel, err)
		}
	}
}

func TestCheckRelPath(t *testing.T) {
	for _, ok := range []string{"", ".", "a/b.pdf", "a//./b"} {
		if err := fsutil.CheckRelPath(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"/a", "../a", "a/../b", `a\b`, "C:a", "a./b", "a /b", "nul.txt", "a\x00"} {
		if err := fsutil.CheckRelPath(bad); !errors.Is(err, fsutil.ErrPathTraversal) {
			t.Errorf("%q: err = %v, want ErrPathTraversal", bad, err)
		}
	}
}
