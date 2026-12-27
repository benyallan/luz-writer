package exporter

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/platform/ids"
	"github.com/benyallan/luz-writer/internal/preflight"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// This file is the tex-bundle pipeline of references/04 §PIPELINE tex-bundle (spec04 §3.3,
// LW-053): preflight, then the same TeX the pdf pipeline would compile (the unit bodies, the
// preamble file and exactly the assets the unit references) written as a self-contained
// bundle, a directory or a .zip archive, that compiles elsewhere. No TeX engine runs.

// zipExt selects a zip archive as the bundle; any other output path is a directory.
const zipExt = ".zip"

// bundleModTime is the fixed modification time of every zip entry, so that two exports of the
// same project are byte-identical (DETERMINISM). It is the earliest time a zip DOS date holds.
var bundleModTime = time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC)

// bundleDirPerm is the mode of the directories of a directory bundle.
const bundleDirPerm fs.FileMode = 0o755

// TexBundleDeps are the collaborators of the tex-bundle pipeline.
type TexBundleDeps struct {
	// Workspace is the open project (*workspace.Service satisfies it). Required.
	Workspace preflight.Reader
	// Compositions resolves a composition into units. Nil means workspace.ResolveComposition.
	Compositions preflight.CompositionResolver
	// Solver is the preamble solver with the core catalog registered. Required for every
	// preamble source: custom_file profiles take their \documentclass from it (D-37).
	Solver *solver.Solver
	// Now is the clock for {date} in outputPattern. Nil means time.Now.
	Now func() time.Time
}

// texBundlePipeline implements Pipeline for targetFormat tex-bundle.
type texBundlePipeline struct {
	deps TexBundleDeps
}

// NewTexBundlePipeline returns the tex-bundle pipeline.
//
// Run, for one profile:
//  1. preflight, exactly as the pdf pipeline runs it (preflight.Runner with the generated TeX
//     of AssembleTex, the runner choosing the rules by preamble source); a Blocked report ends
//     the run with ErrPreflightBlocked before anything is written;
//  2. one bundle per composition unit with content: its body file (main.tex, or
//     main-<nodeSlug>.tex for split_per_node), the preamble file it \inputs
//     (preamble.generated.tex, or the base name of the custom preamble) and exactly the assets
//     its own nodes reference, at their project-relative paths below assets/ (each checked
//     with fsutil.CheckAssetPath), plus the project files a custom preamble reads, also at
//     their project-relative paths. A unit with nothing to print (blankUnit) would compile
//     to no pages, so it is skipped with a PF-RUN-000 warning;
//  3. the output path of every unit is resolved (ResolveOutputPath) and checked
//     (checkOutputTarget) before anything is written. A path ending in .zip (any case) is a
//     zip archive: entries sorted by name, each with a fixed modification time and mode, so
//     the archive is byte-identical across runs; it may replace an existing regular file.
//     Any other path is a directory, which must not exist or be an empty real directory: a
//     bundle never merges into or overwrites a non-empty directory, nor follows a symlink;
//  4. every bundle is staged next to its output, as <output>.tmp.<ulid>, through the project
//     root, synced, and only once all of them are staged is each renamed into place and its
//     parent directory synced. A failure removes the staged bundles and takes back the ones
//     already in place (placeBundles), so a failed profile changes no export. Only a crash
//     between two of those renames can leave some units new and others old.
//
// It uses no build directory, and the progress stages tex and metrics are skipped.
func NewTexBundlePipeline(deps TexBundleDeps) Pipeline {
	return &texBundlePipeline{deps: deps}
}

// bundleFile is one file of a bundle: its slash-separated name inside the bundle and either
// its content (unit body, preamble) or the project-relative path it is copied from (asset).
type bundleFile struct {
	name  string
	data  []byte
	asset string
}

// bundleUnit is one bundle being produced.
type bundleUnit struct {
	file     string // unit body file name
	nodeSlug string
	output   string // absolute output path
	rel      string // output path relative to the project root, OS separators
	zip      bool
	files    []bundleFile // sorted by name
	tmp      string       // staged name relative to the project root; "" until staged
	staged   fs.FileInfo  // the staged bundle, to know it again once in place
	prevDir  fs.FileInfo  // the empty directory at the output before placing, if any
	prevFile string       // where the file replaced at the output is kept until every unit is placed
	duration time.Duration
}

// recordingLoader is the DocLoader AssembleTex gets: it keeps every document it loaded, so the
// assets of each unit are read from the very documents preflight checked.
type recordingLoader struct {
	docs DocLoader
	mu   sync.Mutex
	got  map[string]ast.NodeDocument
}

func (l *recordingLoader) Load(nodeID string) (ast.NodeDocument, error) {
	d, err := l.docs.Load(nodeID)
	if err != nil {
		return d, err
	}
	l.mu.Lock()
	l.got[nodeID] = d
	l.mu.Unlock()
	return d, nil
}

func (bp *texBundlePipeline) Run(ctx context.Context, p workspace.ExportProfile, progress func(stage string, pct int)) (res ProfileResult) {
	res = ProfileResult{ProfileID: p.ID, Preflight: preflight.Report{ProfileID: p.ID, Diagnostics: []preflight.PreFlightDiagnostic{}}}
	report := func(stage string, pct int) {
		if progress != nil {
			progress(stage, pct)
		}
	}
	fail := func(err error) ProfileResult {
		res.Artifacts = nil
		res.Err = fmt.Errorf("exporter: tex-bundle export of profile %s: %w", p.ID, err)
		return res
	}
	d := bp.deps
	if d.Workspace == nil || d.Solver == nil {
		return fail(errors.New("tex-bundle pipeline: Workspace and Solver are required"))
	}
	if p.TargetFormat != workspace.FormatTexBundle {
		return fail(fmt.Errorf("%w: targetFormat: the tex-bundle pipeline cannot export %q", ErrInvalidProfile, p.TargetFormat))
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
		// Every unit is empty (PF-RUN-000 warnings): there is nothing to bundle.
		report(StageCopy, pctDone)
		return res
	}
	if len(resolved) != len(asm.Units) {
		return fail(fmt.Errorf("%w: %d units assembled from %d resolved units", ErrInvalidAssembly, len(asm.Units), len(resolved)))
	}

	// 2. Bundle contents and 3. output paths, before anything is written.
	report(StagePreamble, pctPreamble)
	vars := PatternVars{ProjectSlug: ProjectSlug(m.Title), ProfileSlug: p.Slug, Date: bp.now()}
	var units []*bundleUnit
	for i, u := range asm.Units {
		start := time.Now()
		if blankUnit(resolved[i], loaded) {
			res.Preflight.Diagnostics = append(res.Preflight.Diagnostics, blankUnitWarning(p, u.NodeSlug, u.FileName, "bundle"))
			continue
		}
		v := vars
		v.NodeSlug = u.NodeSlug
		out, err := ResolveOutputPath(rootDir, p.OutputPattern, v)
		if err != nil {
			return fail(err)
		}
		bu := &bundleUnit{file: u.FileName, nodeSlug: u.NodeSlug, output: out, zip: strings.EqualFold(filepath.Ext(out), zipExt)}
		want := outputKind{dir: true}
		if bu.zip {
			want = outputKind{ext: zipExt}
		}
		if err := checkOutputTarget(projRoot, rootDir, out, want); err != nil {
			return fail(err)
		}
		if bu.rel, err = relToRoot(rootDir, out); err != nil {
			return fail(err)
		}
		if bu.files, err = bundleFiles(u, asm, unitAssets(resolved[i], loaded)); err != nil {
			return fail(fmt.Errorf("unit %s: %w", u.FileName, err))
		}
		bu.duration = time.Since(start)
		units = append(units, bu)
	}
	if err := checkDistinctBundles(units); err != nil {
		return fail(err)
	}
	if len(units) == 0 {
		report(StageCopy, pctDone)
		return res
	}

	// 4. Stage every bundle, then move them all into place.
	report(StageBody, pctBody)
	defer func() {
		for _, u := range units {
			if u.tmp != "" {
				_ = projRoot.RemoveAll(u.tmp)
			}
		}
	}()
	for _, u := range units {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		start := time.Now()
		if err := stageBundle(ctx, projRoot, u); err != nil {
			return fail(fmt.Errorf("unit %s: %w", u.file, err))
		}
		u.duration += time.Since(start)
	}
	// A cancellation after staging must not write any export.
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	report(StageCopy, pctCopy)
	if err := placeBundles(projRoot, units); err != nil {
		return fail(err)
	}
	for _, u := range units {
		res.Artifacts = append(res.Artifacts, ArtifactResult{
			OutputPath: u.output,
			NodeSlug:   u.nodeSlug,
			DurationMs: u.duration.Milliseconds(),
		})
	}
	report(StageCopy, pctDone)
	return res
}

func (bp *texBundlePipeline) now() time.Time {
	if bp.deps.Now != nil {
		return bp.deps.Now()
	}
	return time.Now()
}

// blankUnit reports whether no node of u has anything to print, as the document of a node just
// created does not (ast.NewEmptyDocument). Every pipeline skips such a unit with a PF-RUN-000
// warning: without this check its export would be the title page alone (D-42).
func blankUnit(u wsvc.ResolvedUnit, docs map[string]ast.NodeDocument) bool {
	for _, n := range u.Nodes {
		if slices.ContainsFunc(docs[n.ID].Doc.Content, prints) {
			return false
		}
	}
	return true
}

// prints reports whether block or inline node n puts something in the book (LW-263): text other
// than spaces, a footnote, an image, a scene break, a table, a table of contents entry with a
// title of its own, or a chapter or section, even one with an empty title. Empty paragraphs,
// lists and quotes do not. Any other node counts as printing, so nothing is skipped by mistake.
func prints(n ast.Node) bool {
	switch n.Type {
	case ast.NodeText:
		return strings.TrimSpace(n.Text) != ""
	case ast.NodeHardBreak:
		return false
	case ast.NodeBulletList, ast.NodeOrderedList, ast.NodeListItem:
	case ast.NodeParagraph, ast.NodeBlockquote, ast.NodeSemanticContainer:
		a := ast.ParseBlockAttrs(n)
		if _, section := tocLevelByRole[a.Role]; section {
			return true
		}
		if a.IncludeInToc && a.TocTitle != nil && strings.TrimSpace(*a.TocTitle) != "" {
			return true
		}
	default: // heading included: every one is a chapter, a section or a lower title
		return true
	}
	return slices.ContainsFunc(n.Content, prints)
}

// blankUnitWarning is the PF-RUN-000 warning of a unit with nothing to print; output is what
// was not written for it ("PDF", "bundle").
func blankUnitWarning(p workspace.ExportProfile, nodeSlug, file, output string) preflight.PreFlightDiagnostic {
	what := "the composition"
	if nodeSlug != "" {
		what = fmt.Sprintf("the unit %q", nodeSlug)
	}
	return preflight.PreFlightDiagnostic{
		RuleCode: preflight.RunnerCode,
		Severity: preflight.SeverityWarning,
		FilePath: file,
		Message:  fmt.Sprintf("%s of profile %q has no printable content, so no %s was written for it", what, p.Name, output),
	}
}

// unitAssets returns the asset paths the nodes of u reference (sorted, unique).
func unitAssets(u wsvc.ResolvedUnit, docs map[string]ast.NodeDocument) []string {
	set := map[string]bool{}
	for _, n := range u.Nodes {
		if d, ok := docs[n.ID]; ok {
			collectAssets(&d.Doc, set)
		}
	}
	out := make([]string, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	slices.Sort(out)
	return out
}

// bundleFiles lists the files of the bundle of unit u: its body, the preamble, its assets and
// the project files a custom preamble reads, sorted by name. Every name is checked so that a bundle can never hold an absolute name or a
// ".." segment: the body and the preamble are single path segments (fsutil.CheckSegment) and
// every asset passes fsutil.CheckAssetPath and is one AssembleTex reported. No file may also be
// a directory of another (a top-level file named assets, in any case).
func bundleFiles(u TexUnit, asm *TexAssembly, assets []string) ([]bundleFile, error) {
	files := []bundleFile{{name: u.FileName, data: u.Content}, {name: asm.PreambleFile, data: asm.Preamble}}
	for _, f := range files {
		if err := fsutil.CheckSegment(f.name); err != nil {
			return nil, fmt.Errorf("%w: bundle file: %w", ErrInvalidAssembly, err)
		}
		if strings.EqualFold(f.name, fsutil.AssetsDir) {
			return nil, fmt.Errorf("%w: bundle file %q has the name of the assets directory", ErrInvalidAssembly, f.name)
		}
	}
	if strings.EqualFold(files[0].name, files[1].name) {
		return nil, fmt.Errorf("%w: preamble file %q has the name of the unit file", ErrInvalidAssembly, files[1].name)
	}
	for _, a := range assets {
		if err := fsutil.CheckAssetPath(a); err != nil {
			return nil, fmt.Errorf("bundle asset: %w", err)
		}
		if _, ok := slices.BinarySearch(asm.Assets, a); !ok {
			return nil, fmt.Errorf("%w: asset %q is not in the assembly", ErrInvalidAssembly, a)
		}
		files = append(files, bundleFile{name: a, asset: a})
	}
	for _, in := range asm.extraInputs(assets) {
		if g := preflight.InputNameClash(in.Path, []string{u.FileName, asm.PreambleFile}); g != "" {
			return nil, fmt.Errorf("%w: preamble input %q has the name of the bundle file %q", ErrInvalidAssembly, in.Path, g)
		}
		if in.TeX {
			files = append(files, bundleFile{name: in.Path, data: []byte(in.Source)})
		} else {
			files = append(files, bundleFile{name: in.Path, asset: in.Path})
		}
	}
	slices.SortFunc(files, func(a, b bundleFile) int { return strings.Compare(a.name, b.name) })
	return files, nil
}

// checkDistinctBundles refuses two units resolving to the same output, or one output inside
// another (a directory bundle holding another unit's bundle). Paths are compared
// case-insensitively, as on case-insensitive file systems.
func checkDistinctBundles(units []*bundleUnit) error {
	for i, a := range units {
		for _, b := range units[i+1:] {
			if overlappingOutputs(a.output, b.output) {
				return fmt.Errorf("%w: outputPattern: units %s and %s resolve to overlapping outputs %s and %s", ErrInvalidProfile, a.file, b.file, a.output, b.output)
			}
		}
	}
	return nil
}

// overlappingOutputs reports whether the absolute paths a and b are the same output or one is
// inside the other, comparing without case.
func overlappingOutputs(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	sep := string(filepath.Separator)
	return a == b || strings.HasPrefix(b, a+sep) || strings.HasPrefix(a, b+sep)
}

// relToRoot returns out relative to rootDir.
func relToRoot(rootDir, out string) (string, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absRoot, out)
	if err != nil {
		return "", fmt.Errorf("exporter: output path %s: %w", out, err)
	}
	return rel, nil
}

// stageBundle writes the bundle of u to <u.rel>.tmp.<ulid> next to its output, through the
// project root, and records the name in u.tmp once something exists to remove.
func stageBundle(ctx context.Context, projRoot *os.Root, u *bundleUnit) error {
	if dir := filepath.Dir(u.rel); dir != "." {
		if err := projRoot.MkdirAll(dir, buildDirPerm); err != nil {
			return fmt.Errorf("exporter: create output directory %s: %w", dir, err)
		}
	}
	removeStaleTemps(projRoot, u.rel, !u.zip)
	// <name>.tmp.<ulid>, the atomic-write temp name (fsutil.SweepTempFiles, removeStaleTemps).
	tmp := u.rel + ".tmp." + ids.New()
	if u.zip {
		f, err := projRoot.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, outputFilePerm)
		if err != nil {
			return fmt.Errorf("exporter: write %s: %w", u.output, err)
		}
		u.tmp = tmp
		werr := writeZip(ctx, projRoot, f, u.files)
		if werr == nil {
			werr = f.Sync()
		}
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			return fmt.Errorf("exporter: write %s: %w", u.output, werr)
		}
		return nil
	}
	if err := projRoot.Mkdir(tmp, bundleDirPerm); err != nil {
		return fmt.Errorf("exporter: write %s: %w", u.output, err)
	}
	u.tmp = tmp
	dst, err := projRoot.OpenRoot(tmp)
	if err != nil {
		return fmt.Errorf("exporter: write %s: %w", u.output, err)
	}
	defer dst.Close()
	if err := writeDir(ctx, projRoot, dst, u.files); err != nil {
		return fmt.Errorf("exporter: write %s: %w", u.output, err)
	}
	return nil
}

// writeZip writes files to w as a deterministic zip archive: the entries in the order given
// (sorted by name), deflated, each with bundleModTime and mode 0644.
func writeZip(ctx context.Context, projRoot *os.Root, w io.Writer, files []bundleFile) error {
	zw := zip.NewWriter(w)
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !validEntryName(f.name) {
			return fmt.Errorf("%w: zip entry %q", fsutil.ErrPathTraversal, f.name)
		}
		h := &zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: bundleModTime}
		h.SetMode(outputFilePerm)
		ew, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		if err := copyBundleFile(projRoot, ew, f); err != nil {
			return err
		}
	}
	return zw.Close()
}

// writeDir writes files into the staged directory dst, creating their parent directories,
// each file created exclusively and synced; the directories are synced last.
func writeDir(ctx context.Context, projRoot, dst *os.Root, files []bundleFile) error {
	dirs := map[string]bool{".": true}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !validEntryName(f.name) {
			return fmt.Errorf("%w: bundle entry %q", fsutil.ErrPathTraversal, f.name)
		}
		name := filepath.FromSlash(f.name)
		if dir := filepath.Dir(name); dir != "." {
			if err := dst.MkdirAll(dir, bundleDirPerm); err != nil {
				return err
			}
			for d := dir; d != "."; d = filepath.Dir(d) {
				dirs[d] = true
			}
		}
		if err := writeDirFile(projRoot, dst, name, f); err != nil {
			return err
		}
	}
	for d := range dirs {
		syncDirInRoot(dst, d)
	}
	return nil
}

func writeDirFile(projRoot, dst *os.Root, name string, f bundleFile) (err error) {
	out, err := dst.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, outputFilePerm)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
	}()
	if err := copyBundleFile(projRoot, out, f); err != nil {
		return err
	}
	return out.Sync()
}

// copyBundleFile writes the content of f to w: its data, or its asset read through the
// project root (so a symlink leading outside the project is refused), which must be a regular
// file.
func copyBundleFile(projRoot *os.Root, w io.Writer, f bundleFile) error {
	if f.asset == "" {
		_, err := io.Copy(w, bytes.NewReader(f.data))
		return err
	}
	in, err := projRoot.Open(filepath.FromSlash(f.asset))
	if err != nil {
		return fmt.Errorf("asset %q: %w", f.asset, err)
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return fmt.Errorf("asset %q: %w", f.asset, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("asset %q: not a regular file (mode %s)", f.asset, info.Mode().Type())
	}
	if _, err := io.Copy(w, in); err != nil {
		return fmt.Errorf("asset %q: %w", f.asset, err)
	}
	return nil
}

// validEntryName reports whether name is a clean, relative, slash-separated bundle name with
// no "." or ".." segment, no backslash and no NUL: the last guard before a name reaches a
// zip entry or the disk.
func validEntryName(name string) bool {
	if name == "" || path.IsAbs(name) || strings.ContainsAny(name, "\\\x00") || path.Clean(name) != name {
		return false
	}
	for _, s := range strings.Split(name, "/") {
		if s == "." || s == ".." {
			return false
		}
	}
	return filepath.IsLocal(filepath.FromSlash(name))
}

// placeBundles puts every staged bundle in place, or none: when one fails, the outputs of the
// units before it go back to what they were. What a bundle left behind at u.tmp is the
// caller's to remove.
func placeBundles(projRoot *os.Root, units []*bundleUnit) error {
	for i, u := range units {
		start := time.Now()
		// Nothing can fail after the last unit, so the file it replaces is not kept.
		err := recordPrevious(projRoot, u, i < len(units)-1)
		if err == nil {
			err = placeBundle(projRoot, u)
		}
		if err != nil {
			err = fmt.Errorf("unit %s: %w", u.file, err)
			for _, p := range slices.Backward(units[:i+1]) {
				if uerr := takeBackBundle(projRoot, p); uerr != nil {
					err = fmt.Errorf("%w; %w", err, uerr)
				}
			}
			return err
		}
		u.duration += time.Since(start)
	}
	for _, u := range units {
		if u.prevFile != "" {
			_ = projRoot.Remove(u.prevFile)
		}
	}
	return nil
}

// recordPrevious notes what is at the output of u, for takeBackBundle. With keep, the file a zip
// is about to replace gets a second name (a hard link, so the output is never missing); a file
// system without links moves it there instead.
func recordPrevious(projRoot *os.Root, u *bundleUnit, keep bool) error {
	var err error
	if u.staged, err = projRoot.Lstat(u.tmp); err != nil {
		return fmt.Errorf("exporter: write %s: %w", u.output, err)
	}
	prev, err := projRoot.Lstat(u.rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("exporter: write %s: %w", u.output, err)
	case !u.zip:
		if prev.IsDir() {
			u.prevDir = prev
		}
		return nil // placeBundle refuses anything but an empty directory
	case !prev.Mode().IsRegular():
		return fmt.Errorf("exporter: write %s: the output is not a regular file (mode %s)", u.output, prev.Mode().Type())
	case !keep:
		return nil
	}
	name := u.rel + ".tmp." + ids.New()
	if projRoot.Link(u.rel, name) != nil {
		if err := placeOutput(projRoot, u.rel, name); err != nil {
			return err
		}
	}
	u.prevFile = name
	return nil
}

// takeBackBundle returns the output of u to what recordPrevious found. It moves the bundle back
// to u.tmp and never touches an entry that is not the bundle this export staged.
func takeBackBundle(projRoot *os.Root, u *bundleUnit) error {
	if u.staged == nil {
		return nil
	}
	failed := func(err error) error {
		if u.prevFile != "" {
			return fmt.Errorf("%q could not be put back, its previous version is %q: %w", filepath.ToSlash(u.rel), filepath.ToSlash(u.prevFile), err)
		}
		return fmt.Errorf("%q could not be put back as it was: %w", filepath.ToSlash(u.rel), err)
	}
	cur, err := projRoot.Lstat(u.rel)
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return failed(err)
	case err == nil && !os.SameFile(cur, u.staged):
		// Never replaced, or replaced by someone else since.
		if u.prevFile != "" {
			_ = projRoot.Remove(u.prevFile)
		}
		return nil
	case u.prevFile != "":
		if err := fsutil.RenameInRoot(projRoot, u.prevFile, u.rel); err != nil {
			return failed(err)
		}
	default:
		if err == nil {
			if err := fsutil.RenameInRoot(projRoot, u.rel, u.tmp); err != nil {
				return failed(err)
			}
		}
		if u.prevDir != nil {
			if err := projRoot.Mkdir(u.rel, u.prevDir.Mode().Perm()); err != nil {
				return failed(err)
			}
		}
	}
	syncDirInRoot(projRoot, filepath.Dir(u.rel))
	return nil
}

// placeBundle renames the staged bundle of u into place and syncs the parent directory. A zip
// replaces an existing regular file. A directory bundle replaces only a missing entry or an
// empty real directory: rename(2) itself refuses a non-empty directory, a file and a symlink
// there; where the OS cannot rename over an empty directory (Windows), that directory is
// removed first, which also fails if it is no longer empty. The output is then missing until the
// rename right after it; if that fails, takeBackBundle creates the directory again.
func placeBundle(projRoot *os.Root, u *bundleUnit) error {
	var err error
	if u.zip {
		err = placeOutput(projRoot, u.tmp, u.rel)
	} else {
		err = placeBundleDir(projRoot, u.tmp, u.rel)
	}
	if err != nil {
		return err
	}
	syncDirInRoot(projRoot, filepath.Dir(u.rel))
	return nil
}

// placeBundleDir tries once before it retries: Windows refuses to rename over any directory with
// the error it gives for a file in use, and waiting does not help there.
func placeBundleDir(projRoot *os.Root, tmp, rel string) error {
	err := projRoot.Rename(tmp, rel)
	if err == nil {
		return nil
	}
	info, lerr := projRoot.Lstat(rel)
	switch {
	case errors.Is(lerr, fs.ErrNotExist): // only a file of the staged directory can be in use
		return placeOutput(projRoot, tmp, rel)
	case lerr == nil && info.IsDir():
		if rerr := projRoot.Remove(rel); rerr != nil {
			return outputError(rel, rerr, fsutil.IsInUse)
		}
		return placeOutput(projRoot, tmp, rel)
	}
	return fmt.Errorf("exporter: write %s: rename: %w", rel, err)
}
