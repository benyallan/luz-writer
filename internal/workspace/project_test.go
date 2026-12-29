package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// listTree returns every entry below dir as slash-separated relative paths, directories with a
// trailing "/", sorted.
func listTree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			rel += "/"
		}
		out = append(out, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// createProject creates a project in a fresh temp dir with a new Service.
func createProject(t *testing.T) (*Service, string, *workspace.ProjectManifest) {
	t.Helper()
	s := NewService(nil, nil)
	dir := filepath.Join(t.TempDir(), "book")
	t.Cleanup(func() { _ = s.Close() }) // after TempDir, so it runs first: Windows keeps a folder in use
	m, err := s.Create(dir, "My Book", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return s, dir, m
}

// rewriteManifest decodes dir/project.luz.json, applies edit and writes it back.
func rewriteManifest(t *testing.T, dir string, edit func(*workspace.ProjectManifest)) {
	t.Helper()
	path := filepath.Join(dir, manifestFile)
	m := readManifest(t, path)
	edit(&m)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeEmptyNode(t *testing.T, dir, id string) {
	t.Helper()
	data, err := json.Marshal(ast.NewEmptyDocument(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, nodesDir, id+nodeFileSuffix), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestService_CreateWritesExactLayout(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)

	node := m.Tree[0]
	want := []string{
		".gitignore",
		"assets/",
		"exports/",
		"nodes/",
		"nodes/" + node.ID + ".ast.json",
		"preambles/",
		"project.luz.json",
	}
	if got := listTree(t, dir); !reflect.DeepEqual(got, want) {
		t.Fatalf("layout = %v, want %v", got, want)
	}

	if err := workspace.ValidateManifest(*m); err != nil {
		t.Fatalf("returned manifest is invalid: %v", err)
	}
	onDisk := readManifest(t, filepath.Join(dir, manifestFile))
	if err := workspace.ValidateManifest(onDisk); err != nil {
		t.Fatalf("manifest on disk is invalid: %v", err)
	}
	if !reflect.DeepEqual(onDisk, *m) {
		t.Fatalf("manifest on disk = %+v, returned = %+v", onDisk, *m)
	}

	if m.SchemaVersion != workspace.SchemaVersion || m.Title != "My Book" || m.DefaultLanguage != "pt-BR" {
		t.Fatalf("header = %q %q %q", m.SchemaVersion, m.Title, m.DefaultLanguage)
	}
	if !ids.IsValid(m.ProjectID) {
		t.Fatalf("projectId %q is not a ULID", m.ProjectID)
	}
	if m.EngineConfig.DefaultEngine != "lualatex" || m.EngineConfig.PreambleOptions == nil || m.EngineConfig.CustomPreambleFile != nil {
		t.Fatalf("engineConfig = %+v", m.EngineConfig)
	}
	if len(m.Tree) != 1 {
		t.Fatalf("tree has %d nodes, want 1", len(m.Tree))
	}
	if node.Title != "Untitled" || node.Slug != "untitled" || node.Role != "chapter" || !node.HasContent ||
		node.ExcludeFromDefaultBuild || len(node.Children) != 0 {
		t.Fatalf("first node = %+v", node)
	}
	if len(m.Compositions) != 1 {
		t.Fatalf("compositions = %+v", m.Compositions)
	}
	c := m.Compositions[0]
	if c.Name != "Full work" || c.Mode != workspace.ModeMerged || c.Selection.Strategy != workspace.StrategyAll ||
		len(c.Selection.NodeIDs) != 0 {
		t.Fatalf("default composition = %+v", c)
	}
	if len(m.ExportProfiles) != 0 || len(m.Authors) != 0 {
		t.Fatalf("exportProfiles = %v, authors = %v", m.ExportProfiles, m.Authors)
	}

	gi, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil || string(gi) != ".luz-workspace.json\n.luz-workspace.old.json\n" {
		t.Fatalf(".gitignore = %q, %v", gi, err)
	}

	doc, err := s.Docs().Load(node.ID)
	if err != nil {
		t.Fatalf("Load first node: %v", err)
	}
	if !reflect.DeepEqual(doc, ast.NewEmptyDocument(node.ID)) {
		t.Fatalf("first node document = %+v", doc)
	}

	active, err := s.Active()
	if err != nil || !reflect.DeepEqual(active, m) {
		t.Fatalf("Active = %+v, %v", active, err)
	}
	root, err := s.Root()
	if err != nil || root != dir {
		t.Fatalf("Root = %q, %v, want %q", root, err, dir)
	}
}

func TestService_CreateUsesGivenLanguageAndEmptyDir(t *testing.T) {
	t.Parallel()
	s := NewService(nil, nil)
	dir := t.TempDir()                  // exists and is empty
	t.Cleanup(func() { _ = s.Close() }) // after TempDir, so it runs first: Windows keeps a folder in use
	m, err := s.Create(dir, "Livro", "en-US")
	if err != nil {
		t.Fatalf("Create in empty dir: %v", err)
	}
	if m.DefaultLanguage != "en-US" {
		t.Fatalf("defaultLanguage = %q", m.DefaultLanguage)
	}
}

func TestService_CreateRejectsNonEmptyDir(t *testing.T) {
	t.Parallel()
	s, firstDir, first := createProject(t)

	nonEmpty := t.TempDir()
	if err := os.WriteFile(filepath.Join(nonEmpty, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	for name, dir := range map[string]string{"non-empty dir": nonEmpty, "regular file": file, "existing project": firstDir} {
		before := listTree(t, filepath.Dir(dir))
		if _, err := s.Create(dir, "Other", ""); !errors.Is(err, ErrProjectExists) {
			t.Fatalf("%s: err = %v, want ErrProjectExists", name, err)
		}
		if got := listTree(t, filepath.Dir(dir)); !reflect.DeepEqual(got, before) {
			t.Fatalf("%s: disk changed: %v -> %v", name, before, got)
		}
	}

	active, err := s.Active()
	if err != nil || active.ProjectID != first.ProjectID {
		t.Fatalf("a failed Create changed the active project: %+v, %v", active, err)
	}
}

func TestService_CreateThenOpenRoundTrips(t *testing.T) {
	t.Parallel()
	_, dir, created := createProject(t)

	s := NewService(nil, nil)
	t.Cleanup(func() { _ = s.Close() })
	opened, err := s.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !reflect.DeepEqual(opened, created) {
		t.Fatalf("opened = %+v, created = %+v", opened, created)
	}
}

func TestService_OpenFailsWithTypedErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		setup  func(t *testing.T, dir string, m *workspace.ProjectManifest)
		target func(dir string) string
		cause  func(err error) bool
	}{
		{
			name:   "missing directory",
			target: func(dir string) string { return filepath.Join(dir, "nope") },
			cause:  func(err error) bool { return errors.Is(err, fs.ErrNotExist) },
		},
		{
			name: "missing manifest",
			setup: func(t *testing.T, dir string, _ *workspace.ProjectManifest) {
				if err := os.Remove(filepath.Join(dir, manifestFile)); err != nil {
					t.Fatal(err)
				}
			},
			cause: func(err error) bool { return errors.Is(err, fs.ErrNotExist) },
		},
		{
			name: "manifest is not JSON",
			setup: func(t *testing.T, dir string, _ *workspace.ProjectManifest) {
				if err := os.WriteFile(filepath.Join(dir, manifestFile), []byte("{oops"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			cause: func(err error) bool { var se *json.SyntaxError; return errors.As(err, &se) },
		},
		{
			name: "invalid manifest",
			setup: func(t *testing.T, dir string, _ *workspace.ProjectManifest) {
				rewriteManifest(t, dir, func(m *workspace.ProjectManifest) { m.SchemaVersion = "9.9.9" })
			},
			cause: func(err error) bool { var ve workspace.ValidationErrors; return errors.As(err, &ve) },
		},
		{
			name: "missing node file",
			setup: func(t *testing.T, dir string, m *workspace.ProjectManifest) {
				if err := os.Remove(filepath.Join(dir, nodesDir, m.Tree[0].ID+nodeFileSuffix)); err != nil {
					t.Fatal(err)
				}
			},
			cause: func(err error) bool { return errors.Is(err, ErrNodeFileMissing) },
		},
		{
			name: "missing nested node file",
			setup: func(t *testing.T, dir string, _ *workspace.ProjectManifest) {
				rewriteManifest(t, dir, func(m *workspace.ProjectManifest) {
					m.Tree[0].Children = []workspace.NodeItem{{
						ID: "01JD000000000000000000CH01", Title: "Scene", Slug: "scene", HasContent: true,
					}}
				})
			},
			cause: func(err error) bool { return errors.Is(err, ErrNodeFileMissing) },
		},
		{
			name: "node file is a directory",
			setup: func(t *testing.T, dir string, m *workspace.ProjectManifest) {
				p := filepath.Join(dir, nodesDir, m.Tree[0].ID+nodeFileSuffix)
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(p, 0o755); err != nil {
					t.Fatal(err)
				}
			},
			cause: func(err error) bool { return !errors.Is(err, ErrNodeFileMissing) },
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			creator, dir, m := createProject(t)
			if err := creator.Close(); err != nil {
				t.Fatal(err)
			}
			if tc.setup != nil {
				tc.setup(t, dir, m)
			}
			target := dir
			if tc.target != nil {
				target = tc.target(dir)
			}

			s := NewService(nil, nil)
			t.Cleanup(func() { _ = s.Close() })
			got, err := s.Open(target)
			if !errors.Is(err, ErrInvalidProject) {
				t.Fatalf("err = %v, want ErrInvalidProject", err)
			}
			if !tc.cause(err) {
				t.Fatalf("err = %v does not carry the expected cause", err)
			}
			if got != nil {
				t.Fatalf("manifest = %+v, want nil", got)
			}
			if _, err := s.Active(); !errors.Is(err, ErrProjectNotOpen) {
				t.Fatalf("Active after failed Open: %v", err)
			}
		})
	}
}

func TestService_NoProjectOpen(t *testing.T) {
	t.Parallel()
	s := NewService(nil, nil)

	check := func(when string) {
		t.Helper()
		if m, err := s.Active(); !errors.Is(err, ErrProjectNotOpen) || m != nil {
			t.Fatalf("%s: Active = %v, %v, want ErrProjectNotOpen", when, m, err)
		}
		if r, err := s.Root(); !errors.Is(err, ErrProjectNotOpen) || r != "" {
			t.Fatalf("%s: Root = %q, %v, want ErrProjectNotOpen", when, r, err)
		}
		if d := s.Docs(); d != nil {
			t.Fatalf("%s: Docs = %v, want nil", when, d)
		}
		if err := s.saveManifestLocked(); !errors.Is(err, ErrProjectNotOpen) {
			t.Fatalf("%s: saveManifestLocked = %v", when, err)
		}
	}

	check("before open")
	if err := s.Close(); err != nil {
		t.Fatalf("Close with nothing open: %v", err)
	}

	if _, err := s.Create(filepath.Join(t.TempDir(), "p"), "T", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	check("after close")
}

func TestService_OpeningSecondProjectClosesFirst(t *testing.T) {
	t.Parallel()
	s, dirA, a := createProject(t)
	docsA := s.Docs()
	fsysA := s.fsys

	other := NewService(nil, nil)
	dirB := filepath.Join(t.TempDir(), "b")
	t.Cleanup(func() { _ = s.Close() }) // after TempDir, so it runs first: Windows keeps a folder in use
	b, err := other.Create(dirB, "B", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := s.Open(dirB)
	if err != nil {
		t.Fatalf("Open B: %v", err)
	}
	if got.ProjectID != b.ProjectID || got.ProjectID == a.ProjectID {
		t.Fatalf("Open returned project %s, want %s", got.ProjectID, b.ProjectID)
	}
	if active, _ := s.Active(); active.ProjectID != b.ProjectID {
		t.Fatalf("active project = %s, want %s", active.ProjectID, b.ProjectID)
	}
	if root, _ := s.Root(); root != dirB {
		t.Fatalf("Root = %q, want %q", root, dirB)
	}
	if s.Docs() == docsA {
		t.Fatal("DocStore was not replaced")
	}
	if _, err := fsysA.Stat("."); err == nil {
		t.Fatal("the first project's os.Root is still open")
	}

	// A failed Open of another project keeps B active.
	if _, err := s.Open(filepath.Join(dirA, "missing")); !errors.Is(err, ErrInvalidProject) {
		t.Fatalf("err = %v", err)
	}
	if active, err := s.Active(); err != nil || active.ProjectID != b.ProjectID {
		t.Fatalf("active after failed Open = %+v, %v", active, err)
	}

	// Creating a project also replaces the active one.
	c, err := s.Create(filepath.Join(t.TempDir(), "c"), "C", "")
	if err != nil {
		t.Fatal(err)
	}
	if active, _ := s.Active(); active.ProjectID != c.ProjectID {
		t.Fatalf("active after Create = %s, want %s", active.ProjectID, c.ProjectID)
	}
}

func TestService_ReopenSameDirectory(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)
	got, err := s.Open(dir)
	if err != nil {
		t.Fatalf("re-Open: %v", err)
	}
	if !reflect.DeepEqual(got, m) {
		t.Fatalf("re-opened manifest = %+v, want %+v", got, m)
	}
	if _, err := s.Docs().Load(m.Tree[0].ID); err != nil {
		t.Fatalf("DocStore after re-open: %v", err)
	}
}

// LW-279: a failed re-open leaves the project open and usable, so its text can still be saved.
func TestService_FailedReopenKeepsTheProjectOpen(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)
	id := m.Tree[0].ID
	manifest := filepath.Join(dir, manifestFile)
	good, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(dir); !errors.Is(err, ErrInvalidProject) {
		t.Fatalf("re-Open err = %v, want ErrInvalidProject", err)
	}
	if active, err := s.Active(); err != nil || active.ProjectID != m.ProjectID {
		t.Fatalf("active after a failed re-open = %v, %v", active, err)
	}
	if _, err := s.Docs().Update(id, func(*ast.NodeDocument) error { return nil }); err != nil {
		t.Fatalf("saving a node after a failed re-open: %v", err)
	}
	if _, err := s.RenameNode(id, "Renamed"); err != nil {
		t.Fatalf("saving the manifest after a failed re-open: %v", err)
	}

	if err := os.WriteFile(manifest, good, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(dir); err != nil {
		t.Fatalf("re-Open of the repaired project: %v", err)
	}
}

// LW-284: windows load and save a chapter while the project is opened again and again. Every save
// that was accepted must still be in the file at the end. The project is opened again after an
// accepted save, not on a clock: a re-open refuses the saves under way, so on a slow machine a
// clock can refuse them all and leave nothing to check (LW-311).
func TestService_ReopenLosesNoAcceptedSave(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)
	id := m.Tree[0].ID

	const writers, saves = 4, 100
	var wg sync.WaitGroup
	var mu sync.Mutex
	var accepted []string
	saved := make(chan struct{}, 1) // some save was accepted since the last re-open
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range saves {
				text := fmt.Sprintf("w%d-%d", w, n)
				doc, rev, err := s.Docs().LoadWithRevision(id)
				if err != nil {
					t.Errorf("load: %v", err)
					return
				}
				doc.Doc.Content = append(doc.Doc.Content, ast.Node{
					Type: "paragraph", Content: []ast.Node{{Type: "text", Text: text}},
				})
				_, err = s.Docs().ReplaceIfRevision(*doc, rev)
				if errors.Is(err, ErrRevisionConflict) {
					continue // refused: this text is not promised
				}
				if err != nil {
					t.Errorf("save: %v", err)
					return
				}
				mu.Lock()
				accepted = append(accepted, text)
				mu.Unlock()
				select {
				case saved <- struct{}{}:
				default:
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	reopens := 0
	for running := true; running; {
		select {
		case <-done:
			running = false
		case <-saved:
			time.Sleep(2 * time.Millisecond) // the other windows load and save again meanwhile
			if _, err := s.Open(dir); err != nil {
				t.Fatalf("re-Open: %v", err)
			}
			reopens++
		}
	}
	if len(accepted) == 0 || reopens == 0 {
		t.Fatal("no save was accepted; the race was not exercised")
	}
	t.Logf("%d saves accepted in %d reopens", len(accepted), reopens)

	doc, err := s.Docs().Load(id)
	if err != nil {
		t.Fatal(err)
	}
	inFile := map[string]bool{}
	for _, p := range doc.Doc.Content {
		if len(p.Content) > 0 {
			inFile[p.Content[0].Text] = true
		}
	}
	lost := 0
	for _, text := range accepted {
		if !inFile[text] {
			lost++
		}
	}
	if lost > 0 {
		t.Fatalf("%d of %d accepted saves lost in %d reopens", lost, len(accepted), reopens)
	}
}

// LW-284: a window that kept the old store shares its locks and revisions with the new one.
func TestService_ReopenRefusesASaveOfTheOldStore(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)
	id := m.Tree[0].ID
	old := s.Docs()
	doc, rev, err := old.LoadWithRevision(id)
	if err != nil {
		t.Fatal(err)
	}
	unlock := old.locks.Lock(id) // a save that is still running
	if _, err := s.Open(dir); err != nil {
		t.Fatal(err)
	}
	loaded := make(chan struct{})
	go func() {
		defer close(loaded)
		_, _ = s.Docs().Load(id)
	}()
	select {
	case <-loaded:
		t.Error("the new store read the node while the old one was writing it")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	<-loaded
	if _, err := old.ReplaceIfRevision(*doc, rev); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("save based on a revision from before the re-open: err = %v, want ErrRevisionConflict", err)
	}
}

// LW-142: a save of the old store that is still running when the project is opened again lands, and
// closing the project then closes the root of both stores.
func TestService_ReopenKeepsTheRootOfTheOldStore(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)
	id := m.Tree[0].ID
	old := s.Docs()
	entered, release, saved := make(chan struct{}), make(chan struct{}), make(chan error)
	go func() {
		_, err := old.Update(id, func(doc *ast.NodeDocument) error {
			close(entered)
			<-release
			*doc = docWithText(id, "kept")
			return nil
		})
		saved <- err
	}()
	<-entered
	if _, err := s.Open(dir); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-saved; err != nil {
		t.Fatalf("save that was running during the re-open: %v", err)
	}
	current := s.Docs()
	if doc, err := current.Load(id); err != nil || !slices.Equal(paragraphTexts(doc), []string{"kept"}) {
		t.Fatalf("Load = %v, %v", paragraphTexts(doc), err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for name, store := range map[string]*DocStore{"old": old, "current": current} {
		if _, err := store.Load(id); !errors.Is(err, os.ErrClosed) {
			t.Errorf("%s store after Close: err = %v, want os.ErrClosed", name, err)
		}
	}
}

// Another directory put at the path of the active project is another project.
func TestService_OpenReplacedDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not move a directory that is open")
	}
	t.Parallel()
	s, dir, first := createProject(t)
	if err := os.Rename(dir, dir+"-moved"); err != nil {
		t.Fatal(err)
	}
	second, err := NewService(nil, nil).Create(dir, "Second", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Docs().Load(second.Tree[0].ID); err != nil {
		t.Errorf("node of the new project: %v", err)
	}
	if _, err := s.Docs().Load(first.Tree[0].ID); !errors.Is(err, ErrNodeFileMissing) {
		t.Errorf("node of the moved project: err = %v, want ErrNodeFileMissing", err)
	}
}

// LW-279: the active project's writers may be using their temp files, so a re-open leaves them.
func TestService_ReopenDoesNotSweep(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)
	tmp := filepath.Join(dir, nodesDir, m.Tree[0].ID+nodeFileSuffix+".tmp."+ids.New())
	if err := os.WriteFile(tmp, []byte("being written"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(tmp); err != nil {
		t.Fatalf("a temp file of the open project was removed: %v", err)
	}
}

func TestService_OpenSweepsTempFiles(t *testing.T) {
	t.Parallel()
	creator, dir, m := createProject(t)
	if err := creator.Close(); err != nil {
		t.Fatal(err)
	}
	ulid := ids.New()
	stale := []string{
		filepath.Join(dir, manifestFile+".tmp."+ulid),
		filepath.Join(dir, nodesDir, m.Tree[0].ID+nodeFileSuffix+".tmp."+ulid),
	}
	keep := filepath.Join(dir, "assets", "cover.png.tmp."+ulid) // assets/ is not swept
	for _, p := range append(slices.Clone(stale), keep) {
		if err := os.WriteFile(p, []byte("partial"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	s := NewService(nil, nil)
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.Open(dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, p := range stale {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s survived the sweep: %v", p, err)
		}
	}
	if _, err := os.Lstat(keep); err != nil {
		t.Fatalf("%s was removed: %v", keep, err)
	}
}

func TestService_ActiveReturnsDeepCopy(t *testing.T) {
	t.Parallel()
	creator, dir, _ := createProject(t)
	if err := creator.Close(); err != nil {
		t.Fatal(err)
	}

	child := "01JD000000000000000000CH01"
	custom := "preambles/custom.tex"
	rewriteManifest(t, dir, func(m *workspace.ProjectManifest) {
		m.Authors = []workspace.Author{{Name: "Ana", Role: "author"}}
		m.EngineConfig.PreambleOptions = map[string]any{"fontsize": map[string]any{"pt": []any{"11"}}}
		m.EngineConfig.CustomPreambleFile = &custom
		m.PluginData = workspace.PluginDataMap{"com.example.unknown": {"keep": []any{"me"}}}
		m.Tree[0].PluginData = workspace.PluginDataMap{"com.example.x": {"k": "v"}}
		m.Tree[0].Children = []workspace.NodeItem{{ID: child, Title: "Scene", Slug: "scene", HasContent: true}}
		m.Compositions = append(m.Compositions, workspace.BuildComposition{
			ID: "01JD000000000000000000CP02", Name: "Only", Mode: workspace.ModeMerged,
			Selection: workspace.CompositionSelection{Strategy: workspace.StrategyExplicit, NodeIDs: []string{child}},
		})
		p := workspace.NewDefaultPDFProfile("01JD000000000000000000PF01", "PDF", "pdf", m.Compositions[0].ID)
		p.PreambleValues = map[string]any{"a": map[string]any{"b": "c"}}
		p.AnnotationLayers = map[string]string{"notes": "footnote"}
		p.PluginData = workspace.PluginDataMap{"com.example.p": {"x": "y"}}
		m.ExportProfiles = []workspace.ExportProfile{p}
	})
	writeEmptyNode(t, dir, child)

	s := NewService(nil, nil)
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.Open(dir); err != nil {
		t.Fatalf("Open: %v", err)
	}
	before, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	if before.PluginData.Namespace("com.example.unknown") == nil {
		t.Fatal("unknown pluginData namespace was dropped on Open")
	}

	got, _ := s.Active()
	got.Title = "changed"
	got.Authors[0].Name = "changed"
	got.EngineConfig.PreambleOptions["fontsize"].(map[string]any)["pt"].([]any)[0] = "99"
	*got.EngineConfig.CustomPreambleFile = "changed"
	got.PluginData["com.example.unknown"]["keep"].([]any)[0] = "changed"
	got.Tree[0].Title = "changed"
	got.Tree[0].PluginData["com.example.x"]["k"] = "changed"
	got.Tree[0].Children[0].Title = "changed"
	got.Compositions[1].Selection.NodeIDs[0] = "changed"
	got.ExportProfiles[0].PreambleValues["a"].(map[string]any)["b"] = "changed"
	got.ExportProfiles[0].AnnotationLayers["notes"] = "changed"
	got.ExportProfiles[0].PluginData["com.example.p"]["x"] = "changed"

	after, _ := s.Active()
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("mutating a copy changed the active manifest:\nbefore %+v\nafter  %+v", before, after)
	}
}

func TestService_ManifestNeverHoldsUIState(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)

	// A UI session file next to the manifest (written by the session store) is never read into,
	// or written back through, the manifest.
	session := []byte(`{"schemaVersion":"1.0.0","layout":{"type":"tabGroup","id":"g","tabs":[],"activeTabId":null,"syncGroupId":null},"companionWindows":[]}`)
	if err := os.WriteFile(filepath.Join(dir, sessionFile), session, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveCompositions(m.Compositions); err != nil {
		t.Fatalf("SaveCompositions: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, manifestFile))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := []string{"authors", "compositions", "defaultLanguage", "engineConfig", "exportProfiles", "projectId", "schemaVersion", "title", "tree"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("manifest keys = %v, want %v", keys, want)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, sessionFile)); string(got) != string(session) {
		t.Fatalf("session file changed: %s", got)
	}
}

func TestService_SaveManifestLockedWritesActiveManifest(t *testing.T) {
	t.Parallel()
	s, dir, _ := createProject(t)

	s.mu.Lock()
	s.manifest.Title = "Renamed"
	err := s.saveManifestLocked()
	s.mu.Unlock()
	if err != nil {
		t.Fatalf("saveManifestLocked: %v", err)
	}
	if got := readManifest(t, filepath.Join(dir, manifestFile)); got.Title != "Renamed" {
		t.Fatalf("title on disk = %q", got.Title)
	}

	// An invalid manifest is rejected before any write.
	s.mu.Lock()
	s.manifest.SchemaVersion = "0"
	err = s.saveManifestLocked()
	s.manifest.SchemaVersion = workspace.SchemaVersion
	s.mu.Unlock()
	var ve workspace.ValidationErrors
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want ValidationErrors", err)
	}
	if got := readManifest(t, filepath.Join(dir, manifestFile)); got.SchemaVersion != workspace.SchemaVersion {
		t.Fatalf("invalid manifest reached the disk: %q", got.SchemaVersion)
	}
}

func TestService_ConcurrentActiveCloseOpen(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				got, err := s.Active()
				switch {
				case errors.Is(err, ErrProjectNotOpen):
				case err != nil:
					t.Errorf("Active: %v", err)
				case got.ProjectID != m.ProjectID:
					t.Errorf("Active returned project %s", got.ProjectID)
				default:
					got.Tree[0].Title = "scribble" // must not race with the service
				}
				_, _ = s.Root()
				_ = s.Docs()
			}
		}()
	}
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				if err := s.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
				if _, err := s.Open(dir); err != nil {
					t.Errorf("Open: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	if got, err := s.Active(); err != nil || !reflect.DeepEqual(got, m) {
		t.Fatalf("final Active = %+v, %v", got, err)
	}
}

// LW-250: a project saved before LW-128 with a repeated or nested selection id still opens; the
// redundant ids are dropped.
func TestService_OpenNormalizesOldSelections(t *testing.T) {
	t.Parallel()
	creator, dir, m := createProject(t)
	if err := creator.Close(); err != nil {
		t.Fatal(err)
	}
	node := m.Tree[0].ID
	m.Compositions = append(m.Compositions, workspace.BuildComposition{
		ID: ids.New(), Name: "Old", Mode: workspace.ModeSplitPerNode,
		Selection: workspace.CompositionSelection{Strategy: workspace.StrategyExplicit, NodeIDs: []string{node, node}},
	})
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifestFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewService(nil, nil)
	t.Cleanup(func() { _ = s.Close() })
	got, err := s.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if ids := got.Compositions[len(got.Compositions)-1].Selection.NodeIDs; !slices.Equal(ids, []string{node}) {
		t.Errorf("nodeIds = %v, want [%s]", ids, node)
	}
}

// constIDs always gives the same id, so the project and its node share it.
type constIDs struct{}

func (constIDs) New() string { return "01JD000000000000000000DS0A" }

// LW-143: a manifest that Open would reject is refused before anything is written.
func TestService_CreateValidatesBeforeWriting(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	empty := filepath.Join(base, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	s := NewService(constIDs{}, nil)
	for _, dir := range []string{empty, filepath.Join(base, "a", "b", "book")} {
		var problems workspace.ValidationErrors
		if _, err := s.Create(dir, "Book", ""); !errors.As(err, &problems) {
			t.Fatalf("Create = %v, want ValidationErrors", err)
		}
	}
	if got := listTree(t, base); !slices.Equal(got, []string{"empty/"}) {
		t.Fatalf("left on disk: %v", got)
	}
}

// LW-143: a Create that fails half way removes its files and the parents it made, and nothing
// that was there or that somebody else put there.
func TestService_CreateFailureRemovesOnlyItsOwn(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	dir := filepath.Join(base, "a", "b", "book")
	s := NewService(nil, nil)
	m := s.newManifest("Book", "pt-BR")

	created, err := prepareEmptyDir(dir)
	want := []string{filepath.Join(base, "a"), filepath.Join(base, "a", "b"), dir}
	if err != nil || !slices.Equal(created, want) {
		t.Fatalf("prepareEmptyDir = %v, %v, want %v", created, err, want)
	}
	if again, err := makeDirs(dir); err != nil || len(again) != 0 {
		t.Fatalf("makeDirs of a directory that exists = %v, %v, want none", again, err)
	}
	// Another Create claims the directory first.
	p, err := s.createIn(dir, m)
	if err != nil {
		t.Fatal(err)
	}
	defer p.fsys.Close()
	before := listTree(t, base)
	if _, err := s.createIn(dir, s.newManifest("Other", "pt-BR")); !errors.Is(err, ErrProjectExists) {
		t.Fatalf("second createIn = %v, want ErrProjectExists", err)
	}
	removeEmptyDirs(created)
	if got := listTree(t, base); !slices.Equal(got, before) {
		t.Fatalf("the loser changed the winner's project: %v -> %v", before, got)
	}

	// A regular file where a parent should be: the parents above it stay, none is added.
	if err := os.WriteFile(filepath.Join(base, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	before = listTree(t, base)
	if _, err := s.Create(filepath.Join(base, "file", "x", "book"), "Book", ""); err == nil {
		t.Fatal("Create below a regular file succeeded")
	}
	if got := listTree(t, base); !slices.Equal(got, before) {
		t.Fatalf("disk changed: %v -> %v", before, got)
	}
}

// LW-143: a failure after the directories were made removes them, and keeps those that existed.
func TestService_CreateCleansUpParents(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("needs a directory name the file system refuses only at the end")
	}
	base := t.TempDir()
	long := strings.Repeat("x", 300) // longer than any file name may be
	if _, err := NewService(nil, nil).Create(filepath.Join(base, "a", "b", long), "Book", ""); err == nil {
		t.Fatal("Create with a name too long succeeded")
	}
	if got := listTree(t, base); len(got) != 0 {
		t.Fatalf("left on disk: %v", got)
	}
}

// LW-265: a path that goes through a directory that does not exist and back is cleaned first.
func TestService_CreateCleansThePath(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	s := NewService(nil, nil)
	sep := string(filepath.Separator)
	if _, err := s.Create(base+sep+"missing"+sep+".."+sep+"book"+sep, "Book", ""); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := listTree(t, base); !slices.Contains(got, "book/project.luz.json") || slices.Contains(got, "missing/") {
		t.Fatalf("on disk: %v", got)
	}
	if want := filepath.Join(base, "book"); s.root != want {
		t.Fatalf("root = %q, want %q", s.root, want)
	}
	if _, err := NewService(nil, nil).Create("", "Book", ""); err == nil || errors.Is(err, ErrProjectExists) {
		t.Fatalf("Create with no path = %v, want an error of its own, not of the working directory", err)
	}
}

// LW-265: a Create that fails after it claimed the folder removes its own files by name, and
// nothing that another program put there meanwhile.
func TestService_CreateFailureKeepsFilesOfOthers(t *testing.T) {
	t.Parallel()
	write := func(t *testing.T, name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := NewService(nil, nil)

	t.Run("in place of the manifest", func(t *testing.T) {
		// A directory with that name makes the last write fail.
		dir := t.TempDir()
		write(t, filepath.Join(dir, manifestFile, "keep.txt"))
		before := listTree(t, dir)
		if _, err := s.createIn(dir, s.newManifest("Book", "en")); err == nil {
			t.Fatal("createIn succeeded")
		}
		if got := listTree(t, dir); !slices.Equal(got, before) {
			t.Fatalf("disk changed: %v -> %v", before, got)
		}
	})

	t.Run("inside the new directories", func(t *testing.T) {
		dir := t.TempDir()
		p, err := s.createIn(dir, s.newManifest("Book", "en"))
		if err != nil {
			t.Fatal(err)
		}
		defer p.fsys.Close()
		node := nodesDir + "/" + p.manifest.Tree[0].ID + nodeFileSuffix
		write(t, filepath.Join(dir, nodesDir, "keep.txt"))
		write(t, filepath.Join(dir, assetsDir, "sub", "keep.png"))
		removeCreated(p.fsys, append(slices.Clone(projectDirs), gitignoreFile, node, manifestFile))
		want := []string{"assets/", "assets/sub/", "assets/sub/keep.png", "nodes/", "nodes/keep.txt"}
		if got := listTree(t, dir); !slices.Equal(got, want) {
			t.Fatalf("on disk: %v, want %v", got, want)
		}
	})
}

// LW-143: of many Creates on one directory one succeeds, and its project is intact.
func TestService_ConcurrentCreatesOnOneDir(t *testing.T) {
	t.Parallel()
	for round := range 20 {
		base := t.TempDir()
		dir := filepath.Join(base, "books", "one")
		if round%2 == 1 {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		const n = 8
		services, errs := make([]*Service, n), make([]error, n)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range n {
			services[i] = NewService(nil, nil)
			wg.Go(func() {
				<-start
				_, errs[i] = services[i].Create(dir, "Book", "")
			})
		}
		close(start)
		wg.Wait()
		winner := -1
		for i, err := range errs {
			switch {
			case err == nil && winner >= 0:
				t.Fatalf("round %d: two Creates succeeded", round)
			case err == nil:
				winner = i
			case !errors.Is(err, ErrProjectExists):
				t.Fatalf("round %d: loser got %v, want ErrProjectExists", round, err)
			}
		}
		if winner < 0 {
			t.Fatalf("round %d: no Create succeeded: %v", round, errs)
		}
		m, _ := services[winner].Active()
		if err := services[winner].Close(); err != nil {
			t.Fatal(err)
		}
		reader := NewService(nil, nil)
		if got, err := reader.Open(dir); err != nil || got.ProjectID != m.ProjectID {
			t.Fatalf("round %d: Open = %+v, %v", round, got, err)
		}
		_ = reader.Close()
	}
}
