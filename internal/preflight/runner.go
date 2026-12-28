package preflight

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/workspace"
)

// RunnerCode is the code of the findings the runner reports itself, about
// the composition rather than about a rule's input: today only a unit with
// no content node.
const RunnerCode = "PF-RUN-000"

// PreambleCode is the code of what the preamble solver has to say about a
// profile whose export goes on: an option it switched off, a value it ignored
// (LW-308). The exporter reports it with the generated preamble.
const PreambleCode = "PF-PRE-009"

// ManifestFile is the project-relative path runner findings about the
// composition are reported against.
const ManifestFile = "project.luz.json"

// Suggestions of the runner's own findings.
const (
	runEmptySuggestion    = "add a content node to the composition, or remove the empty root from its selection"
	runPreambleSuggestion = "set customPreamblePath to a .tex file inside the project, e.g. preambles/custom.tex"
)

// ErrInvalidProfile is returned by Runner.Run for a profile whose
// preambleSource is not one of solver, custom_file or plugin_preset.
// ValidateManifest rejects such a profile, so it is a caller error.
var ErrInvalidProfile = errors.New("preflight: invalid export profile")

// Report is the preflight result of one export profile.
// Blocked is true when any diagnostic has error severity (BLOCK_POLICY): the
// export of that profile stops before TeX runs. Diagnostics is sorted with
// SortDiagnostics and is never nil, so it serialises as [].
type Report struct {
	ProfileID   string                `json:"profileId"`
	Diagnostics []PreFlightDiagnostic `json:"diagnostics"`
	Blocked     bool                  `json:"blocked"`
}

// Reader is the read-only view of the open project the runner needs.
// *workspace.Service satisfies it.
type Reader interface {
	// Active returns a copy of the open project's manifest.
	Active() (*domain.ProjectManifest, error)
	// Root returns the open project's directory.
	Root() (string, error)
	// Docs returns the open project's document store, or nil when no
	// project is open.
	Docs() *workspace.DocStore
}

// CompositionResolver turns a composition of m into the units to compile.
// workspace.ResolveComposition is the default.
type CompositionResolver func(m domain.ProjectManifest, compositionID string) ([]workspace.ResolvedUnit, error)

// GeneratedFile is one TeX file the exporter would write for a profile:
// its file name in the build directory and its content. Diagnostics are the
// findings of the step that made it; the runner adds them to its report.
type GeneratedFile struct {
	Name        string
	Content     string
	Diagnostics []PreFlightDiagnostic
}

// TexAssembler returns the TeX the exporter writes for profile p and the
// given units: the preamble file and one body file per unit. The pdf
// pipeline (LW-052) wires it to exporter.AssembleTex; preflight cannot
// import the exporter, which imports preflight. Units passed are never
// empty (see Runner.Run).
type TexAssembler func(ctx context.Context, p domain.ExportProfile, units []workspace.ResolvedUnit) (preamble GeneratedFile, bodies []GeneratedFile, err error)

// Option configures a Runner.
type Option func(*Runner)

// WithTexAssembler makes the runner check the generated TeX with the
// generated-TeX rules (PF-ENG-001, PF-ORD-002 and PF-SYN-003), so that
// solver, texgen and plugin preset output is checked against the profile's
// engine, its package order and its syntax, not only user-written TeX. Without it the generated TeX is not checked.
func WithTexAssembler(a TexAssembler) Option {
	return func(r *Runner) { r.assemble = a }
}

// ruleSet groups the rules by the input they are run on.
type ruleSet struct {
	// source rules read only TeX: they run on a custom_file preamble.
	source []Rule
	// assets (PF-AST-004) runs once on the composition's documents, plus the
	// custom preamble when there is one.
	assets Rule
	// refs (PF-REF-005) runs once per non-empty unit, scoped to that unit.
	refs Rule
	// links (PF-LNK-007) runs once on the documents of the composition.
	links Rule
	// structure (PF-STR-008) runs once on the documents of the composition.
	structure Rule
	// generated rules run on every generated TeX file. PF-DOC-006 is not
	// one of them: generated files hold \documentclass and
	// \begin{document} by design.
	generated []Rule
}

// defaultRules is the rule set of NewRunner.
func defaultRules() ruleSet {
	return ruleSet{
		source:    []Rule{EngineCompatRule{}, PackageOrderRule{}, SyntaxRule{}, DocumentBoundaryRule{}},
		assets:    AssetRule{},
		refs:      ReferenceRule{},
		links:     LinkSchemeRule{},
		structure: StructureRule{},
		generated: []Rule{EngineCompatRule{}, PackageOrderRule{}, SyntaxRule{}},
	}
}

// Runner runs the preflight rules that apply to one export profile
// (references/04 §PREFLIGHT, BLOCK_POLICY). It is safe for concurrent use
// when its Reader, resolver and assembler are.
type Runner struct {
	ws       Reader
	resolve  CompositionResolver
	assemble TexAssembler
	rules    ruleSet
}

// NewRunner returns a runner reading the open project through ws and
// resolving compositions with comp (workspace.ResolveComposition when nil).
func NewRunner(ws Reader, comp CompositionResolver, opts ...Option) *Runner {
	if comp == nil {
		comp = workspace.ResolveComposition
	}
	r := &Runner{ws: ws, resolve: comp, rules: defaultRules()}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Run checks profile against the open project and reports whether its
// export is blocked.
//
// Which rules run depends on profile.PreambleSource:
//
//   - custom_file: all six rules on the file at CustomPreamblePath
//     (PF-ENG-001, PF-ORD-002, PF-SYN-003 and PF-DOC-006 on the TeX only;
//     PF-AST-004 and PF-REF-005 on the TeX together with the composition).
//     A missing, unreadable or escaping file, or an empty path, is a
//     PF-AST-004 error diagnostic, and the TeX-only rules are skipped.
//     The TeX-only rules and PF-AST-004 also run on every project file the
//     preamble reads with \input or \include, directly or through another
//     such file (CollectTexInputs).
//   - solver and plugin_preset: only PF-AST-004 and PF-REF-005, on the
//     composition.
//
// For any source, PF-LNK-007 and PF-STR-008 run on the composition. After a PF-STR-008 error the
// generated TeX is not checked, as it may not be possible to generate it.
//
// PF-AST-004 runs once, on the documents of every unit. PF-REF-005 runs
// once per unit, with Input.Docs holding every content document of the
// project and Input.ScopeNodeIDs the unit's nodes: in split_per_node mode a
// reference to another unit is the "target excluded from this composition"
// warning and anchor uniqueness is checked per unit. A unit with no content
// node gets a RunnerCode warning and no rule runs on it.
//
// With WithTexAssembler, and a profile that goes through TeX (pdf,
// tex-bundle), the generated TeX of the non-empty units is also checked with
// PF-ENG-001, PF-ORD-002 and PF-SYN-003 (not PF-DOC-006, as generated files
// hold \documentclass and \begin{document} by design): every body file, and the generated preamble (a custom
// preamble is already checked as written). Diagnostics on generated files
// carry the file's build-directory name (main.tex, preamble.generated.tex).
// What the assembler reports about the preamble (PreambleCode) is added.
//
// Identical diagnostics (the custom preamble seen by each split unit) are
// reported once. Run returns an error, and no report, when ctx is done, no
// project is open, the composition cannot be resolved, a content document
// cannot be loaded, the assembler fails or preambleSource is unknown
// (ErrInvalidProfile).
func (r *Runner) Run(ctx context.Context, profile domain.ExportProfile) (Report, error) {
	fail := func(err error) (Report, error) {
		return Report{}, fmt.Errorf("preflight: profile %s: %w", profile.ID, err)
	}
	switch profile.PreambleSource {
	case domain.PreambleSourceSolver, domain.PreambleSourcePluginPreset, domain.PreambleSourceCustomFile:
	default:
		return fail(fmt.Errorf("%w: unknown preambleSource %q", ErrInvalidProfile, profile.PreambleSource))
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}

	m, err := r.ws.Active()
	if err != nil {
		return fail(err)
	}
	root, err := r.ws.Root()
	if err != nil {
		return fail(err)
	}
	store := r.ws.Docs()
	if store == nil {
		return fail(workspace.ErrProjectNotOpen)
	}
	units, err := r.resolve(*m, profile.CompositionID)
	if err != nil {
		return fail(err)
	}
	all, byID, err := loadContentDocs(ctx, store, m.Tree)
	if err != nil {
		return fail(err)
	}

	var out []PreFlightDiagnostic
	files := &assetResolver{rootPath: root}
	defer files.close()
	base := Input{EngineID: profile.EngineID, ProjectRoot: root, files: files}

	// Units: empty ones are reported and skipped. A split selection with no node left (every
	// selected node deleted, LW-188) resolves to no unit at all: report it as empty too.
	if len(units) == 0 {
		out = append(out, emptyUnit(profile.CompositionID, workspace.ResolvedUnit{}))
	}
	var live []workspace.ResolvedUnit
	for _, u := range units {
		if len(u.Nodes) == 0 {
			out = append(out, emptyUnit(profile.CompositionID, u))
			continue
		}
		live = append(live, u)
	}

	// Custom preamble.
	custom := profile.PreambleSource == domain.PreambleSourceCustomFile
	src := base
	customOK := false
	var inputs []TexInput // the project files the custom preamble reads
	if custom {
		src.FilePath = profile.CustomPreamblePath
		text, d := readCustomPreamble(root, profile.CustomPreamblePath)
		if d != nil {
			out = append(out, *d)
		} else {
			src.Source = text
			customOK = true
			for _, rule := range r.rules.source {
				if err := ctx.Err(); err != nil {
					return fail(err)
				}
				out = append(out, rule.Check(src)...)
			}
			// The TeX files it reads are part of it: the same rules, on each file.
			var diags []PreFlightDiagnostic
			inputs, diags = collectTexInputs(files, text)
			out = append(out, diags...)
			for _, f := range inputs {
				if !f.TeX {
					continue
				}
				in := base
				in.FilePath, in.Source, in.SearchDirs = f.Path, f.Source, f.Dirs
				for _, rule := range append(slices.Clone(r.rules.source), r.rules.assets) {
					if err := ctx.Err(); err != nil {
						return fail(err)
					}
					out = append(out, rule.Check(in)...)
				}
			}
		}
	}

	// PF-AST-004 on the composition's documents (and the custom preamble).
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	in := src
	in.Docs = unitDocs(live, byID)
	out = append(out, r.rules.assets.Check(in)...)
	out = append(out, r.rules.links.Check(in)...)
	in.TeX, in.CustomPreamble = profile.UsesTeX(), custom
	structure := r.rules.structure.Check(in)
	out = append(out, structure...)
	// The assembler fails on a structure the emitter refuses (D-32), and that would lose the
	// report that says where it is.
	refused := slices.ContainsFunc(structure, func(d PreFlightDiagnostic) bool { return d.Severity == SeverityError })

	// PF-REF-005 once per unit.
	for _, u := range live {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		in := src
		in.Docs = all
		in.ScopeNodeIDs = nodeIDs(u)
		out = append(out, r.rules.refs.Check(in)...)
	}

	// Generated TeX.
	if !refused && r.assemble != nil && profile.UsesTeX() && len(live) > 0 && (!custom || customOK) {
		pre, bodies, err := r.assemble(ctx, profile, live)
		if err != nil {
			return fail(fmt.Errorf("assemble tex: %w", err))
		}
		out = append(out, pre.Diagnostics...)
		if custom {
			names := []string{pre.Name}
			for _, b := range bodies {
				names = append(names, b.Name)
			}
			out = append(out, inputClashes(inputs, names)...)
		}
		files := bodies
		if !custom {
			files = append([]GeneratedFile{pre}, bodies...)
		}
		for _, f := range files {
			for _, rule := range r.rules.generated {
				if err := ctx.Err(); err != nil {
					return fail(err)
				}
				in := base
				in.FilePath = f.Name
				in.Source = f.Content
				out = append(out, rule.Check(in)...)
			}
		}
	}

	out = dedupe(out)
	SortDiagnostics(out)
	rep := Report{ProfileID: profile.ID, Diagnostics: out}
	for _, d := range out {
		if d.Severity == SeverityError {
			rep.Blocked = true
			break
		}
	}
	return rep, nil
}

// loadContentDocs loads the document of every content node of tree, in DFS
// pre-order, and indexes them by node id.
func loadContentDocs(ctx context.Context, store *workspace.DocStore, tree []domain.NodeItem) ([]ast.Document, map[string]ast.Document, error) {
	var docs []ast.Document
	byID := map[string]ast.Document{}
	var walk func([]domain.NodeItem) error
	walk = func(nodes []domain.NodeItem) error {
		for _, n := range nodes {
			if n.HasContent {
				if _, seen := byID[n.ID]; !seen {
					if err := ctx.Err(); err != nil {
						return err
					}
					doc, err := store.Load(n.ID)
					if err != nil {
						return fmt.Errorf("load node %s: %w", n.ID, err)
					}
					byID[n.ID] = doc
					docs = append(docs, doc)
				}
			}
			if err := walk(n.Children); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(tree); err != nil {
		return nil, nil, err
	}
	return docs, byID, nil
}

// unitDocs returns the documents of the units' nodes, each once, in unit
// order.
func unitDocs(units []workspace.ResolvedUnit, byID map[string]ast.Document) []ast.Document {
	var out []ast.Document
	seen := map[string]bool{}
	for _, u := range units {
		for _, n := range u.Nodes {
			if seen[n.ID] {
				continue
			}
			seen[n.ID] = true
			if doc, ok := byID[n.ID]; ok {
				out = append(out, doc)
			}
		}
	}
	return out
}

// nodeIDs returns the ids of u's nodes; it is never nil, so an Input built
// from it is scoped (nil would mean every document).
func nodeIDs(u workspace.ResolvedUnit) []string {
	ids := make([]string, 0, len(u.Nodes))
	for _, n := range u.Nodes {
		ids = append(ids, n.ID)
	}
	return ids
}

// emptyUnit is the warning for a unit with no content node.
func emptyUnit(compositionID string, u workspace.ResolvedUnit) PreFlightDiagnostic {
	msg := fmt.Sprintf("composition %s selects no content node; there is nothing to export", compositionID)
	if u.RootNodeID != "" {
		msg = fmt.Sprintf("composition %s: unit %q (node %s) has no content node and is skipped",
			compositionID, u.RootSlug, u.RootNodeID)
	}
	return PreFlightDiagnostic{
		RuleCode:   RunnerCode,
		Severity:   SeverityWarning,
		FilePath:   ManifestFile,
		Message:    msg,
		Suggestion: runEmptySuggestion,
	}
}

// readCustomPreamble reads the custom preamble rel (project-relative, slash
// separated) of a custom_file profile. Any failure is returned as a
// PF-AST-004 error diagnostic instead of the text.
func readCustomPreamble(projectRoot, rel string) (string, *PreFlightDiagnostic) {
	diag := func(msg, sugg string) *PreFlightDiagnostic {
		file := rel
		if file == "" {
			file = ManifestFile
		}
		return &PreFlightDiagnostic{
			RuleCode:   astRuleCode,
			Severity:   SeverityError,
			FilePath:   file,
			Message:    msg,
			Suggestion: sugg,
		}
	}
	if rel == "" {
		return "", diag("the profile uses a custom_file preamble but customPreamblePath is empty", runPreambleSuggestion)
	}
	if _, err := fsutil.SafeJoin(projectRoot, rel); err != nil {
		if ne, ok := errors.AsType[*fsutil.NameError](err); ok {
			return "", diag(fmt.Sprintf("custom preamble %q "+astNameMsg, rel, ne), astNameSuggestion)
		}
		if errors.Is(err, fsutil.ErrPathTraversal) {
			return "", diag(fmt.Sprintf("custom preamble %q is outside project", rel), astOutsideSuggestion)
		}
		return "", diag(fmt.Sprintf("custom preamble %q cannot be checked: %s", rel, fsReason(err)), astMissingSuggestion)
	}
	root, err := os.OpenRoot(projectRoot)
	if err != nil {
		return "", diag(fmt.Sprintf("custom preamble %q cannot be checked: %s", rel, fsReason(err)), astMissingSuggestion)
	}
	defer root.Close()
	name := filepath.FromSlash(rel)
	info, err := root.Stat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", diag(fmt.Sprintf("custom preamble %q not found", rel), astMissingSuggestion)
	case err != nil:
		return "", diag(fmt.Sprintf("custom preamble %q cannot be checked: %s", rel, fsReason(err)), astMissingSuggestion)
	case !info.Mode().IsRegular():
		return "", diag(fmt.Sprintf("custom preamble %q is not a regular file", rel), astMissingSuggestion)
	}
	data, err := root.ReadFile(name)
	if err != nil {
		return "", diag(fmt.Sprintf("custom preamble %q cannot be read: %s", rel, fsReason(err)), astMissingSuggestion)
	}
	return string(data), nil
}

// dedupe drops exact duplicates from d, keeping the first of each, and
// returns a non-nil slice.
func dedupe(d []PreFlightDiagnostic) []PreFlightDiagnostic {
	out := make([]PreFlightDiagnostic, 0, len(d))
	seen := map[PreFlightDiagnostic]bool{}
	for _, x := range d {
		if seen[x] {
			continue
		}
		seen[x] = true
		out = append(out, x)
	}
	return slices.Clip(out)
}
