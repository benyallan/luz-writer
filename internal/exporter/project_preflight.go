package exporter

import (
	"context"
	"fmt"
	"os"

	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/preflight"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// ProjectPreflight runs preflight on one export profile of the open project the way the pdf
// and tex-bundle pipelines run it before an export: preflight.NewRunner over the same project
// reader and composition resolver, with the generated TeX of AssembleTex. RunPreFlight in the
// ExportBridge uses it, so the diagnostics shown before an export are those the export
// enforces. It is safe for concurrent use.
type ProjectPreflight struct {
	ws    preflight.Reader
	comp  preflight.CompositionResolver
	solve *solver.Solver
}

// NewProjectPreflight returns a ProjectPreflight over ws with the preamble solver s (the one
// given to the pipelines). comp nil means workspace.ResolveComposition.
func NewProjectPreflight(ws preflight.Reader, comp preflight.CompositionResolver, s *solver.Solver) *ProjectPreflight {
	return &ProjectPreflight{ws: ws, comp: comp, solve: s}
}

// Run returns the preflight report of profile p. With no project open it returns an error
// wrapping workspace.ErrProjectNotOpen.
func (pp *ProjectPreflight) Run(ctx context.Context, p workspace.ExportProfile) (preflight.Report, error) {
	rootDir, err := pp.ws.Root()
	if err != nil {
		return preflight.Report{}, err
	}
	docs := pp.ws.Docs()
	if docs == nil {
		return preflight.Report{}, wsvc.ErrProjectNotOpen
	}
	m, err := pp.ws.Active()
	if err != nil {
		return preflight.Report{}, err
	}
	book := BookInfoOf(*m)
	projRoot, err := os.OpenRoot(rootDir)
	if err != nil {
		return preflight.Report{}, fmt.Errorf("exporter: preflight: open project root: %w", err)
	}
	defer projRoot.Close()

	assemble := func(ctx context.Context, p workspace.ExportProfile, units []wsvc.ResolvedUnit) (preflight.GeneratedFile, []preflight.GeneratedFile, error) {
		asm, err := AssembleTex(ctx, p, projRoot, units, docs, pp.solve, book)
		if err != nil {
			return preflight.GeneratedFile{}, nil, err
		}
		bodies := make([]preflight.GeneratedFile, len(asm.Units))
		for i, u := range asm.Units {
			bodies[i] = preflight.GeneratedFile{Name: u.FileName, Content: string(u.Content)}
		}
		return preflight.GeneratedFile{Name: asm.PreambleFile, Content: string(asm.Preamble)}, bodies, nil
	}
	return preflight.NewRunner(pp.ws, pp.comp, preflight.WithTexAssembler(assemble)).Run(ctx, p)
}
