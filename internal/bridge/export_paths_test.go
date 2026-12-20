package bridge

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/solver"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/exporter"
	"github.com/benyallan/luz-writer/internal/preflight"
	"github.com/benyallan/luz-writer/internal/workspace"
)

// D-47: a profile sent back with a rounded plugin integer is refused and nothing is saved.
func TestSaveExportProfiles_UnsafePluginIntegerRefused(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "book")
	ws := workspace.NewService(nil, nil)
	m, err := ws.Create(dir, "My Book", "pt-BR")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	b := NewExportBridge(ExportDeps{Workspace: ws, Hub: events.NewHub()})
	before, err := os.ReadFile(filepath.Join(dir, "project.luz.json"))
	if err != nil {
		t.Fatal(err)
	}

	p := domain.NewDefaultPDFProfile(tProfA, "PDF", "pdf", m.Compositions[0].ID)
	p.PluginData = domain.PluginDataMap{"org.a": {"ids": []any{json.Number("9007199254740992")}}}
	be := asBridgeError(t, b.SaveExportProfiles([]domain.ExportProfile{p}), ErrValidationFailed)
	if all := fmt.Sprint(be.Message, be.Details); !strings.Contains(all, "exportProfiles[0].pluginData.org.a.ids[0]") {
		t.Errorf("the error does not name the value: %s", all)
	}
	after, err := os.ReadFile(filepath.Join(dir, "project.luz.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("a refused save changed the manifest file")
	}
	if now, _ := ws.Active(); len(now.ExportProfiles) != len(m.ExportProfiles) {
		t.Error("a refused save changed the manifest in memory")
	}

	p.PluginData["org.a"]["ids"] = []any{"9007199254740993", json.Number("9007199254740991")}
	if err := b.SaveExportProfiles([]domain.ExportProfile{p}); err != nil {
		t.Errorf("a string and a safe integer were refused: %v", err)
	}
}

// LW-210: a preflight diagnostic about a file that cannot be resolved or opened names it by its
// project path, so no export:* payload holds the absolute one (I-01).
func TestRunBatchExport_FilesystemErrorsLeakNoAbsolutePath(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup func(t *testing.T, preambles string)
		want  string
	}{
		"symlink loop": {func(t *testing.T, preambles string) {
			if err := os.Symlink("p.tex", filepath.Join(preambles, "p.tex")); err != nil {
				t.Skipf("no symlinks here: %v", err)
			}
		}, "cannot be checked"},
		"folder without permission": {func(t *testing.T, preambles string) {
			file := filepath.Join(preambles, "p.tex")
			if err := os.WriteFile(file, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(preambles, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(preambles, 0o755) })
			if _, err := os.Stat(file); err == nil {
				t.Skip("permissions are not enforced for this user")
			}
		}, "permission denied"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "book")
			ws := workspace.NewService(nil, nil)
			m, err := ws.Create(dir, "My Book", "pt-BR")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ws.Close() })
			preambles := filepath.Join(dir, "preambles")
			if err := os.MkdirAll(preambles, 0o755); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, preambles)

			cat := solver.NewCatalog()
			if err := cat.Register(append(solver.CoreOptionsA(), solver.CoreOptionsB()...)...); err != nil {
				t.Fatal(err)
			}
			sol := solver.NewSolver(cat, nil)
			reg := exporter.NewPipelineRegistry()
			if err := exporter.RegisterBuiltinPipelines(reg,
				exporter.PDFDeps{Workspace: ws, Solver: sol},
				exporter.TexBundleDeps{Workspace: ws, Solver: sol}); err != nil {
				t.Fatal(err)
			}
			hub := events.NewHub()
			rec := newExportRecorder()
			hub.AddEmitter("test", rec)
			t.Cleanup(func() { hub.RemoveEmitter("test") })
			b := NewExportBridge(ExportDeps{Workspace: ws, Preflight: preflight.NewRunner(ws, nil), Pipelines: reg, Hub: hub})

			p := domain.NewDefaultPDFProfile(tProfA, "Bundle", "bundle", m.Compositions[0].ID)
			p.TargetFormat = domain.FormatTexBundle
			p.OutputPattern = "exports/{projectSlug}-{profileSlug}.zip"
			p.PreambleSource = domain.PreambleSourceCustomFile
			p.CustomPreamblePath = "preambles/p.tex"
			if err := b.SaveExportProfiles([]domain.ExportProfile{p}); err != nil {
				t.Fatal(err)
			}
			if _, err := b.RunBatchExport(nil); err != nil {
				t.Fatal(err)
			}
			rec.waitFor(t, events.TopicExportBatchFinished, 1)

			var all strings.Builder
			for _, e := range rec.snapshot() {
				data, err := json.Marshal(e.Payload)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(data), filepath.Dir(dir)) {
					t.Errorf("%s holds an absolute path: %s", e.Topic, data)
				}
				all.Write(data)
			}
			if !strings.Contains(all.String(), tc.want) || !strings.Contains(all.String(), "preambles/p.tex") {
				t.Errorf("no diagnostic names the file with %q: %s", tc.want, all.String())
			}
		})
	}
}
