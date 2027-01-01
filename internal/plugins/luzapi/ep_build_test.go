package luzapi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/exporter"
	"github.com/benyallan/luz-writer/internal/plugins"
	"github.com/benyallan/luz-writer/internal/plugins/sandbox"
	"github.com/benyallan/luz-writer/internal/workspace"
)

func rootOf(dir *string) func() (string, error) {
	return func() (string, error) {
		if *dir == "" {
			return "", workspace.ErrProjectNotOpen
		}
		return *dir, nil
	}
}

// projectOf is rootOf with an id, the name of the directory.
func projectOf(dir *string) func() (string, string, error) {
	return func() (string, string, error) {
		root, err := rootOf(dir)()
		return filepath.Base(root), root, err
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s did not happen", what)
		}
	}
}

// TestBuild_WritesCover: the script gets the event and writes a file next to the book, in the project that
// was exported even though another one is open when the callback runs.
func TestBuild_WritesCover(t *testing.T) {
	dir, later := t.TempDir(), t.TempDir()
	open := dir
	root := rootOf(&open)
	busy, hold := make(chan struct{}), make(chan struct{})
	gate := sandbox.Namespace{Name: "gate", Permission: plugins.PermWorkspaceRead, Methods: map[string]sandbox.Method{
		"wait": func(context.Context, string, []json.RawMessage) (any, error) { close(busy); <-hold; return nil, nil },
	}}
	r := start(t, testID, `
		function wait() { luz.gate.wait() }
		luz.build.onCompleted(() => { throw new Error("not for the others") })
		luz.build.onCompleted(e => {
			const spine = e.pageCount * 0.1 + 2 * e.bleedMm
			luz.exports.writeFile("covers/capa-" + e.profileName + ".pdf", new Uint8Array([37, 80, 255]))
			luz.exports.writeFile("event.json", JSON.stringify({...e, spine}))
		})`, BuildNamespace(), ExportWriterNamespace(root), gate)
	b := NewBuildEvents(projectOf(&open))
	detach := b.Attach(testID, r)
	go func() { _, _ = r.Call(context.Background(), "wait") }() // the plugin is busy while the project changes
	<-busy
	b.Completed(exporter.BuildCompletedEvent{ProjectID: filepath.Base(dir), ProfileName: "x", PageCount: 200, TrimWidthMm: 140, TrimHeightMm: 210, BleedMm: 3, OutputPath: "exports/x.pdf",
		PluginData: domain.PluginDataMap{testID: {"mine": true}, otherID: {"secret": true}}})
	open = later
	close(hold)

	file := filepath.Join(dir, "exports", "event.json")
	waitFor(t, "the callback", func() bool { _, err := os.Stat(file); return err == nil })
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var ev struct {
		exporter.BuildCompletedEvent
		Spine float64 `json:"spine"`
	}
	if err := json.Unmarshal(raw, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.PageCount != 200 || ev.TrimWidthMm != 140 || ev.TrimHeightMm != 210 || ev.BleedMm != 3 || ev.Spine != 26 {
		t.Errorf("event = %s", raw)
	}
	if strings.Contains(string(raw), "secret") || ev.PluginData[testID]["mine"] != true {
		t.Errorf("plugin data = %v", ev.PluginData)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "exports", "covers", "capa-x.pdf")); err != nil || string(got) != "%P\xff" {
		t.Errorf("cover = %q, %v", got, err)
	}
	if left, _ := os.ReadDir(later); len(left) != 0 {
		t.Errorf("the other project got %v", left)
	}

	detach()
	b.mu.Lock()
	n := len(b.queues)
	b.mu.Unlock()
	if n != 0 {
		t.Error("still attached")
	}
}

type emitter func(ctx context.Context, args ...any) error

func (e emitter) Emit(ctx context.Context, _, _ string, args ...any) error { return e(ctx, args...) }

// TestBuildEvents_NeverWait: a stuck plugin delays neither the export nor the other plugins.
func TestBuildEvents_NeverWait(t *testing.T) {
	dir := t.TempDir()
	b := NewBuildEvents(projectOf(&dir))
	got, ended := make(chan string, 10), make(chan error, 1)
	detach := b.Attach("stuck", emitter(func(ctx context.Context, _ ...any) error {
		<-ctx.Done()
		ended <- ctx.Err()
		return ctx.Err()
	}))
	stop := b.Attach("good", emitter(func(_ context.Context, args ...any) error {
		ev := args[0].(exporter.BuildCompletedEvent)
		if ev.PluginData != nil {
			t.Errorf("it got the data of another plugin: %v", ev.PluginData)
		}
		got <- ev.ProfileID
		return errors.New("logged only")
	}))
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range maxWaitingBuilds + 2 {
			b.mu.Lock() // for the stuck one alone, as the other may be slower than this loop
			for q := range b.queues {
				if q.pluginID == "stuck" {
					select {
					case q.events <- completedBuild{}:
					default:
					}
				}
			}
			b.mu.Unlock()
		}
		b.Completed(exporter.BuildCompletedEvent{ProjectID: filepath.Base(dir), ProfileID: "p1", PluginData: domain.PluginDataMap{"stuck": {"secret": true}}})
		b.Completed(exporter.BuildCompletedEvent{ProjectID: filepath.Base(dir), ProfileID: "p2"})
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the export waits")
	}
	for _, want := range []string{"p1", "p2"} {
		select {
		case id := <-got:
			if id != want {
				t.Errorf("the other plugin got %s, want %s", id, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("the other plugin did not get %s", want)
		}
	}
	detach()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the running callback goes on")
	}
	b.Completed(exporter.BuildCompletedEvent{ProjectID: "closed", ProfileID: "p3"})
	dir = "" // no project
	b.Completed(exporter.BuildCompletedEvent{ProjectID: filepath.Base(dir), ProfileID: "p4"})
	select {
	case id := <-got:
		t.Errorf("got %s, whose project is not open", id)
	case <-time.After(20 * time.Millisecond):
	}
}

// TestBuildEvents_ClosedRuntime: a runtime that is closed is not asked again.
func TestBuildEvents_ClosedRuntime(t *testing.T) {
	dir := t.TempDir()
	b := NewBuildEvents(projectOf(&dir))
	b.Attach("closed", emitter(func(context.Context, ...any) error { return sandbox.ErrClosed }))
	b.Completed(exporter.BuildCompletedEvent{ProjectID: filepath.Base(dir)})
	waitFor(t, "the end", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.queues) == 0
	})
}

// TestExportWriter_LinkedExports: an exports directory that is a symlink is refused, wherever it leads.
func TestExportWriter_LinkedExports(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows needs a right for symlinks")
	}
	outside := t.TempDir()
	for _, target := range []string{".", "nodes", "missing", outside} {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "nodes"), 0o755); err != nil {
			t.Fatal(err)
		}
		manifest := filepath.Join(dir, "project.luz.json")
		if err := os.WriteFile(manifest, []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "exports")); err != nil {
			t.Fatal(err)
		}
		args := []json.RawMessage{[]byte(`"project.luz.json"`), []byte(`"x"`)}
		_, err := ExportWriterNamespace(rootOf(&dir)).Methods["writeFile"](context.Background(), testID, args)
		if err == nil || (target != "missing") != errors.Is(err, plugins.ErrPermissionDenied) {
			t.Errorf("%s: %v", target, err)
		}
		if got, _ := os.ReadFile(manifest); string(got) != "mine" {
			t.Errorf("%s: the manifest was overwritten", target)
		}
		for _, d := range []string{filepath.Join(dir, "nodes"), outside} {
			if left, _ := os.ReadDir(d); len(left) != 0 {
				t.Errorf("%s: %s has %v", target, d, left)
			}
		}
	}
}

func TestExportWriter(t *testing.T) {
	dir := t.TempDir()
	if runtime.GOOS != "windows" { // Windows needs a right for symlinks
		if err := os.MkdirAll(filepath.Join(dir, "exports"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), filepath.Join(dir, "exports", "out")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../nodes", filepath.Join(dir, "exports", "in")); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "nodes"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := start(t, testID, `function write(p, v) { luz.exports.writeFile(p, v) }
		function missing() { luz.exports.writeFile("a.txt") }
		function nothing() { luz.exports.writeFile() }`, ExportWriterNamespace(rootOf(&dir)))
	write := func(args ...any) error {
		_, err := r.Call(context.Background(), "write", args...)
		return err
	}
	for _, p := range []string{"a.txt", "a.txt", "deep/er/ç.txt"} {
		if err := write(p, "é"+p); err != nil {
			t.Errorf("%s: %v", p, err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "exports", filepath.FromSlash(p))); err != nil || string(b) != "é"+p {
			t.Errorf("%s = %q, %v", p, b, err)
		}
	}
	denied := []string{"../x", "a/../../x", "/tmp/x", `C:\x`, `..\x`, "C:x", "a/../b", "nul", "x\x00y"}
	if runtime.GOOS != "windows" {
		denied = append(denied, "out/x", "out/y/x", "in/x")
	}
	for _, p := range denied {
		if err := write(p, "x"); !errors.Is(err, plugins.ErrPermissionDenied) {
			t.Errorf("%q: %v", p, err)
		}
	}
	for _, args := range [][]any{{"", "x"}, {3, "x"}, {"b.txt", 3}, {"b.txt", []any{1}}} {
		if err := write(args...); !errors.Is(err, errWriteArguments) {
			t.Errorf("%v: %v", args, err)
		}
	}
	for _, fn := range []string{"missing", "nothing"} {
		if _, err := r.Call(context.Background(), fn); !errors.Is(err, errWriteArguments) {
			t.Errorf("%s: %v", fn, err)
		}
	}
	// A directory is there. The script does not learn where.
	if err := write("deep", "x"); err == nil || strings.Contains(err.Error(), dir) || errors.Is(err, plugins.ErrPermissionDenied) {
		t.Errorf("over a directory: %v", err)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "nodes")); len(left) != 0 {
		t.Errorf("outside of exports: %v", left)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Errorf("the project has %v", entries)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	args := []json.RawMessage{[]byte(`"late.txt"`), []byte(`"x"`)}
	if _, err := ExportWriterNamespace(rootOf(&dir)).Methods["writeFile"](ctx, testID, args); !errors.Is(err, context.Canceled) {
		t.Errorf("given up: %v", err)
	}
	dir = filepath.Join(dir, "moved")
	if err := write("a.txt", "x"); err == nil || strings.Contains(err.Error(), "moved") {
		t.Errorf("the project is gone: %v", err)
	}
	dir = ""
	if err := write("a.txt", "x"); !errors.Is(err, workspace.ErrProjectNotOpen) {
		t.Errorf("no project: %v", err)
	}
}
