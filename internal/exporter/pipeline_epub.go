package exporter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/texgen"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/exporter/epub"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/platform/ids"
	"github.com/benyallan/luz-writer/internal/preflight"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// This file is the epub pipeline of references/04 §PIPELINE epub (spec04 §3.2, LW-056): a
// native Go EPUB 3.2 built from the composition, without TeX.

// ErrUnsupportedImage: a bookImage whose file type EPUB reading systems cannot show.
var ErrUnsupportedImage = errors.New("exporter: image type not supported in EPUB")

// FormatEPUB is the targetFormat the epub pipeline is registered under.
const FormatEPUB = workspace.FormatEPUB

// epubExt is the extension an epub output must have.
const epubExt = ".epub"

// maxEPUBAsset caps the size of one image copied into an EPUB.
const maxEPUBAsset = 64 << 20

// Locations inside EPUB/: sections and the stylesheet live apart from the project's assets/,
// so a project asset can never take their names.
const (
	epubSectionsDir = "sections"
	epubStylesheet  = "styles/luz.css"
	epubNav         = "nav.xhtml"
)

// epubImageTypes are the core media types of EPUB 3.2 images, by lower-case extension.
var epubImageTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".svg":  "image/svg+xml",
	".webp": "image/webp",
}

// EPUBDeps are the collaborators of the epub pipeline.
type EPUBDeps struct {
	// Workspace is the open project (*workspace.Service satisfies it). Required.
	Workspace preflight.Reader
	// Compositions resolves a composition into units. Nil means workspace.ResolveComposition.
	Compositions preflight.CompositionResolver
	// Now is the clock for {date} in outputPattern and dcterms:modified. Nil means time.Now.
	Now func() time.Time
}

type epubPipeline struct {
	deps EPUBDeps
}

// NewEPUBPipeline returns the epub pipeline.
//
// Run, for one profile:
//  1. preflight with PF-AST-004 and PF-REF-005 on the composition (the profile's preamble
//     source is ignored: an EPUB has no preamble, so no TeX rule runs); a Blocked report ends
//     the run with ErrPreflightBlocked before anything is written;
//  2. one EPUB per composition unit with content (merged: one; split_per_node: one per unit).
//     A unit whose nodes all have empty documents is skipped with a PF-RUN-000 warning. Each
//     book holds one section per content node (EPUB/sections/sec-NN.xhtml, rendered by
//     epub.RenderSection), EPUB/nav.xhtml (the composition nodes nested by tree depth, with
//     the includeInToc blocks of each node under it, nested by level), the base stylesheet
//     and exactly the images its nodes reference, under EPUB/assets/ with their media types.
//     An image type outside PNG, JPEG, GIF, SVG and WebP fails with ErrUnsupportedImage;
//  3. every output path is resolved and checked (it must end in .epub and stay out of the
//     project's reserved directories) before anything is written; two units may not share
//     one;
//  4. every book is staged next to its output as <output>.tmp.<ulid>, synced, and only once
//     all are staged is each renamed into place. A failure removes the staged files, so a
//     failed profile changes no export.
//
// PageCount is 0. The progress stages tex and metrics are skipped.
func NewEPUBPipeline(deps EPUBDeps) Pipeline {
	return &epubPipeline{deps: deps}
}

// epubUnit is one book being produced.
type epubUnit struct {
	nodeSlug string
	output   string // absolute
	rel      string // relative to the project root, OS separators
	data     []byte
	tmp      string
	duration time.Duration
}

func (ep *epubPipeline) Run(ctx context.Context, p workspace.ExportProfile, progress func(stage string, pct int)) (res ProfileResult) {
	res = ProfileResult{ProfileID: p.ID, Preflight: preflight.Report{ProfileID: p.ID, Diagnostics: []preflight.PreFlightDiagnostic{}}}
	report := func(stage string, pct int) {
		if progress != nil {
			progress(stage, pct)
		}
	}
	fail := func(err error) ProfileResult {
		res.Artifacts = nil
		res.Err = fmt.Errorf("exporter: epub export of profile %s: %w", p.ID, err)
		return res
	}
	d := ep.deps
	if d.Workspace == nil {
		return fail(errors.New("epub pipeline: Workspace is required"))
	}
	if p.TargetFormat != workspace.FormatEPUB {
		return fail(fmt.Errorf("%w: targetFormat: the epub pipeline cannot export %q", ErrInvalidProfile, p.TargetFormat))
	}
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

	// 1. Preflight: only the composition rules (no preamble in an EPUB).
	report(StagePreflight, pctPreflight)
	pf := p
	pf.PreambleSource = workspace.PreambleSourceSolver
	pf.CustomPreamblePath = ""
	rep, err := preflight.NewRunner(d.Workspace, d.Compositions).Run(ctx, pf)
	if err != nil {
		return fail(err)
	}
	rep.ProfileID = p.ID
	res.Preflight = rep
	if rep.Blocked {
		return fail(fmt.Errorf("%w: %s", ErrPreflightBlocked, firstError(rep)))
	}

	// 2. Books and 3. output paths, before anything is written.
	report(StageBody, pctBody)
	resolve := d.Compositions
	if resolve == nil {
		resolve = wsvc.ResolveComposition
	}
	units, err := resolve(*m, p.CompositionID)
	if err != nil {
		return fail(err)
	}
	anchors, err := wsvc.BuildAnchorIndex(*m, docs)
	if err != nil {
		return fail(err)
	}
	now := ep.now()
	vars := PatternVars{ProjectSlug: ProjectSlug(m.Title), ProfileSlug: p.Slug, Date: now}
	var books []*epubUnit
	for _, u := range units {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if len(u.Nodes) == 0 {
			continue // preflight already reported the empty unit
		}
		start := time.Now()
		loaded := make(map[string]ast.NodeDocument, len(u.Nodes))
		for _, n := range u.Nodes {
			doc, err := docs.Load(n.ID)
			if err != nil {
				return fail(err)
			}
			loaded[n.ID] = doc
		}
		if blankUnit(u, loaded) {
			res.Preflight.Diagnostics = append(res.Preflight.Diagnostics, blankEPUBWarning(p, u))
			continue
		}
		v := vars
		v.NodeSlug = u.RootSlug
		out, err := ResolveOutputPath(rootDir, p.OutputPattern, v)
		if err != nil {
			return fail(err)
		}
		if err := checkOutputTarget(projRoot, rootDir, out, outputKind{ext: epubExt}); err != nil {
			return fail(err)
		}
		rel, err := relToRoot(rootDir, out)
		if err != nil {
			return fail(err)
		}
		data, err := buildEPUB(projRoot, *m, u, loaded, anchors, now)
		if err != nil {
			return fail(fmt.Errorf("unit %q: %w", u.RootSlug, err))
		}
		books = append(books, &epubUnit{nodeSlug: u.RootSlug, output: out, rel: rel, data: data, duration: time.Since(start)})
	}
	for i, a := range books {
		for _, b := range books[i+1:] {
			if strings.EqualFold(a.output, b.output) {
				return fail(fmt.Errorf("%w: outputPattern: units %q and %q both resolve to %s", ErrInvalidProfile, a.nodeSlug, b.nodeSlug, a.output))
			}
		}
	}
	if len(books) == 0 {
		report(StageCopy, pctDone)
		return res
	}

	// 4. Stage every book, then move them all into place.
	defer func() {
		for _, b := range books {
			if b.tmp != "" {
				_ = projRoot.Remove(b.tmp)
			}
		}
	}()
	for _, b := range books {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		start := time.Now()
		if err := stageFile(projRoot, b); err != nil {
			return fail(err)
		}
		b.duration += time.Since(start)
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	report(StageCopy, pctCopy)
	for _, b := range books {
		start := time.Now()
		if err := projRoot.Rename(b.tmp, b.rel); err != nil {
			return fail(fmt.Errorf("write %s: rename: %w", b.output, err))
		}
		b.tmp = ""
		syncDirInRoot(projRoot, filepath.Dir(b.rel))
		b.duration += time.Since(start)
		res.Artifacts = append(res.Artifacts, ArtifactResult{
			OutputPath: b.output,
			PageCount:  0,
			NodeSlug:   b.nodeSlug,
			DurationMs: b.duration.Milliseconds(),
		})
	}
	report(StageCopy, pctDone)
	return res
}

func (ep *epubPipeline) now() time.Time {
	if ep.deps.Now != nil {
		return ep.deps.Now()
	}
	return time.Now()
}

// stageFile writes b.data to a temp file next to b.rel, created exclusively through the project
// root and synced, and records its name in b.tmp.
func stageFile(projRoot *os.Root, b *epubUnit) error {
	if dir := filepath.Dir(b.rel); dir != "." {
		if err := projRoot.MkdirAll(dir, buildDirPerm); err != nil {
			return fmt.Errorf("create output directory %s: %w", dir, err)
		}
	}
	// <name>.tmp.<ulid>, the name fsutil.SweepTempFiles removes after a crash.
	tmp := b.rel + ".tmp." + ids.New()
	f, err := projRoot.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, outputFilePerm)
	if err != nil {
		return fmt.Errorf("write %s: %w", b.output, err)
	}
	b.tmp = tmp
	_, werr := f.Write(b.data)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("write %s: %w", b.output, werr)
	}
	return nil
}

// blankEPUBWarning is the PF-RUN-000 warning of a unit whose nodes are all empty.
func blankEPUBWarning(p workspace.ExportProfile, u wsvc.ResolvedUnit) preflight.PreFlightDiagnostic {
	what := "the composition"
	if u.RootSlug != "" {
		what = fmt.Sprintf("the unit %q", u.RootSlug)
	}
	return preflight.PreFlightDiagnostic{
		RuleCode: preflight.RunnerCode,
		Severity: preflight.SeverityWarning,
		Message:  fmt.Sprintf("%s of profile %q has no content, so no EPUB was written for it", what, p.Name),
	}
}

// buildEPUB assembles the book of unit u in memory.
func buildEPUB(projRoot *os.Root, m workspace.ProjectManifest, u wsvc.ResolvedUnit, docs map[string]ast.NodeDocument,
	anchors epub.AnchorResolver, now time.Time) ([]byte, error) {
	files := make(map[string]string, len(u.Nodes))
	for i, n := range u.Nodes {
		files[n.ID] = fmt.Sprintf("sec-%02d.xhtml", i+1)
	}
	lang := strings.TrimSpace(m.DefaultLanguage)
	xctx := epub.XHTMLContext{FileForNode: files, Anchors: anchors, Language: lang, Stylesheet: "../" + epubStylesheet}

	var buf bytes.Buffer
	w, err := epub.NewWriter(&buf)
	if err != nil {
		return nil, err
	}
	spine := make([]string, 0, len(u.Nodes))
	sections := make([]navNode, 0, len(u.Nodes))
	var levels headingLevels
	for i, n := range u.Nodes {
		doc := docs[n.ID]
		// The same heading shift as the PDF (assemble_tex.go): a node's top heading sits one
		// level below its parent node's (LW-252).
		sctx := xctx
		sctx.HeadingOffset = levels.place(u.Depths[i], doc)
		data, err := epub.RenderSection(doc, n.Title, sctx)
		if err != nil {
			return nil, fmt.Errorf("node %s: %w", n.ID, err)
		}
		href := epubSectionsDir + "/" + files[n.ID]
		if err := w.AddFile(href, "application/xhtml+xml", data, ""); err != nil {
			return nil, err
		}
		spine = append(spine, href)
		sections = append(sections, navNode{depth: u.Depths[i], entry: sectionEntry(n.Title, href, doc.Doc.Content)})
	}
	if err := w.AddFile(epubNav, "application/xhtml+xml", epub.BuildNav(nestByDepth(sections)), "nav"); err != nil {
		return nil, err
	}
	if err := w.AddFile(epubStylesheet, "text/css", epub.StyleCSS, ""); err != nil {
		return nil, err
	}

	// Images, exactly those the unit's nodes reference, in sorted order.
	set := map[string]bool{}
	for _, n := range u.Nodes {
		d := docs[n.ID]
		collectAssets(&d.Doc, set)
	}
	assets := make([]string, 0, len(set))
	for a := range set {
		assets = append(assets, a)
	}
	slices.Sort(assets)
	for _, a := range assets {
		if err := fsutil.CheckAssetPath(a); err != nil {
			return nil, fmt.Errorf("image: %w", err)
		}
		mt, ok := epubImageTypes[strings.ToLower(path.Ext(a))]
		if !ok {
			return nil, fmt.Errorf("%w: %q (use PNG, JPEG, GIF, SVG or WebP)", ErrUnsupportedImage, a)
		}
		data, err := readAsset(projRoot, a)
		if err != nil {
			return nil, err
		}
		if err := w.AddFile(a, mt, data, ""); err != nil {
			return nil, err
		}
	}

	// One book per split unit: each needs its own title and identifier.
	title := unitBookTitle(m.Title, u)
	ident, err := epub.DefaultIdentifier(m.ProjectID)
	if err != nil {
		return nil, err
	}
	if u.RootNodeID != "" {
		ident = "urn:luz-writer:" + m.ProjectID + ":" + u.RootNodeID
	}
	if lang == "" {
		lang = "und"
	}
	var creators []string
	for _, a := range m.Authors {
		creators = append(creators, a.Name)
	}
	meta := epub.Metadata{Title: title, Creators: creators, Language: lang, Identifier: ident, Modified: now}
	if err := w.Close(meta, spine); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// readAsset reads one project asset through the project root, refusing a file that is not a
// regular file or is larger than maxEPUBAsset.
func readAsset(projRoot *os.Root, asset string) ([]byte, error) {
	f, err := projRoot.Open(filepath.FromSlash(asset))
	if err != nil {
		return nil, fmt.Errorf("image %q: %w", asset, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("image %q: %w", asset, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("image %q: not a regular file", asset)
	}
	if info.Size() > maxEPUBAsset {
		return nil, fmt.Errorf("image %q: larger than %d MiB", asset, maxEPUBAsset>>20)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxEPUBAsset+1))
	if err != nil {
		return nil, fmt.Errorf("image %q: %w", asset, err)
	}
	if len(data) > maxEPUBAsset {
		return nil, fmt.Errorf("image %q: larger than %d MiB", asset, maxEPUBAsset>>20)
	}
	return data, nil
}

// navNode is a nav entry with the nesting depth it is placed by.
type navNode struct {
	depth int
	entry epub.NavEntry
}

// nestByDepth nests entries given in document order: each entry becomes a child of the closest
// preceding entry with a smaller depth, or a top-level entry when there is none.
func nestByDepth(items []navNode) []epub.NavEntry {
	type frame struct {
		depth   int
		entries *[]epub.NavEntry
	}
	var root []epub.NavEntry
	stack := []frame{{depth: -1 << 30, entries: &root}}
	for _, it := range items {
		for len(stack) > 1 && stack[len(stack)-1].depth >= it.depth {
			stack = stack[:len(stack)-1]
		}
		parent := stack[len(stack)-1].entries
		*parent = append(*parent, it.entry)
		last := &(*parent)[len(*parent)-1]
		stack = append(stack, frame{depth: it.depth, entries: &last.Children})
	}
	return root
}

// sectionEntry is the nav entry of one section: the node title linking to the section, with the
// section's includeInToc blocks under it. When the first of those blocks is a sectioning heading
// (chapter, section or subsection) it is the node's own heading, so it becomes the node entry
// (its title and anchor) instead of a child repeating the node (LW-245); the blocks nested
// under it and the later top-level blocks become the children.
func sectionEntry(nodeTitle, href string, blocks []ast.Node) epub.NavEntry {
	children, headed := blockEntries(blocks, href)
	if !headed {
		return epub.NavEntry{Title: nodeTitle, Href: href, Children: children}
	}
	head := children[0]
	head.Children = append(head.Children, children[1:]...)
	return head
}

// tocLevelByRole is the TOC level of the sectioning roles.
var tocLevelByRole = map[string]int{ast.RoleChapter: 1, ast.RoleSection: 2, ast.RoleSubsection: 3}

// blockEntries lists the includeInToc blocks of a section (in document order, searching inside
// blockquotes and semanticContainers), nested by level: the sectioning roles chapter, section
// and subsection are levels 1, 2 and 3; any other block uses tocLevel. Each links to its
// anchorId in sectionHref, or to the section itself when it has none. The title is tocTitle,
// or the block's text. headed reports that the first entry comes from a sectioning role and no
// later entry has a smaller level.
func blockEntries(blocks []ast.Node, sectionHref string) (entries []epub.NavEntry, headed bool) {
	var items []navNode
	var walk func([]ast.Node)
	walk = func(nodes []ast.Node) {
		for _, n := range nodes {
			switch n.Type {
			case ast.NodeParagraph, ast.NodeHeading, ast.NodeBlockquote, ast.NodeSemanticContainer:
			default:
				continue
			}
			a := ast.ParseBlockAttrs(n)
			if a.IncludeInToc {
				level, ok := tocLevelByRole[a.Role]
				if !ok {
					level = a.TocLevel
				}
				if len(items) == 0 {
					headed = ok
				}
				title := ""
				if a.TocTitle != nil {
					title = *a.TocTitle
				}
				if strings.TrimSpace(title) == "" {
					title = texgen.PlainText(firstTextContent(n))
				}
				href := sectionHref
				if a.AnchorID != nil && *a.AnchorID != "" {
					href += "#" + *a.AnchorID
				}
				items = append(items, navNode{depth: level, entry: epub.NavEntry{Title: title, Href: href}})
			}
			if n.Type == ast.NodeBlockquote || n.Type == ast.NodeSemanticContainer {
				walk(n.Content)
			}
		}
	}
	walk(blocks)
	// The leading heading stands for the node only if nothing after it is shallower: a node
	// opening with a subsection and later holding a chapter keeps its own entry (LW-249).
	for _, it := range items[min(1, len(items)):] {
		if it.depth < items[0].depth {
			headed = false
		}
	}
	return nestByDepth(items), headed
}

// firstTextContent is the inline content of n when it is a paragraph or heading, else of its
// first paragraph or heading descendant.
func firstTextContent(n ast.Node) []ast.Node {
	if n.Type == ast.NodeParagraph || n.Type == ast.NodeHeading {
		return n.Content
	}
	for _, c := range n.Content {
		if got := firstTextContent(c); got != nil {
			return got
		}
	}
	return nil
}
