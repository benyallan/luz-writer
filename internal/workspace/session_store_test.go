package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// nestedSession is a valid session with a two-level split in the main window and one companion
// window holding its own split.
func nestedSession() workspace.WorkspaceSessionState {
	tab := func(id, kind, target string) workspace.WorkspaceTab {
		return workspace.WorkspaceTab{ID: id, Kind: kind, TargetID: target, Title: "Tab " + id, Pinned: id == "t1"}
	}
	return workspace.WorkspaceSessionState{
		SchemaVersion: workspace.SessionSchemaVersion,
		Layout: workspace.LayoutNode{
			Type:      workspace.LayoutSplit,
			ID:        "s1",
			Direction: workspace.DirectionHorizontal,
			Sizes:     &[2]float64{30, 70},
			First: &workspace.LayoutNode{
				Type:        workspace.LayoutTabGroup,
				ID:          "g1",
				Tabs:        []workspace.WorkspaceTab{tab("t1", workspace.TabKindNodeEditor, "01HZZZZZZZZZZZZZZZZZZZZZZA")},
				ActiveTabID: strPtr("t1"),
				SyncGroupID: strPtr("sync-a"),
			},
			Second: &workspace.LayoutNode{
				Type:      workspace.LayoutSplit,
				ID:        "s2",
				Direction: workspace.DirectionVertical,
				Sizes:     &[2]float64{50, 50},
				First: &workspace.LayoutNode{
					Type: workspace.LayoutTabGroup,
					ID:   "g2",
					Tabs: []workspace.WorkspaceTab{
						tab("t2", workspace.TabKindPreambleForm, ""),
						tab("t3", workspace.TabKindExportProfiles, ""),
					},
					ActiveTabID: strPtr("t3"),
				},
				Second: &workspace.LayoutNode{Type: workspace.LayoutTabGroup, ID: "g3", Tabs: []workspace.WorkspaceTab{}},
			},
		},
		CompanionWindows: []workspace.CompanionWindowState{{
			WindowID: "w1",
			Layout: workspace.LayoutNode{
				Type:      workspace.LayoutSplit,
				ID:        "cs1",
				Direction: workspace.DirectionVertical,
				Sizes:     &[2]float64{40, 60},
				First: &workspace.LayoutNode{
					Type:        workspace.LayoutTabGroup,
					ID:          "cg1",
					Tabs:        []workspace.WorkspaceTab{tab("t4", workspace.TabKindPluginPanel, "com.example.panel")},
					ActiveTabID: strPtr("t4"),
					SyncGroupID: strPtr("sync-a"),
				},
				Second: &workspace.LayoutNode{Type: workspace.LayoutTabGroup, ID: "cg2", Tabs: []workspace.WorkspaceTab{}},
			},
			Geometry: workspace.WindowGeometry{X: 10, Y: -20, Width: 800, Height: 600, MonitorHint: "DP-1"},
		}},
		ActiveNodeID: "01HZZZZZZZZZZZZZZZZZZZZZZA",
	}
}

// writeProjectManifest puts a stand-in project.luz.json in dir and returns its bytes, so tests
// can check the session store never changes it (I-WS-02).
func writeProjectManifest(t *testing.T, dir string) []byte {
	t.Helper()
	data := []byte("{\n  \"title\": \"untouched\"\n}\n")
	if err := os.WriteFile(filepath.Join(dir, manifestFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return data
}

func assertManifestUnchanged(t *testing.T, dir string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, manifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("project.luz.json changed:\n got %q\nwant %q", got, want)
	}
}

func assertDefault(t *testing.T, st *workspace.WorkspaceSessionState) {
	t.Helper()
	if st == nil {
		t.Fatal("LoadSession returned a nil state")
	}
	if want := DefaultSession(); !reflect.DeepEqual(*st, want) {
		t.Fatalf("state = %+v, want DefaultSession() %+v", *st, want)
	}
}

func TestDefaultSession_SingleEmptyValidTabGroup(t *testing.T) {
	t.Parallel()
	st := DefaultSession()
	if st.SchemaVersion != workspace.SessionSchemaVersion {
		t.Errorf("SchemaVersion = %q, want %q", st.SchemaVersion, workspace.SessionSchemaVersion)
	}
	l := st.Layout
	if l.Type != workspace.LayoutTabGroup || l.ID == "" || len(l.Tabs) != 0 || l.ActiveTabID != nil || l.SyncGroupID != nil {
		t.Errorf("layout = %+v, want one empty tab group", l)
	}
	if st.CompanionWindows == nil || len(st.CompanionWindows) != 0 {
		t.Errorf("CompanionWindows = %#v, want empty non-nil slice", st.CompanionWindows)
	}
	if err := validateSession(st); err != nil {
		t.Errorf("default session is invalid: %v", err)
	}

	// Each call returns fresh slices: changing one result does not leak into the next.
	st.Layout.Tabs = append(st.Layout.Tabs, workspace.WorkspaceTab{ID: "x"})
	if len(DefaultSession().Layout.Tabs) != 0 {
		t.Error("DefaultSession shares its tabs slice between calls")
	}

	data, err := json.Marshal(DefaultSession())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schemaVersion":"1.0.0","layout":{"type":"tabGroup","id":"main","tabs":[],"activeTabId":null,"syncGroupId":null},"companionWindows":[]}`
	if string(data) != want {
		t.Errorf("JSON = %s\nwant %s", data, want)
	}
}

func TestSessionStore_RoundTripNestedLayoutWithCompanionWindow(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	manifest := writeProjectManifest(t, dir)
	in := nestedSession()

	if err := SaveSession(dir, in); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	got, err := LoadSession(dir)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if !reflect.DeepEqual(*got, in) {
		gj, _ := json.Marshal(got)
		wj, _ := json.Marshal(in)
		t.Fatalf("round trip mismatch:\n got %s\nwant %s", gj, wj)
	}
	assertManifestUnchanged(t, dir, manifest)

	// Saving what was loaded gives byte-identical output.
	first, err := os.ReadFile(filepath.Join(dir, sessionFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveSession(dir, *got); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(filepath.Join(dir, sessionFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Errorf("re-save changed the file:\n%s\n---\n%s", first, second)
	}
}

func TestLoadSession_MissingFileReturnsDefault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	manifest := writeProjectManifest(t, dir)

	st, err := LoadSession(dir)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	assertDefault(t, st)
	if _, err := os.Stat(filepath.Join(dir, sessionFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("LoadSession created the session file: %v", err)
	}
	assertManifestUnchanged(t, dir, manifest)
}

func TestLoadSession_CorruptOrInvalidReturnsDefaultAndErrSessionReset(t *testing.T) {
	t.Parallel()
	const goodGroup = `{"type":"tabGroup","id":"g","tabs":[],"activeTabId":null,"syncGroupId":null}`
	cases := []struct {
		name        string
		content     string
		wantInvalid bool // the cause is a layout validation error
	}{
		{name: "empty file", content: ``},
		{name: "not JSON", content: `{not json`},
		{name: "truncated", content: `{"schemaVersion":"1.0.0","layout":{"type":"tabGroup"`},
		{name: "trailing garbage", content: `{"schemaVersion":"1.0.0","layout":` + goodGroup + `}xx`},
		{name: "JSON array", content: `[]`},
		{name: "wrong field type", content: `{"schemaVersion":1,"layout":` + goodGroup + `}`},
		{name: "null layout", content: `{"schemaVersion":"1.0.0","layout":null}`, wantInvalid: true},
		{name: "missing layout", content: `{"schemaVersion":"1.0.0"}`, wantInvalid: true},
		{name: "JSON null", content: `null`, wantInvalid: true},
		{name: "unknown node type", content: `{"schemaVersion":"1.0.0","layout":{"type":"grid","id":"x"}}`, wantInvalid: true},
		{
			name:        "split sizes longer than 2",
			content:     `{"schemaVersion":"1.0.0","layout":{"type":"split","id":"s","direction":"horizontal","sizes":[50,30,20],"first":` + goodGroup + `,"second":` + goodGroup + `}}`,
			wantInvalid: true,
		},
		{
			name:        "split missing child",
			content:     `{"schemaVersion":"1.0.0","layout":{"type":"split","id":"s","direction":"vertical","sizes":[50,50],"first":` + goodGroup + `}}`,
			wantInvalid: true,
		},
		{
			name:        "unknown tab kind",
			content:     `{"schemaVersion":"1.0.0","layout":{"type":"tabGroup","id":"g","tabs":[{"id":"t","kind":"terminal","targetId":"","title":"","pinned":false}],"activeTabId":null,"syncGroupId":null}}`,
			wantInvalid: true,
		},
		{
			name:        "dangling activeTabId",
			content:     `{"schemaVersion":"1.0.0","layout":{"type":"tabGroup","id":"g","tabs":[],"activeTabId":"nope","syncGroupId":null}}`,
			wantInvalid: true,
		},
		{
			name:        "invalid companion layout",
			content:     `{"schemaVersion":"1.0.0","layout":` + goodGroup + `,"companionWindows":[{"windowId":"w","layout":{"type":"split","id":"s","direction":"diagonal","sizes":[50,50],"first":` + goodGroup + `,"second":` + goodGroup + `},"geometry":{"x":0,"y":0,"width":1,"height":1}}]}`,
			wantInvalid: true,
		},
		{
			name:        "companion with unknown type after valid one",
			content:     `{"schemaVersion":"1.0.0","layout":` + goodGroup + `,"companionWindows":[{"windowId":"a","layout":` + goodGroup + `,"geometry":{"x":0,"y":0,"width":1,"height":1}},{"windowId":"b","layout":{"type":"?","id":"q"},"geometry":{"x":0,"y":0,"width":1,"height":1}}]}`,
			wantInvalid: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			manifest := writeProjectManifest(t, dir)
			path := filepath.Join(dir, sessionFile)
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}

			st, err := LoadSession(dir)
			if !errors.Is(err, ErrSessionReset) {
				t.Fatalf("err = %v, want ErrSessionReset", err)
			}
			assertDefault(t, st)
			if tc.wantInvalid {
				var verrs workspace.ValidationErrors
				if !errors.Is(err, workspace.ErrInvalidLayout) || !errors.As(err, &verrs) {
					t.Errorf("err = %v, want it to wrap workspace.ValidationErrors / ErrInvalidLayout", err)
				}
			}

			// The bad file is left as it is, and the manifest is untouched.
			got, rerr := os.ReadFile(path)
			if rerr != nil || string(got) != tc.content {
				t.Errorf("session file changed: %q, %v", got, rerr)
			}
			assertManifestUnchanged(t, dir, manifest)
		})
	}
}

func TestLoadSession_UnreadableReturnsDefaultAndErrSessionReset(t *testing.T) {
	t.Parallel()

	t.Run("session path is a directory", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, sessionFile), 0o755); err != nil {
			t.Fatal(err)
		}
		st, err := LoadSession(dir)
		if !errors.Is(err, ErrSessionReset) {
			t.Fatalf("err = %v, want ErrSessionReset", err)
		}
		assertDefault(t, st)
	})

	t.Run("project root missing", func(t *testing.T) {
		t.Parallel()
		st, err := LoadSession(filepath.Join(t.TempDir(), "gone"))
		if !errors.Is(err, ErrSessionReset) {
			t.Fatalf("err = %v, want ErrSessionReset", err)
		}
		assertDefault(t, st)
	})

	t.Run("symlink escaping the project root", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" {
			t.Skip("symlinks need privileges on Windows")
		}
		outside := filepath.Join(t.TempDir(), "outside.json")
		data, err := json.Marshal(nestedSession())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(outside, data, 0o644); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(dir, sessionFile)); err != nil {
			t.Fatal(err)
		}
		st, err := LoadSession(dir)
		if !errors.Is(err, ErrSessionReset) {
			t.Fatalf("err = %v, want ErrSessionReset (file outside the root must not be read)", err)
		}
		assertDefault(t, st)
	})
}

func TestLoadSession_NullCompanionWindowsDecodesAsEmpty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	content := `{"schemaVersion":"1.0.0","layout":{"type":"tabGroup","id":"g","tabs":[],"activeTabId":null,"syncGroupId":null},"companionWindows":null}`
	if err := os.WriteFile(filepath.Join(dir, sessionFile), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := LoadSession(dir)
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if st.CompanionWindows == nil || len(st.CompanionWindows) != 0 {
		t.Errorf("CompanionWindows = %#v, want empty non-nil slice", st.CompanionWindows)
	}
}

func TestSaveSession_InvalidLayoutWritesNothing(t *testing.T) {
	t.Parallel()
	badMain := nestedSession()
	badMain.Layout.Sizes = &[2]float64{10, 10}

	badCompanion := nestedSession()
	badCompanion.CompanionWindows[0].Layout.First.Tabs[0].Kind = "bogus"

	zero := workspace.WorkspaceSessionState{}

	for name, st := range map[string]workspace.WorkspaceSessionState{
		"main layout":      badMain,
		"companion layout": badCompanion,
		"zero state":       zero,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			manifest := writeProjectManifest(t, dir)
			err := SaveSession(dir, st)
			var verrs workspace.ValidationErrors
			if !errors.Is(err, workspace.ErrInvalidLayout) || !errors.As(err, &verrs) {
				t.Fatalf("err = %v, want a layout validation error", err)
			}
			if _, err := os.Stat(filepath.Join(dir, sessionFile)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("session file written despite invalid layout: %v", err)
			}
			assertManifestUnchanged(t, dir, manifest)
		})
	}
}

func TestSaveSession_InvalidLayoutKeepsPreviousFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := SaveSession(dir, nestedSession()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, sessionFile))
	if err != nil {
		t.Fatal(err)
	}
	bad := nestedSession()
	bad.Layout.Type = "nope"
	if err := SaveSession(dir, bad); err == nil {
		t.Fatal("SaveSession accepted an invalid layout")
	}
	after, err := os.ReadFile(filepath.Join(dir, sessionFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("a rejected save changed the session file")
	}
}

func TestSaveSession_WritesDeterministicJSONWithEmptyCompanionArray(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st := DefaultSession()
	st.CompanionWindows = nil
	if err := SaveSession(dir, st); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, sessionFile))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"schemaVersion\": \"1.0.0\",\n  \"layout\": {\n    \"type\": \"tabGroup\",\n    \"id\": \"main\",\n    \"tabs\": [],\n    \"activeTabId\": null,\n    \"syncGroupId\": null\n  },\n  \"companionWindows\": []\n}\n"
	if string(got) != want {
		t.Errorf("file =\n%s\nwant\n%s", got, want)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("dir holds %d entries, want only %s (no temp file left)", len(entries), sessionFile)
	}
}

func TestSaveSession_MissingRootFails(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "gone")
	if err := SaveSession(missing, DefaultSession()); err == nil {
		t.Fatal("SaveSession into a missing directory succeeded")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("SaveSession created the project root: %v", err)
	}
}

func TestSaveSession_ReplacesSymlinkInsteadOfWritingThrough(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	outside := filepath.Join(t.TempDir(), "outside.json")
	const sentinel = "do not touch"
	if err := os.WriteFile(outside, []byte(sentinel), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, sessionFile)); err != nil {
		t.Fatal(err)
	}
	if err := SaveSession(dir, nestedSession()); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if got, _ := os.ReadFile(outside); string(got) != sentinel {
		t.Errorf("file outside the root was written: %q", got)
	}
	if st, err := LoadSession(dir); err != nil || !reflect.DeepEqual(*st, nestedSession()) {
		t.Errorf("LoadSession after replacing symlink: %v", err)
	}
}

// TestSessionStore_ConcurrentSaveAndLoad checks that readers racing writers always see a whole,
// valid file (the write is atomic) and never a reset.
func TestSessionStore_ConcurrentSaveAndLoad(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows may deny a read while the file is being renamed over")
	}
	dir := t.TempDir()
	a, b := nestedSession(), DefaultSession()
	if err := SaveSession(dir, a); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for i := range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			st := a
			if i%2 == 1 {
				st = b
			}
			for range 5 {
				if err := SaveSession(dir, st); err != nil {
					errs <- err
				}
			}
		}()
		go func() {
			defer wg.Done()
			for range 5 {
				st, err := LoadSession(dir)
				if err != nil {
					errs <- err
					continue
				}
				if !reflect.DeepEqual(*st, a) && !reflect.DeepEqual(*st, b) {
					errs <- errors.New("loaded a state that was never saved")
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

// LW-192: there is no session migration yet, so an empty or unknown schemaVersion resets the
// session (the file is left as it is), like any other unusable file.
func TestLoadSession_UnknownSchemaVersionResets(t *testing.T) {
	t.Parallel()
	for _, v := range []string{"", "0.9.0", "2.0.0", "1.0.1"} {
		t.Run("version "+v, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			st := nestedSession()
			st.SchemaVersion = v
			data, err := json.Marshal(st)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, sessionFile), data, 0o644); err != nil {
				t.Fatal(err)
			}
			got, err := LoadSession(dir)
			if !errors.Is(err, ErrSessionReset) || !errors.Is(err, workspace.ErrInvalidSession) {
				t.Fatalf("err = %v, want ErrSessionReset wrapping ErrInvalidSession", err)
			}
			assertDefault(t, got)
		})
	}
}

// LW-192: every problem of the session comes back in one ValidationErrors, with full paths, so
// a companion problem is not hidden behind a main-layout one.
func TestSaveSession_ReportsEveryProblemWithSessionPaths(t *testing.T) {
	t.Parallel()
	st := nestedSession()
	st.Layout.Sizes = &[2]float64{10, 10}
	st.CompanionWindows[0].Layout.First.Tabs[0].Kind = "bogus"
	st.CompanionWindows[0].Geometry.Width = 0
	dir := t.TempDir()
	err := SaveSession(dir, st)
	var verrs workspace.ValidationErrors
	if !errors.As(err, &verrs) {
		t.Fatalf("err = %v, want ValidationErrors", err)
	}
	paths := map[string]bool{}
	for _, ve := range verrs {
		paths[ve.Path] = true
	}
	for _, want := range []string{"layout.sizes", "companionWindows[0].layout.first.tabs[0].kind", "companionWindows[0].geometry.width"} {
		if !paths[want] {
			t.Errorf("no problem at %q in %v", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, sessionFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("session file written despite problems: %v", err)
	}
}

// LW-192 (coordinator nit): a session file that exists but cannot be read (no read permission)
// resets the session.
func TestLoadSession_PermissionDeniedResets(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not deny reads on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, sessionFile)
	data, err := json.Marshal(nestedSession())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o000); err != nil {
		t.Fatal(err)
	}
	st, err := LoadSession(dir)
	if !errors.Is(err, ErrSessionReset) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("err = %v, want ErrSessionReset wrapping fs.ErrPermission", err)
	}
	assertDefault(t, st)
}

// LW-186: the theme is kept across a restart, and "follow the system" writes no field.
func TestSession_KeepsTheTheme(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, theme := range []string{workspace.ThemeDark, workspace.ThemeLight, ""} {
		st := nestedSession()
		st.Theme = theme
		if err := SaveSession(dir, st); err != nil {
			t.Fatalf("SaveSession(%q): %v", theme, err)
		}
		got, err := LoadSession(dir)
		if err != nil || got.Theme != theme {
			t.Fatalf("LoadSession after %q = %+v, %v", theme, got, err)
		}
		data, err := os.ReadFile(filepath.Join(dir, sessionFile))
		if err != nil {
			t.Fatal(err)
		}
		if has := bytes.Contains(data, []byte(`"theme"`)); has != (theme != "") {
			t.Fatalf("theme %q: field written = %v", theme, has)
		}
	}
}

// TestService_SaveSessionKeepsAnUnusableFile: it may be of a newer version of the app (D-52).
func TestService_SaveSessionKeepsAnUnusableFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := NewService(nil, nil)
	m, err := s.Create(dir, "Book", "en")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	path, old := filepath.Join(dir, sessionFile), filepath.Join(dir, oldSessionFile)
	save := func(st workspace.WorkspaceSessionState) error { return s.SaveSession(m.ProjectID, st) }

	if err := save(DefaultSession()); err != nil {
		t.Fatal(err)
	}
	if err := save(nestedSession()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a good file was kept: %v", err)
	}

	for _, content := range []string{`{"schemaVersion":"9.0.0","layout":{"type":"new"}}`, "{ not JSON"} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := save(workspace.WorkspaceSessionState{}); err == nil {
			t.Fatal("an invalid session was saved")
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != content {
			t.Errorf("a refused save changed the file: %q, %v", got, err)
		}
		for range 2 { // the second save must not replace the copy
			if err := save(DefaultSession()); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := os.ReadFile(old); err != nil || string(got) != content {
			t.Errorf("kept %q, %v; want %q", got, err, content)
		}
		if _, err := LoadSession(dir); err != nil {
			t.Errorf("the new file: %v", err)
		}
	}

	// It cannot be kept: nothing is replaced.
	if err := os.WriteFile(path, []byte("bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(old); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(old, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := save(DefaultSession()); err == nil {
		t.Error("saved over a file that could not be kept")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "bad" {
		t.Errorf("the file is %q, %v", got, err)
	}
}
