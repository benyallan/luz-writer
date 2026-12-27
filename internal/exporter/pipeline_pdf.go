package exporter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/exporter/pdfpages"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/platform/ids"
	"github.com/benyallan/luz-writer/internal/preflight"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// This file is the pdf pipeline of references/04 §PIPELINE pdf (spec04 §3.1, LW-052):
// preflight, then the assembled preamble and bodies written to an isolated build directory,
// one RunTex per unit, the exact page count read from the PDF and the copy to the resolved
// outputPattern.

var (
	// ErrPreflightBlocked is the ProfileResult.Err of a profile whose preflight has an error
	// diagnostic: no TeX engine was started (BLOCK_POLICY).
	ErrPreflightBlocked = errors.New("exporter: preflight blocked the export")
	// ErrEngineUnavailable is returned by EngineBinaryFromProbe for an engine that is not
	// registered, not installed or not runnable.
	ErrEngineUnavailable = errors.New("exporter: tex engine is not available")
)

// outputFilePerm is the mode of an exported PDF.
const outputFilePerm fs.FileMode = 0o644

// pdfExt is the only extension a pdf output may have (compared case-insensitively).
const pdfExt = ".pdf"

// Project layout names (I-02) an export must never write into. The workspace package keeps
// them unexported (manifestFile and preamblesDir in workspace/project.go, nodesDir in
// workspace/docstore.go), so they are mirrored here; assets/ and build/ use the shared
// fsutil.AssetsDir and this package's buildDirName.
const (
	projectManifestFile = "project.luz.json"
	projectNodesDir     = "nodes"
	projectPreamblesDir = "preambles"
)

// reservedTopDirs are the top-level project directories an output may not be inside.
var reservedTopDirs = []string{projectNodesDir, fsutil.AssetsDir, projectPreamblesDir, buildDirName}

// Progress percentages at the start of each stage. The tex stage spans texPctStart..
// texPctEnd, split evenly between the units.
const (
	pctPreflight = 0
	pctPreamble  = 10
	pctBody      = 15
	texPctStart  = 20
	texPctEnd    = 80
	pctMetrics   = 85
	pctCopy      = 90
	pctDone      = 100
)

// PDFDeps are the collaborators of the pdf pipeline.
type PDFDeps struct {
	// Workspace is the open project (*workspace.Service satisfies it). Required.
	Workspace preflight.Reader
	// Compositions resolves a composition into units. Nil means workspace.ResolveComposition.
	Compositions preflight.CompositionResolver
	// Solver is the preamble solver with the core catalog registered. Required for every
	// preamble source: custom_file profiles take their \documentclass from it (D-37).
	Solver *solver.Solver
	// Runner starts the engine. It must be an engines.EnvRunner (engines.ExecRunner in the
	// app). Required.
	Runner engines.CommandRunner
	// EngineBinary returns the absolute path of the engine engineID, for example
	// EngineBinaryFromProbe. Required.
	EngineBinary func(ctx context.Context, engineID string) (string, error)
	// TexOptions are the per-run TeX limits and the app luaotfload cache (TexOptions.LuaCache,
	// see DefaultLuaCache). HasCustomTeX, TrustConfirmed and FontSet are set by the pipeline
	// from the profile and from TrustConfirmed below; their values here are ignored.
	TexOptions TexRunOptions
	// TrustConfirmed is the per-project trust gate of ADR-0002 ruling 1: it is asked, with the
	// sandbox level, when there is no OS sandbox and the profile has custom TeX. Nil means not
	// confirmed, so such a profile fails with an error wrapping ErrTexUntrusted (the UI that
	// asks the user is LW-164).
	TrustConfirmed func(sandboxLevel string) bool
	// Now is the clock for {date} in outputPattern. Nil means time.Now.
	Now func() time.Time
}

// pdfPipeline implements Pipeline for targetFormat pdf.
type pdfPipeline struct {
	deps PDFDeps
	// Test seams: the TeX runner and the page counter.
	runTex     func(ctx context.Context, r engines.CommandRunner, binary string, ws *BuildWorkspace, mainFile string, opts TexRunOptions) (TexRunResult, error)
	countPages func(r io.ReaderAt, size int64) (int, error)
}

// NewPDFPipeline returns the pdf pipeline.
//
// Run, for one profile:
//  1. preflight (preflight.Runner with the generated TeX of AssembleTex); a Blocked report
//     ends the run with ErrPreflightBlocked before any build directory or engine; an
//     assembler or runner error fails this profile only;
//  2. a unit with nothing to print (blankUnit) is skipped with a PF-RUN-000 warning;
//     the output path of every other unit is resolved (ResolveOutputPath) before any engine runs;
//  3. a BuildWorkspace build/<profile.id>-<runId>/ receives the preamble, one body per unit
//     with content (main.tex, or main-<nodeSlug>.tex for split_per_node), the assets
//     and the project files a custom preamble reads;
//  4. RunTex runs once per unit; a unit whose document has no pages after all
//     (lualatex writes no PDF) is skipped with a PF-RUN-000 warning instead of failing;
//  5. each PDF is read through BuildWorkspace.OpenTexOutput (ADR-0002 §9): its pages are
//     counted with pdfpages.CountPagesReader and it is copied, from that same handle, to its
//     output path with an atomic rename inside the project root.
//
// Outputs are copied only after every unit built, so a failed profile changes no export.
// The build directory is removed on success and kept on failure, for its logs.
func NewPDFPipeline(deps PDFDeps) Pipeline {
	return &pdfPipeline{deps: deps, runTex: RunTex, countPages: pdfpages.CountPagesReader}
}

// EngineBinaryFromProbe adapts an EngineProbe to PDFDeps.EngineBinary: it returns the binary
// of an available engine, and an error wrapping ErrEngineUnavailable otherwise.
func EngineBinaryFromProbe(p *engines.EngineProbe) func(ctx context.Context, engineID string) (string, error) {
	return func(ctx context.Context, engineID string) (string, error) {
		for _, st := range p.ProbeAll(ctx) {
			if st.EngineID != engineID {
				continue
			}
			if !st.Available || st.BinaryPath == "" {
				return "", fmt.Errorf("%w: %s is not installed or does not run", ErrEngineUnavailable, engineID)
			}
			return st.BinaryPath, nil
		}
		return "", fmt.Errorf("%w: unknown engine %q", ErrEngineUnavailable, engineID)
	}
}

// pdfUnit is one unit being built: its body file, its output path and its result.
type pdfUnit struct {
	file     string
	nodeSlug string
	output   string // absolute output path
	content  []byte // the body file
	pdf      string // PDF base name in the build directory; "" when the unit has no pages
	duration time.Duration
	pages    int
}

// capture records what preflight assembled: the assembly, so that the build runs exactly the TeX
// that preflight checked, the units it was made of and the documents it loaded.
type capture struct {
	mu    sync.Mutex
	asm   *TexAssembly
	units []wsvc.ResolvedUnit
	docs  map[string]ast.NodeDocument
}

func (pp *pdfPipeline) Run(ctx context.Context, p workspace.ExportProfile, progress func(stage string, pct int)) (res ProfileResult) {
	res = ProfileResult{ProfileID: p.ID, Preflight: preflight.Report{ProfileID: p.ID, Diagnostics: []preflight.PreFlightDiagnostic{}}}
	report := func(stage string, pct int) {
		if progress != nil {
			progress(stage, pct)
		}
	}
	fail := func(err error) ProfileResult {
		res.Artifacts = nil
		res.Err = fmt.Errorf("exporter: pdf export of profile %s: %w", p.ID, err)
		return res
	}
	d := pp.deps
	if d.Workspace == nil || d.Solver == nil || d.Runner == nil || d.EngineBinary == nil {
		return fail(errors.New("pdf pipeline: Workspace, Solver, Runner and EngineBinary are required"))
	}
	if p.TargetFormat != workspace.FormatPDF {
		return fail(fmt.Errorf("%w: targetFormat: the pdf pipeline cannot export %q", ErrInvalidProfile, p.TargetFormat))
	}

	// Project state.
	m, err := d.Workspace.Active()
	if err != nil {
		return fail(err)
	}
	if err := ValidateProfile(p, m.Compositions); err != nil {
		return fail(err)
	}
	rootDir, err := d.Workspace.Root()
	if err != nil {
		return fail(err)
	}
	docs := d.Workspace.Docs()
	if docs == nil {
		return fail(wsvc.ErrProjectNotOpen)
	}
	projRoot, err := os.OpenRoot(rootDir)
	if err != nil {
		return fail(fmt.Errorf("open project root: %w", err))
	}
	defer projRoot.Close()

	// 1. Preflight, with the generated TeX.
	report(StagePreflight, pctPreflight)
	seen := &capture{}
	assemble := func(ctx context.Context, p workspace.ExportProfile, units []wsvc.ResolvedUnit) (preflight.GeneratedFile, []preflight.GeneratedFile, error) {
		rec := &recordingLoader{docs: docs, got: map[string]ast.NodeDocument{}}
		asm, err := AssembleTex(ctx, p, projRoot, units, rec, d.Solver, BookInfoOf(*m))
		if err != nil {
			return preflight.GeneratedFile{}, nil, err
		}
		seen.mu.Lock()
		seen.asm, seen.units, seen.docs = &asm, units, rec.got
		seen.mu.Unlock()
		bodies := make([]preflight.GeneratedFile, len(asm.Units))
		for i, u := range asm.Units {
			bodies[i] = preflight.GeneratedFile{Name: u.FileName, Content: string(u.Content)}
		}
		return preflight.GeneratedFile{Name: asm.PreambleFile, Content: string(asm.Preamble)}, bodies, nil
	}
	rep, err := preflight.NewRunner(d.Workspace, d.Compositions, preflight.WithTexAssembler(assemble)).Run(ctx, p)
	if err != nil {
		return fail(err)
	}
	res.Preflight = rep
	if rep.Blocked {
		return fail(fmt.Errorf("%w: %s", ErrPreflightBlocked, firstError(rep)))
	}
	seen.mu.Lock()
	asm, resolved, loaded := seen.asm, seen.units, seen.docs
	seen.mu.Unlock()
	if asm == nil || len(asm.Units) == 0 {
		// Every unit is empty (PF-RUN-000 warnings): there is nothing to compile.
		report(StageCopy, pctDone)
		return res
	}
	if len(resolved) != len(asm.Units) {
		return fail(fmt.Errorf("%w: %d units assembled from %d resolved units", ErrInvalidAssembly, len(asm.Units), len(resolved)))
	}

	// 2. Output paths, before anything is built.
	vars := PatternVars{ProjectSlug: ProjectSlug(m.Title), ProfileSlug: p.Slug, Date: pp.now()}
	var units []*pdfUnit
	for i, u := range asm.Units {
		if blankUnit(resolved[i], loaded) {
			res.Preflight.Diagnostics = append(res.Preflight.Diagnostics, blankUnitWarning(p, u.NodeSlug, u.FileName, "PDF"))
			continue
		}
		v := vars
		v.NodeSlug = u.NodeSlug
		out, err := ResolveOutputPath(rootDir, p.OutputPattern, v)
		if err != nil {
			return fail(err)
		}
		if err := checkOutputTarget(projRoot, rootDir, out, outputKind{ext: pdfExt}); err != nil {
			return fail(err)
		}
		units = append(units, &pdfUnit{file: u.FileName, nodeSlug: u.NodeSlug, output: out, content: u.Content})
	}
	if len(units) == 0 {
		report(StageCopy, pctDone)
		return res
	}
	if err := checkDistinctOutputs(units); err != nil {
		return fail(err)
	}
	binary, err := d.EngineBinary(ctx, p.EngineID)
	if err != nil {
		return fail(err)
	}

	// 3. Build directory: preamble, bodies, assets.
	ws, err := NewBuildWorkspace(rootDir, p.ID)
	if err != nil {
		return fail(err)
	}
	ok := false
	defer func() {
		if ok {
			if err := ws.Cleanup(); err != nil && res.Err == nil {
				res.Err = fmt.Errorf("exporter: pdf export of profile %s: %w", p.ID, err)
			}
			return
		}
		_ = ws.Close() // kept for its logs
		res.Err = keepBuildDir(res.Err, ws.Dir)
	}()

	report(StagePreamble, pctPreamble)
	if err := ws.WriteFile(asm.PreambleFile, asm.Preamble); err != nil {
		return fail(err)
	}
	report(StageBody, pctBody)
	for _, u := range units {
		if err := ws.WriteFile(u.file, u.content); err != nil {
			return fail(err)
		}
	}
	if err := ws.LinkAssets(rootDir, asm.Assets); err != nil {
		return fail(err)
	}
	if err := ws.PlaceInputs(rootDir, asm.extraInputs(asm.Assets)); err != nil {
		return fail(err)
	}

	// 4. TeX, once per unit.
	opts := d.TexOptions
	opts.HasCustomTeX = hasCustomTeX(p)
	opts.TrustConfirmed = d.TrustConfirmed
	opts.FontSet = profileFontSet(p)
	for i, u := range units {
		report(StageTex, texPctStart+(texPctEnd-texPctStart)*i/len(units))
		start := time.Now()
		tr, err := pp.runTex(ctx, d.Runner, binary, ws, u.file, opts)
		u.duration = time.Since(start)
		if err != nil {
			if noPages(tr, err) {
				res.Preflight.Diagnostics = append(res.Preflight.Diagnostics, blankUnitWarning(p, u.nodeSlug, u.file, "PDF"))
				continue
			}
			return fail(fmt.Errorf("unit %s: %w", u.file, explainFontError(err, tr.Log, p)))
		}
		u.pdf = filepath.Base(tr.PDFPath)
	}

	// 5. Metrics, then copy, both from the §9 read-back handle.
	// A cancellation after the last TeX run must not write any export.
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	report(StageMetrics, pctMetrics)
	for _, u := range units {
		if u.pdf == "" {
			continue
		}
		start := time.Now()
		if err := pp.measure(ws, u); err != nil {
			return fail(fmt.Errorf("unit %s: %w", u.file, err))
		}
		u.duration += time.Since(start)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	report(StageCopy, pctCopy)
	for _, u := range units {
		if u.pdf == "" {
			continue
		}
		start := time.Now()
		if err := copyOutput(ws, u.pdf, projRoot, rootDir, u.output); err != nil {
			return fail(fmt.Errorf("unit %s: %w", u.file, err))
		}
		u.duration += time.Since(start)
		res.Artifacts = append(res.Artifacts, ArtifactResult{
			OutputPath: u.output,
			PageCount:  u.pages,
			NodeSlug:   u.nodeSlug,
			DurationMs: u.duration.Milliseconds(),
		})
	}
	ok = true
	report(StageCopy, pctDone)
	return res
}

func (pp *pdfPipeline) now() time.Time {
	if pp.deps.Now != nil {
		return pp.deps.Now()
	}
	return time.Now()
}

// measure counts the pages of the unit's PDF through the read-back handle.
func (pp *pdfPipeline) measure(ws *BuildWorkspace, u *pdfUnit) error {
	f, err := ws.OpenTexOutput(u.pdf, pdfpages.MaxFileSize)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("exporter: stat %s: %w", u.pdf, err)
	}
	n, err := pp.countPages(f, info.Size())
	if err != nil {
		return fmt.Errorf("exporter: count pages of %s: %w", u.pdf, err)
	}
	u.pages = n
	return nil
}

// copyOutput copies the PDF name of ws, read through OpenTexOutput, to the absolute path out
// inside the project. The copy goes to a temp file next to out, created exclusively through
// the project root, is synced and renamed over out, so a reader never sees a partial PDF and
// a symlink swapped into the output directory cannot redirect the write outside the project.
func copyOutput(ws *BuildWorkspace, name string, projRoot *os.Root, rootDir, out string) (err error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(absRoot, out)
	if err != nil {
		return fmt.Errorf("exporter: output path %s: %w", out, err)
	}
	in, err := ws.OpenTexOutput(name, pdfpages.MaxFileSize)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return fmt.Errorf("exporter: stat %s: %w", name, err)
	}

	if dir := filepath.Dir(rel); dir != "." {
		if err := projRoot.MkdirAll(dir, buildDirPerm); err != nil {
			return fmt.Errorf("exporter: create output directory %s: %w", dir, err)
		}
	}
	removeStaleTemps(projRoot, rel, false)
	// <name>.tmp.<ulid>, the name fsutil.SweepTempFiles and removeStaleTemps remove after a crash.
	tmp := rel + ".tmp." + ids.New()
	f, err := projRoot.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, outputFilePerm)
	if err != nil {
		return fmt.Errorf("exporter: write %s: %w", out, err)
	}
	closed := false
	defer func() {
		if err == nil {
			return
		}
		if !closed {
			_ = f.Close()
		}
		_ = projRoot.Remove(tmp)
	}()
	if _, err = io.Copy(f, io.NewSectionReader(in, 0, info.Size())); err != nil {
		return fmt.Errorf("exporter: write %s: %w", out, err)
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("exporter: write %s: sync: %w", out, err)
	}
	closed = true
	if err = f.Close(); err != nil {
		return fmt.Errorf("exporter: write %s: close: %w", out, err)
	}
	if err = placeOutput(projRoot, tmp, rel); err != nil {
		return err
	}
	syncDirInRoot(projRoot, filepath.Dir(rel))
	return nil
}

// firstTempID is older than every temp name this process gives to an export: ULIDs sort by time.
var firstTempID = ids.New()

// removeStaleTemps removes the temp files (and, with dirs, directories) <rel>.tmp.<ulid> that an
// export to rel left behind when the app was killed. The sweep made when a project is opened does
// not reach the output directories. The names made by this process are kept: another profile of
// the batch may be writing to the same output. It is best effort: a leftover never stops an
// export.
func removeStaleTemps(root *os.Root, rel string, dirs bool) {
	d, err := root.Open(filepath.Dir(rel))
	if err != nil {
		return
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return
	}
	prefix := filepath.Base(rel) + ".tmp."
	for _, e := range entries {
		id, ok := strings.CutPrefix(e.Name(), prefix)
		if !ok || !ids.IsValid(id) || id >= firstTempID {
			continue
		}
		name := filepath.Join(filepath.Dir(rel), e.Name())
		switch {
		case e.Type().IsRegular():
			err = root.Remove(name)
		case dirs && e.IsDir():
			err = root.RemoveAll(name)
		default:
			continue
		}
		if err != nil {
			slog.Warn("exporter: leftover export file not removed", "name", e.Name(), "error", err)
		}
	}
}

// syncDirInRoot fsyncs dir inside root so the rename survives a crash. It is best effort, like
// fsutil's own directory sync: the new file is already in place. Windows cannot sync a
// directory handle.
func syncDirInRoot(root *os.Root, dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	d, err := root.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

// outputKind is what an export writes at its output path: a file whose name must end in ext
// (compared case-insensitively; "" accepts any name), or, when dir is set, a directory.
type outputKind struct {
	ext string
	dir bool
}

// checkOutputTarget refuses, with ErrInvalidProfile, an output path that would replace
// something other than an export of the kind want: the project root, the manifest, a path
// inside nodes/, assets/, preambles/ or build/, or a path below an existing entry that is not
// a real directory (a symlink to a directory could lead into a reserved one).
//
// For a file (want.dir false): a name without the extension want.ext, or an existing
// destination that is not a regular file (a symlink included, checked with Lstat).
// For a directory (want.dir true): a path equal to a reserved name too (assets itself, not only
// a path inside it), or an existing destination that is not an empty real directory, so a
// bundle never merges into or overwrites one, nor follows a symlink.
// Names are compared case-insensitively, as on case-insensitive file systems. It is the one
// output check every export target shares; ValidateProfile makes the part that needs no disk
// when a profile is saved (reservedTarget).
func checkOutputTarget(projRoot *os.Root, rootDir, out string, want outputKind) error {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(absRoot, out)
	if err != nil {
		return fmt.Errorf("exporter: output path %s: %w", out, err)
	}
	slash := filepath.ToSlash(rel)
	refuse := func(why string) error {
		return fmt.Errorf("%w: outputPattern: %s resolves to %q, %s", ErrInvalidProfile, out, slash, why)
	}
	if why := reservedTarget(slash, want.dir); why != "" {
		return refuse(why)
	}
	segs := strings.Split(slash, "/")
	if want.ext != "" && !strings.EqualFold(path.Ext(slash), want.ext) {
		return refuse("which does not end in " + want.ext)
	}
	for i := 1; i < len(segs); i++ {
		dir := filepath.FromSlash(strings.Join(segs[:i], "/"))
		info, err := projRoot.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return fmt.Errorf("exporter: output path %s: %w", out, err)
		}
		if !info.IsDir() {
			return refuse(fmt.Sprintf("below %q, which is not a directory (mode %s)", filepath.ToSlash(dir), info.Mode().Type()))
		}
	}
	info, err := projRoot.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("exporter: output path %s: %w", out, err)
	case want.dir && !info.IsDir():
		return refuse(fmt.Sprintf("an existing entry that is not a directory (mode %s)", info.Mode().Type()))
	case want.dir:
		empty, err := emptyDirInRoot(projRoot, rel)
		if err != nil {
			return fmt.Errorf("exporter: output path %s: %w", out, err)
		}
		if !empty {
			return refuse("an existing directory that is not empty, which an export must not merge into")
		}
	case !info.Mode().IsRegular():
		return refuse(fmt.Sprintf("an existing entry that is not a regular file (mode %s)", info.Mode().Type()))
	}
	return nil
}

// emptyDirInRoot reports whether the directory dir of root has no entries.
func emptyDirInRoot(root *os.Root, dir string) (bool, error) {
	d, err := root.Open(dir)
	if err != nil {
		return false, err
	}
	defer d.Close()
	_, err = d.ReadDir(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	return false, err
}

// checkDistinctOutputs refuses two units resolving to the same output path.
func checkDistinctOutputs(units []*pdfUnit) error {
	seen := map[string]string{}
	for _, u := range units {
		if other, dup := seen[u.output]; dup {
			return fmt.Errorf("%w: outputPattern: units %s and %s resolve to the same file %s", ErrInvalidProfile, other, u.file, u.output)
		}
		seen[u.output] = u.file
	}
	return nil
}

// hasCustomTeX reports whether the profile includes TeX the app did not generate (ADR-0002
// ruling 1). A custom preamble is custom TeX. So is a plugin preset: there is no signed solver
// preset yet, so plugin-provided options cannot be told apart from untrusted TeX.
func hasCustomTeX(p workspace.ExportProfile) bool {
	return p.PreambleSource == workspace.PreambleSourceCustomFile || p.PreambleSource == workspace.PreambleSourcePluginPreset
}

// profileFontSet is the font set a lualatex warm-up loads: the main font chosen in the
// profile's preamble values, when it is a name the cache accepts. Imported font files do not
// exist yet in the profile model.
func profileFontSet(p workspace.ExportProfile) LuaFontSet {
	var set LuaFontSet
	if p.PreambleSource == workspace.PreambleSourceCustomFile {
		return set
	}
	if name, ok := p.PreambleValues[solver.CoreMainFontID].(string); ok && luaFontNameRE.MatchString(name) {
		set.Names = []string{name}
	}
	return set
}

// noPages reports whether a failed run failed only because the document had no pages: the
// engine wrote no PDF and said so in its log ("No pages of output." from pdfTeX and XeTeX,
// "warning  (pdf backend): no pages of output." from LuaTeX).
func noPages(tr TexRunResult, err error) bool {
	return errors.Is(err, ErrTexReadBack) && errors.Is(err, fs.ErrNotExist) &&
		strings.Contains(strings.ToLower(tr.Log), "no pages of output")
}

// firstError returns the message of the first error diagnostic of rep.
func firstError(rep preflight.Report) string {
	for _, d := range rep.Diagnostics {
		if d.Severity == preflight.SeverityError {
			return fmt.Sprintf("%s %s: %s", d.RuleCode, d.FilePath, d.Message)
		}
	}
	return "an error diagnostic"
}

// keepBuildDir adds the kept build directory to err, so the user can find the logs.
func keepBuildDir(err error, dir string) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w (build directory kept for its logs: %s)", err, dir)
}
