//go:build integration

package exporter

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// TestE2EIntegration_RealLuaLaTeXBuildsThePDF runs the fixture's pdf profile through the real
// pipeline: the installed lualatex (through the sandbox trampoline, see TestMain) and the real
// page counter. It skips when lualatex is not installed. Run with
//
//	go test -tags integration -run E2EIntegration ./internal/exporter/
func TestE2EIntegration_RealLuaLaTeXBuildsThePDF(t *testing.T) {
	bin, err := exec.LookPath("lualatex")
	if err != nil || !filepath.IsAbs(bin) {
		t.Skip("lualatex not installed")
	}
	s, dir := e2eProject(t)
	pl := NewPDFPipeline(PDFDeps{
		Workspace:    s,
		Solver:       coreSolver(t),
		Runner:       engines.ExecRunner{},
		EngineBinary: func(context.Context, string) (string, error) { return bin, nil },
		Now:          func() time.Time { return e2eNow },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res := pl.Run(ctx, e2eProfile(t, s, e2ePDFProfile), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v (diagnostics %+v)", res.Err, res.Preflight.Diagnostics)
	}
	if len(res.Artifacts) != 1 {
		t.Fatalf("artifacts = %+v", res.Artifacts)
	}
	a := res.Artifacts[0]
	if a.PageCount < 1 {
		t.Fatalf("pageCount = %d, want >= 1", a.PageCount)
	}
	b, err := os.ReadFile(a.OutputPath)
	if err != nil || len(b) < 5 || string(b[:5]) != "%PDF-" {
		t.Fatalf("output %s is not a PDF (%v)", a.OutputPath, err)
	}
	if want := filepath.Join(dir, "exports", "the-harbour-town-print.pdf"); a.OutputPath != want {
		t.Errorf("output = %s, want %s", a.OutputPath, want)
	}
	t.Logf("%s: %d pages, %d bytes, %d ms", filepath.Base(a.OutputPath), a.PageCount, len(b), a.DurationMs)
}
