package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

func strPtr(s string) *string { return &s }

func sampleEngineConfig() workspace.EngineConfiguration {
	return workspace.EngineConfiguration{
		DefaultEngine: "xelatex",
		PreambleOptions: map[string]any{
			"core.microtype": true,
			"core.main_font": "Libertinus Serif",
			"core.babel":     []any{"brazilian", "english"},
			"core.spacing":   1.5,
		},
		CustomPreambleFile: strPtr("preambles/custom.tex"),
	}
}

func TestSaveEngineConfig_PersistsAndUpdatesMemory(t *testing.T) {
	t.Parallel()
	s, dir, _ := createProject(t)

	got, err := s.SaveEngineConfig(sampleEngineConfig())
	if err != nil {
		t.Fatalf("SaveEngineConfig: %v", err)
	}
	if !reflect.DeepEqual(got.EngineConfig, sampleEngineConfig()) {
		t.Fatalf("returned engineConfig = %+v", got.EngineConfig)
	}

	active, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(active, got) {
		t.Fatal("returned manifest differs from the in-memory manifest")
	}

	// Round trip: a fresh Service opening the project reads the same config.
	s2 := NewService(nil, nil)
	t.Cleanup(func() { _ = s2.Close() })
	reloaded, err := s2.Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if !reflect.DeepEqual(reloaded.EngineConfig, sampleEngineConfig()) {
		t.Fatalf("reloaded engineConfig = %+v, want %+v", reloaded.EngineConfig, sampleEngineConfig())
	}
	if !reflect.DeepEqual(reloaded, active) {
		t.Fatal("reloaded manifest differs from the in-memory manifest")
	}
	if names := dirNames(t, dir); !reflect.DeepEqual(names, []string{".gitignore", "assets", "exports", "nodes", "preambles", "project.luz.json"}) {
		t.Fatalf("project dir holds %v (temp file left behind?)", names)
	}
}

func TestSaveEngineConfig_NilOptionsAndClearedCustomFile(t *testing.T) {
	t.Parallel()
	s, dir, _ := createProject(t)
	if _, err := s.SaveEngineConfig(sampleEngineConfig()); err != nil {
		t.Fatal(err)
	}

	got, err := s.SaveEngineConfig(workspace.EngineConfiguration{DefaultEngine: "lualatex"})
	if err != nil {
		t.Fatalf("SaveEngineConfig: %v", err)
	}
	want := workspace.EngineConfiguration{DefaultEngine: "lualatex", PreambleOptions: map[string]any{}}
	if !reflect.DeepEqual(got.EngineConfig, want) {
		t.Fatalf("engineConfig = %+v, want %+v", got.EngineConfig, want)
	}
	onDisk := readManifest(t, filepath.Join(dir, manifestFile))
	if !reflect.DeepEqual(onDisk.EngineConfig, want) {
		t.Fatalf("engineConfig on disk = %+v, want %+v", onDisk.EngineConfig, want)
	}
}

func TestSaveEngineConfig_DeepCopiesInputAndOutput(t *testing.T) {
	t.Parallel()
	s, _, _ := createProject(t)

	cfg := sampleEngineConfig()
	got, err := s.SaveEngineConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}

	// Mutating the caller's config does not reach the stored config.
	cfg.DefaultEngine = "pdflatex"
	cfg.PreambleOptions["core.microtype"] = false
	cfg.PreambleOptions["core.babel"].([]any)[0] = "french"
	cfg.PreambleOptions["plugin.x"] = 1
	*cfg.CustomPreambleFile = "preambles/other.tex"

	// Mutating the returned manifest does not reach it either.
	got.EngineConfig.PreambleOptions["core.main_font"] = "Other"
	*got.EngineConfig.CustomPreambleFile = "preambles/x.tex"
	got.Title = "mutated"

	active, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(active.EngineConfig, sampleEngineConfig()) {
		t.Fatalf("stored engineConfig changed through an alias: %+v", active.EngineConfig)
	}
	if active.Title != "My Book" {
		t.Fatalf("stored title = %q", active.Title)
	}
}

func TestSaveEngineConfig_WriteFailureChangesNothing(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions enforced for a non-root user")
	}
	s, dir, _ := createProject(t)
	data, m := snapshot(t, s, dir)

	// A read-only project root makes the atomic manifest write fail.
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	got, err := s.SaveEngineConfig(sampleEngineConfig())
	if err == nil {
		t.Fatal("SaveEngineConfig succeeded with a read-only project root")
	}
	if got != nil {
		t.Errorf("manifest = %+v on failure, want nil", got)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	assertUnchanged(t, s, dir, data, m)
}

func TestSaveEngineConfig_InvalidManifestChangesNothing(t *testing.T) {
	t.Parallel()
	s, dir, _ := createProject(t)
	data, m := snapshot(t, s, dir)

	// A value encoding/json cannot marshal makes the write fail before anything is written.
	cfg := workspace.EngineConfiguration{DefaultEngine: "lualatex", PreambleOptions: map[string]any{"core.x": make(chan int)}}
	if _, err := s.SaveEngineConfig(cfg); err == nil {
		t.Fatal("SaveEngineConfig succeeded with an unmarshalable option value")
	}
	assertUnchanged(t, s, dir, data, m)
	if names := dirNames(t, dir); !reflect.DeepEqual(names, []string{".gitignore", "assets", "exports", "nodes", "preambles", "project.luz.json"}) {
		t.Fatalf("project dir holds %v (temp file left behind?)", names)
	}
}

func TestSaveEngineConfig_NoProjectOpen(t *testing.T) {
	t.Parallel()
	s := NewService(nil, nil)
	if _, err := s.SaveEngineConfig(sampleEngineConfig()); !errors.Is(err, ErrProjectNotOpen) {
		t.Fatalf("err = %v, want ErrProjectNotOpen", err)
	}
}

func TestSaveEngineConfig_ConcurrentWithReads(t *testing.T) {
	t.Parallel()
	s, _, _ := createProject(t)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			cfg := sampleEngineConfig()
			cfg.PreambleOptions["n"] = float64(i)
			if _, err := s.SaveEngineConfig(cfg); err != nil {
				t.Errorf("SaveEngineConfig: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := s.Active(); err != nil {
				t.Errorf("Active: %v", err)
			}
		}()
	}
	wg.Wait()
}
