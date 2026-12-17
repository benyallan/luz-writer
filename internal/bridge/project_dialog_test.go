package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/events"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// fakePicker answers the folder dialog with dir (or err) and records the titles it was shown.
type fakePicker struct {
	mu     sync.Mutex
	dir    string
	err    error
	titles []string
}

func (p *fakePicker) PickDirectory(title string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.titles = append(p.titles, title)
	return p.dir, p.err
}

func (p *fakePicker) answer(dir string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dir, p.err = dir, err
}

func (p *fakePicker) shown() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.titles...)
}

func TestProjectBridge_CreateProjectInteractive_CreatesInChosenFolder(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	dir := filepath.Join(f.base, "new-book")
	f.pick.answer(dir, nil)

	m, err := f.b.CreateProjectInteractive("Livro", "")
	if err != nil || m == nil {
		t.Fatalf("CreateProjectInteractive = %v, %v; want a manifest", m, err)
	}
	if m.Title != "Livro" || m.DefaultLanguage != "pt-BR" {
		t.Fatalf("manifest title/lang = %q/%q, want Livro/pt-BR", m.Title, m.DefaultLanguage)
	}
	if _, err := os.Stat(filepath.Join(dir, "project.luz.json")); err != nil {
		t.Fatalf("project.luz.json not written in the chosen folder: %v", err)
	}
	if got := f.pick.shown(); len(got) != 1 || got[0] != createProjectDialogTitle {
		t.Fatalf("dialog titles = %q, want [%q]", got, createProjectDialogTitle)
	}
	if n := len(f.rec.got()); n != 1 {
		t.Fatalf("project:manifest-updated published %d times, want 1", n)
	}
}

func TestProjectBridge_OpenProjectInteractive_OpensChosenFolder(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	created, dir := f.create(t, "a")
	if err := f.b.CloseProject(); err != nil {
		t.Fatal(err)
	}
	f.pick.answer(dir, nil)

	m, err := f.b.OpenProjectInteractive()
	if err != nil || m == nil || m.ProjectID != created.ProjectID {
		t.Fatalf("OpenProjectInteractive = %v, %v; want project %s", m, err, created.ProjectID)
	}
	if got := f.pick.shown(); len(got) != 1 || got[0] != openProjectDialogTitle {
		t.Fatalf("dialog titles = %q, want [%q]", got, openProjectDialogTitle)
	}
}

func TestProjectBridge_Interactive_CancelChangesNothing(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	open, _ := f.create(t, "keep")
	before := len(f.rec.got())
	f.pick.answer("", nil)

	if m, err := f.b.CreateProjectInteractive("X", ""); m != nil || err != nil {
		t.Fatalf("CreateProjectInteractive on cancel = %v, %v; want nil, nil", m, err)
	}
	if m, err := f.b.OpenProjectInteractive(); m != nil || err != nil {
		t.Fatalf("OpenProjectInteractive on cancel = %v, %v; want nil, nil", m, err)
	}
	active, err := f.b.GetActiveProject()
	if err != nil || active.ProjectID != open.ProjectID {
		t.Fatalf("active project after cancel = %v, %v; want %s", active, err, open.ProjectID)
	}
	if n := len(f.rec.got()); n != before {
		t.Fatalf("cancel published %d events, want 0", n-before)
	}
}

func TestProjectBridge_Interactive_Errors(t *testing.T) {
	t.Parallel()

	t.Run("dialog failure is ERR_INTERNAL", func(t *testing.T) {
		t.Parallel()
		f := newProjFixture(t)
		f.pick.answer("", errors.New("no display"))
		_, err := f.b.OpenProjectInteractive()
		wantCode(t, err, ErrInternal)
		_, err = f.b.CreateProjectInteractive("X", "")
		wantCode(t, err, ErrInternal)
	})

	t.Run("no picker is ERR_INTERNAL", func(t *testing.T) {
		t.Parallel()
		ws := wsvc.NewService(nil, nil)
		t.Cleanup(func() { _ = ws.Close() })
		b := NewProjectBridge(ws, events.NewHub(), nil)
		_, err := b.OpenProjectInteractive()
		wantCode(t, err, ErrInternal)
		_, err = b.CreateProjectInteractive("X", "")
		wantCode(t, err, ErrInternal)
	})

	t.Run("non-empty folder is ERR_VALIDATION_FAILED without its path", func(t *testing.T) {
		t.Parallel()
		f := newProjFixture(t)
		dir := filepath.Join(f.base, "full")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		f.pick.answer(dir, nil)
		_, err := f.b.CreateProjectInteractive("X", "")
		be := wantCode(t, err, ErrValidationFailed)
		if strings.Contains(be.Message, dir) {
			t.Fatalf("message %q leaks the chosen path (I-01)", be.Message)
		}
	})

	t.Run("folder that is not a project is ERR_VALIDATION_FAILED", func(t *testing.T) {
		t.Parallel()
		f := newProjFixture(t)
		f.pick.answer(t.TempDir(), nil)
		_, err := f.b.OpenProjectInteractive()
		wantCode(t, err, ErrValidationFailed)
	})
}
