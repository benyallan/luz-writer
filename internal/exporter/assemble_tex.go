package exporter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/compiler/texgen"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/preflight"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// GeneratedPreambleFile is the preamble file name of a solver or plugin_preset profile
// (references/04 §PIPELINE pdf step 2).
const GeneratedPreambleFile = "preamble.generated.tex"

// mergedTexFile is the body file of a merged composition.
const mergedTexFile = "main.tex"

// defaultDocumentClass is the class of a custom_file profile whose class/global
// category renders no \documentclass (core.document_class switched off). It matches the
// DefaultValue of core.document_class.
const defaultDocumentClass = "book"

// maxBaseHeadingOffset mirrors texgen's limit on EmitOptions.BaseHeadingOffset.
const maxBaseHeadingOffset = 5

// ErrUnknownTexFeature is returned by AssembleTex when texgen records a feature that has
// no solver option in featureOptions: the generated preamble would miss its package.
var ErrUnknownTexFeature = errors.New("exporter: texgen feature has no preamble option")

// ErrInvalidAssembly is wrapped when the units cannot be written as .tex files: a split
// unit without a usable slug, two units with the same file name, or a custom preamble
// whose base name cannot be \input or collides with a unit file.
var ErrInvalidAssembly = errors.New("exporter: invalid tex assembly")

// featureOptions maps each feature name texgen records (EmitDocument's FeatureSet) to the
// hidden core preamble option its macros need. The solver's AST detector covers most of
// them already; annotation layers (endnotes, marginnote) depend on the export profile and
// are only known from texgen. luz_macros is listed ahead of LW-145, which adds that
// feature to texgen.
var featureOptions = map[string]string{
	texgen.FeatureXcolor:     solver.CoreXcolor,
	texgen.FeatureUlem:       solver.CoreUlem,
	texgen.FeatureHyperref:   solver.CoreHyperref,
	texgen.FeatureGraphicx:   solver.CoreGraphicx,
	texgen.FeatureBooktabs:   solver.CoreBooktabs,
	texgen.FeatureTabularx:   solver.CoreTabularx,
	texgen.FeatureEndnotes:   solver.CoreEndnotes,
	texgen.FeatureMarginnote: solver.CoreMarginnotes,
	"luz_macros":             solver.CoreLuzMacros,
}

// inputFileName is the set of preamble base names AssembleTex accepts in \input{…}:
// nothing TeX treats specially, no spaces.
var inputFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// DocLoader loads the AST document of a content node. *workspace.DocStore satisfies it.
type DocLoader interface {
	Load(nodeID string) (ast.NodeDocument, error)
}

// TexUnit is one body file of an assembly. NodeSlug is "" for a merged composition.
type TexUnit struct {
	FileName string
	NodeSlug string
	Content  []byte
}

// TexAssembly is the .tex output of one profile: the preamble file every unit \inputs,
// the unit bodies, and the project-relative asset paths (bookImage assetPath, sorted,
// unique) to pass to BuildWorkspace.LinkAssets. Inputs are the other project files a custom
// preamble reads (preflight.CollectTexInputs); see extraInputs. Warnings are the issues of the
// preamble solver, which the export does not stop for.
type TexAssembly struct {
	Preamble     []byte
	PreambleFile string
	Units        []TexUnit
	Assets       []string
	Inputs       []preflight.TexInput
	Warnings     []preflight.PreFlightDiagnostic
}

// generated returns a as the preflight runner checks it: the preamble, with the warnings of the
// solver, and the unit bodies.
func (a *TexAssembly) generated() (preamble preflight.GeneratedFile, bodies []preflight.GeneratedFile) {
	bodies = make([]preflight.GeneratedFile, len(a.Units))
	for i, u := range a.Units {
		bodies[i] = preflight.GeneratedFile{Name: u.FileName, Content: string(u.Content)}
	}
	return preflight.GeneratedFile{Name: a.PreambleFile, Content: string(a.Preamble), Diagnostics: a.Warnings}, bodies
}

// extraInputs returns the inputs of a that are not among assets, which are placed on their own.
func (a *TexAssembly) extraInputs(assets []string) []preflight.TexInput {
	var out []preflight.TexInput
	for _, in := range a.Inputs {
		if !slices.Contains(assets, in.Path) {
			out = append(out, in)
		}
	}
	return out
}

// AssembleTex produces the .tex files of profile p for the resolved composition units
// (references/04 §PIPELINE pdf steps 2–3).
//
// Bodies: each unit becomes main.tex (merged, RootSlug "") or main-<RootSlug>.tex
// (split_per_node), holding, for custom_file only, the class lines (below), then
// \input{<PreambleFile>}, \begin{document}, the EmitDocument
// body of each node in order (annotation layers from p.AnnotationLayers), \theendnotes
// when any of its nodes records the endnotes feature, and \end{document}. Each node's
// headings move down so its top heading (texgen.TopHeadingLevel) sits one level below its
// parent's: the parent is the closest earlier node of the unit with a smaller depth, and its
// level is its own top heading after its shift, or, for a node without headings, its
// parent's (0 above the unit's roots). A child chapter under a chapter becomes a section, a
// section under a chapter stays a section, and the chapters under a heading-less part node
// stay chapters. Shifts are capped at 5 (LW-248).
//
// Preamble:
//   - solver and plugin_preset: s.SolveWithPageGeometry in Batch mode, with
//     p.EngineID, p.PreambleValues, p.PageGeometry, book.Language, and forced on the options of
//     solver.DetectFeatures over every document plus the options of every texgen feature
//     recorded (featureOptions). PreambleFile is preamble.generated.tex. A solver error,
//     including one wrapping solver.ErrPreambleConflict, is returned wrapped.
//   - custom_file: the bytes of p.CustomPreamblePath, read through projectRoot (so ".."
//     segments, absolute paths and symlinks leading outside the project are refused,
//     wrapping fsutil.ErrPathTraversal for the lexical cases), copied verbatim.
//     PreambleFile is the file's base name. Per D-37 the export emits the class itself:
//     each unit starts with s.SolveClassBand(p.EngineID, p.PreambleValues), the solver's
//     class/global category alone (no AST-detected options, no page geometry), ahead of
//     the \input of the author preamble (which PF-DOC-006 keeps free of \documentclass).
//     When that renders no \documentclass, \documentclass{book} is put first; more than
//     one wraps ErrInvalidAssembly. A solver error is returned wrapped. The project files the
//     preamble reads are returned in Inputs (LW-158).
//
// Each node document is loaded once, even when split units share it. ctx is checked
// before each node. The output is deterministic for the same inputs.
func AssembleTex(ctx context.Context, p workspace.ExportProfile, projectRoot *os.Root, units []wsvc.ResolvedUnit, docs DocLoader, s *solver.Solver, book BookInfo) (TexAssembly, error) {
	var out TexAssembly

	files, err := unitFileNames(units)
	if err != nil {
		return out, err
	}

	cache := map[string]ast.NodeDocument{}
	var all []ast.Document
	features := texgen.FeatureSet{}
	assets := map[string]bool{}
	bodies := make([][]string, len(units))
	endnotes := make([]bool, len(units))

	for ui, u := range units {
		var levels headingLevels
		for ni, n := range u.Nodes {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			doc, ok := cache[n.ID]
			if !ok {
				if doc, err = docs.Load(n.ID); err != nil {
					return out, fmt.Errorf("exporter: assemble tex: load node %s: %w", n.ID, err)
				}
				cache[n.ID] = doc
				all = append(all, doc)
				collectAssets(&doc.Doc, assets)
			}
			depth := 0
			if ni < len(u.Depths) {
				depth = u.Depths[ni]
			}
			offset := levels.place(depth, doc)
			body, fs, err := texgen.EmitDocument(doc, texgen.EmitOptions{
				AnnotationModes:   p.AnnotationLayers,
				BaseHeadingOffset: offset,
			})
			if err != nil {
				return out, fmt.Errorf("exporter: assemble tex: node %s: %w", n.ID, err)
			}
			for f, on := range fs {
				if !on {
					continue
				}
				features[f] = true
				if f == texgen.FeatureEndnotes {
					endnotes[ui] = true
				}
			}
			if body != "" {
				bodies[ui] = append(bodies[ui], body)
			}
		}
	}

	var classTex string
	switch p.PreambleSource {
	case workspace.PreambleSourceSolver, workspace.PreambleSourcePluginPreset:
		out.Preamble, out.Warnings, err = solvePreamble(p, s, all, features, book.Language)
		out.PreambleFile = GeneratedPreambleFile
	case workspace.PreambleSourceCustomFile:
		out.Preamble, out.PreambleFile, err = readCustomPreamble(projectRoot, p.CustomPreamblePath)
		if err == nil {
			// Files that cannot be read are errors of the preflight that asked for this assembly.
			out.Inputs, _ = preflight.CollectTexInputs(projectRoot.Name(), string(out.Preamble))
			classTex, out.Warnings, err = classPreamble(p, s)
		}
	default:
		err = fmt.Errorf("%w: preambleSource: unknown %q", ErrInvalidProfile, p.PreambleSource)
	}
	if err != nil {
		return TexAssembly{}, err
	}
	if slices.Contains(files, out.PreambleFile) {
		return TexAssembly{}, fmt.Errorf("%w: preamble file %q has the name of a unit file", ErrInvalidAssembly, out.PreambleFile)
	}

	out.Units = make([]TexUnit, len(units))
	for i, u := range units {
		out.Units[i] = TexUnit{
			FileName: files[i],
			NodeSlug: u.RootSlug,
			Content:  unitContent(classTex, out.PreambleFile, titleBlock(unitBookTitle(book.Title, u), book.Authors), bodies[i], endnotes[i]),
		}
	}
	out.Assets = make([]string, 0, len(assets))
	for a := range assets {
		out.Assets = append(out.Assets, a)
	}
	slices.Sort(out.Assets)
	return out, nil
}

// unitFileNames returns the body file name of each unit, checking split slugs and
// uniqueness.
func unitFileNames(units []wsvc.ResolvedUnit) ([]string, error) {
	files := make([]string, len(units))
	seen := map[string]bool{}
	for i, u := range units {
		name := mergedTexFile
		if u.RootNodeID != "" || u.RootSlug != "" {
			if !inputFileName.MatchString(u.RootSlug) {
				return nil, fmt.Errorf("%w: unit %d (node %s): slug %q cannot name a .tex file", ErrInvalidAssembly, i, u.RootNodeID, u.RootSlug)
			}
			name = "main-" + u.RootSlug + ".tex"
		}
		if seen[name] {
			return nil, fmt.Errorf("%w: two units would both be written to %q", ErrInvalidAssembly, name)
		}
		seen[name] = true
		files[i] = name
	}
	return files, nil
}

// endnotesAsChapter gives the endnotes package's "Notes" heading the chapter level in classes
// that have chapters, so the notes are not a section of the last chapter (LW-248), and sets
// both running heads to the uppercased \notesname as endnotes.sty's own heading does (LW-252). It is a
// no-op without \chapter or without the endnotes package, and is written only under a
// generated preamble: an author preamble keeps its own \enoteheading.
const endnotesAsChapter = "\\ifdefined\\chapter\\ifdefined\\enoteheading\\renewcommand{\\enoteheading}{\\chapter*{\\notesname}\\markboth{\\MakeUppercase{\\notesname}}{\\MakeUppercase{\\notesname}}}\\fi\\fi\n"

// BookInfo is the project data an export typesets: the title and the authors' names, in
// manifest order, for the title page (D-42), and the default language (BCP 47), which sets
// the default babel language of a generated preamble (D-43).
type BookInfo struct {
	Title    string
	Authors  []string
	Language string
}

// BookInfoOf returns the BookInfo of manifest m.
func BookInfoOf(m workspace.ProjectManifest) BookInfo {
	b := BookInfo{Title: m.Title, Language: m.DefaultLanguage}
	for _, a := range m.Authors {
		if name := strings.TrimSpace(a.Name); name != "" {
			b.Authors = append(b.Authors, name)
		}
	}
	return b
}

// unitBookTitle is the title of one output of a composition, shared by the PDF title page
// and the EPUB metadata: the trimmed project title, followed by ": <root node title>" for a
// split unit whose first node has a title, and "Untitled" when that is empty.
func unitBookTitle(projectTitle string, u wsvc.ResolvedUnit) string {
	title := strings.TrimSpace(projectTitle)
	if u.RootNodeID != "" && len(u.Nodes) > 0 {
		if node := strings.TrimSpace(u.Nodes[0].Title); node != "" {
			if title != "" {
				title += ": "
			}
			title += node
		}
	}
	if title == "" {
		title = "Untitled"
	}
	return title
}

// titleBlock is the start of a unit body under a generated preamble (D-42): \title, \author
// (names joined by \and) and an empty \date, then \luzmaketitle when core.titlepage defined
// it. With the option off the three declarations print nothing.
func titleBlock(title string, authors []string) string {
	esc := make([]string, len(authors))
	for i, a := range authors {
		esc[i] = texgen.EscapeTeX(a)
	}
	return "\\title{" + texgen.EscapeTeX(title) + "}\n" +
		"\\author{" + strings.Join(esc, " \\and ") + "}\n" +
		"\\date{}\n" +
		"\\ifdefined\\luzmaketitle\\luzmaketitle\\fi\n"
}

// unitContent writes one unit body file. classTex is "" except for custom_file, whose author
// preamble decides itself about a title page, so title is written only when classTex is "".
func unitContent(classTex, preambleFile, title string, bodies []string, endnotes bool) []byte {
	var b strings.Builder
	b.WriteString(classTex)
	b.WriteString(`\input{` + preambleFile + "}\n")
	b.WriteString("\\begin{document}\n")
	if classTex == "" && title != "" {
		b.WriteString(title)
		if len(bodies) > 0 {
			b.WriteString("\n")
		}
	}
	for i, body := range bodies {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(body)
	}
	if endnotes {
		if len(bodies) > 0 {
			b.WriteString("\n")
		}
		if classTex == "" {
			b.WriteString(endnotesAsChapter)
		}
		b.WriteString("\\theendnotes\n")
	}
	b.WriteString("\\end{document}\n")
	return []byte(b.String())
}

// headingLevels tracks, along the unit's node order, the effective heading level of the
// nodes that can still be parents of the next one.
type headingLevels []struct{ depth, level int }

// place returns the BaseHeadingOffset of a node at depth with document doc, and records the
// node's effective heading level for its descendants.
func (h *headingLevels) place(depth int, doc ast.NodeDocument) int {
	for len(*h) > 0 && (*h)[len(*h)-1].depth >= depth {
		*h = (*h)[:len(*h)-1]
	}
	parent := 0
	if len(*h) > 0 {
		parent = (*h)[len(*h)-1].level
	}
	offset, level := 0, parent
	if top, ok := texgen.TopHeadingLevel(doc); ok {
		offset = min(max(parent+1-top, 0), maxBaseHeadingOffset)
		level = min(top+offset, 6)
	}
	*h = append(*h, struct{ depth, level int }{depth, level})
	return offset
}

// solvePreamble renders the generated preamble of a solver or plugin_preset profile. language
// is the project's defaultLanguage (D-43). The issues of the solver are returned as warnings.
func solvePreamble(p workspace.ExportProfile, s *solver.Solver, docs []ast.Document, features texgen.FeatureSet, language string) ([]byte, []preflight.PreFlightDiagnostic, error) {
	if s == nil {
		return nil, nil, errors.New("exporter: assemble tex: nil solver for a solver preamble")
	}
	forced := solver.DetectFeatures(docs)
	names := make([]string, 0, len(features))
	for f := range features {
		names = append(names, f)
	}
	slices.Sort(names)
	for _, f := range names {
		id, ok := featureOptions[f]
		if !ok {
			return nil, nil, fmt.Errorf("%w: %q", ErrUnknownTexFeature, f)
		}
		forced[id] = true
	}
	res, err := s.SolveWithPageGeometry(solver.SolveInput{
		EngineID:   p.EngineID,
		UserValues: p.PreambleValues,
		Forced:     forced,
		Mode:       solver.Batch,
		Language:   language,
	}, p.PageGeometry)
	if err != nil {
		return nil, nil, fmt.Errorf("exporter: assemble tex: preamble of profile %s: %w", p.ID, err)
	}
	return []byte(res.PreambleTex), solverWarnings(p, res.Issues), nil
}

// solverWarnings returns the issues of a solve that succeeded as warnings of the export of p
// (LW-308). An issue of error severity is a warning too: the preamble was rendered without the
// part it is about.
func solverWarnings(p workspace.ExportProfile, issues []solver.ValidationIssue) []preflight.PreFlightDiagnostic {
	var out []preflight.PreFlightDiagnostic
	for _, i := range issues {
		out = append(out, preflight.PreFlightDiagnostic{
			RuleCode:   preflight.PreambleCode,
			Severity:   preflight.SeverityWarning,
			FilePath:   preflight.ManifestFile,
			Message:    fmt.Sprintf("preamble of profile %q: %s", p.Name, i.Message),
			Suggestion: "open the profile and check its preamble options",
		})
	}
	return out
}

// classPreamble renders the class lines of a custom_file profile (D-37): the solver's
// class/global category from p.PreambleValues, with \documentclass{book} first when it
// renders no \documentclass. The issues of the solver are returned as warnings.
func classPreamble(p workspace.ExportProfile, s *solver.Solver) (string, []preflight.PreFlightDiagnostic, error) {
	if s == nil {
		return "", nil, errors.New("exporter: assemble tex: nil solver for the class of a custom_file preamble")
	}
	res, err := s.SolveClassBand(p.EngineID, p.PreambleValues)
	if err != nil {
		return "", nil, fmt.Errorf("exporter: assemble tex: class of profile %s: %w", p.ID, err)
	}
	warnings := solverWarnings(p, res.Issues)
	switch n := strings.Count(res.PreambleTex, `\documentclass`); n {
	case 0:
		return `\documentclass{` + defaultDocumentClass + "}\n" + res.PreambleTex, warnings, nil
	case 1:
		return res.PreambleTex, warnings, nil
	default:
		return "", nil, fmt.Errorf("%w: the class/global category of profile %s renders %d \\documentclass lines", ErrInvalidAssembly, p.ID, n)
	}
}

// readCustomPreamble reads the author preamble rel (project-relative, slash separated)
// through root and returns its bytes and base name.
func readCustomPreamble(root *os.Root, rel string) ([]byte, string, error) {
	fail := func(err error) ([]byte, string, error) {
		return nil, "", fmt.Errorf("exporter: assemble tex: custom preamble %q: %w", rel, err)
	}
	if root == nil {
		return fail(errors.New("nil project root"))
	}
	if rel == "" || strings.ContainsAny(rel, "\\\x00") || !filepath.IsLocal(filepath.FromSlash(rel)) ||
		slices.Contains(strings.Split(rel, "/"), "..") {
		return fail(fmt.Errorf("not a relative path inside the project: %w", fsutil.ErrPathTraversal))
	}
	base := path.Base(rel)
	if !inputFileName.MatchString(base) {
		return fail(fmt.Errorf("%w: base name %q cannot be \\input", ErrInvalidAssembly, base))
	}
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return fail(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	if !info.Mode().IsRegular() {
		return fail(fmt.Errorf("not a regular file (mode %s)", info.Mode().Type()))
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return fail(err)
	}
	return data, base, nil
}

// collectAssets records the assetPath of every bookImage below n.
func collectAssets(n *ast.Node, out map[string]bool) {
	if n.Type == ast.NodeBookImage {
		if p, ok := n.Attrs["assetPath"].(string); ok && p != "" {
			out[p] = true
		}
	}
	for i := range n.Content {
		collectAssets(&n.Content[i], out)
	}
}
