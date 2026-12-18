package workspace

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// ValidationError is one structural problem in a manifest. Path locates the
// offending value with JSON field names and indexes, for example
// "tree[0].children[2].id" or "exportProfiles[2].pageGeometry.marginInnerMm".
type ValidationError struct {
	Path    string
	Message string

	// cause is the sentinel or error this problem wraps, if any (for example
	// ErrInvalidPageGeometry); it is exposed through Unwrap.
	cause error
}

// Error returns "<path>: <message>".
func (e ValidationError) Error() string {
	return e.Path + ": " + e.Message
}

// Unwrap returns the underlying error, or nil.
func (e ValidationError) Unwrap() error {
	return e.cause
}

// ValidationErrors is the full, ordered list of problems found by
// ValidateManifest. It is never returned empty.
type ValidationErrors []ValidationError

// Error lists every problem, separated by "; ".
func (es ValidationErrors) Error() string {
	if len(es) == 1 {
		return es[0].Error()
	}
	parts := make([]string, len(es))
	for i, e := range es {
		parts[i] = e.Error()
	}
	return strconv.Itoa(len(es)) + " validation errors: " + strings.Join(parts, "; ")
}

// Unwrap exposes each ValidationError, so errors.Is and errors.As reach the
// causes they wrap (for example ErrInvalidPageGeometry).
func (es ValidationErrors) Unwrap() []error {
	out := make([]error, len(es))
	for i, e := range es {
		out[i] = e
	}
	return out
}

// ValidateManifest checks that m is structurally valid. It is pure (it never
// touches the disk, so it does not check that node files exist) and
// exhaustive: it returns every problem as ValidationErrors, in document order,
// or nil when there is none.
//
// Rules: schemaVersion is SchemaVersion; projectId and every node,
// composition and export profile id is a valid ULID, and these ids are unique
// across the whole manifest; at least one node has hasContent; node slugs are
// non-empty and unique project-wide (D-12), and so are profile slugs among
// profiles; composition mode is merged or split_per_node (D-01) and strategy
// is all or explicit; explicit nodeIds exist in the tree; every profile's
// compositionId exists; targetFormat is pdf, epub or tex-bundle;
// preambleSource is a known PreambleSourceKind; custom_file requires
// customPreamblePath; and the pageGeometry of every profile that goes through
// TeX (ExportProfile.UsesTeX) passes PageGeometry.Validate.
func ValidateManifest(m ProjectManifest) error {
	v := &validator{
		ids:       map[string]string{},
		nodeIDs:   map[string]bool{},
		parentOf:  map[string]string{},
		nodeSlugs: map[string]string{},
	}
	v.check(m)
	if len(v.errs) == 0 {
		return nil
	}
	return v.errs
}

type validator struct {
	errs ValidationErrors
	// ids maps every id seen so far (project, nodes, compositions, profiles)
	// to the path where it first appeared.
	ids map[string]string
	// nodeIDs is the set of valid node ids, for explicit selections.
	nodeIDs map[string]bool
	// parentOf maps each valid node id to its parent's id ("" for a root),
	// as first seen, for the explicit-selection overlap check.
	parentOf map[string]string
	// nodeSlugs maps each node slug to the path where it first appeared.
	nodeSlugs  map[string]string
	hasContent bool
}

func (v *validator) add(path, format string, args ...any) {
	v.errs = append(v.errs, ValidationError{Path: path, Message: fmt.Sprintf(format, args...)})
}

func (v *validator) check(m ProjectManifest) {
	if m.SchemaVersion != SchemaVersion {
		v.add("schemaVersion", "must be %q, got %q", SchemaVersion, m.SchemaVersion)
	}
	v.checkID("projectId", m.ProjectID)

	for i, n := range m.Tree {
		v.checkNode(fmt.Sprintf("tree[%d]", i), "", n)
	}
	if !v.hasContent {
		v.add("tree", "must contain at least one node with hasContent=true")
	}

	compositionIDs := map[string]bool{}
	for i, c := range m.Compositions {
		path := fmt.Sprintf("compositions[%d]", i)
		v.checkComposition(path, c)
		compositionIDs[c.ID] = true
	}

	profileSlugs := map[string]string{}
	for i, p := range m.ExportProfiles {
		path := fmt.Sprintf("exportProfiles[%d]", i)
		v.checkProfile(path, p, compositionIDs)
		v.checkSlug(path+".slug", p.Slug, profileSlugs, "export profile")
	}
}

// checkID reports an invalid or duplicate id and records it.
func (v *validator) checkID(path, id string) {
	if !ids.IsValid(id) {
		v.add(path, "must be a valid ULID (26 uppercase Crockford base32 characters), got %q", id)
		return
	}
	if first, dup := v.ids[id]; dup {
		v.add(path, "duplicate id %q, already used at %s", id, first)
		return
	}
	v.ids[id] = path
}

// checkSlug reports an empty slug or one already used in the same namespace.
func (v *validator) checkSlug(path, slug string, seen map[string]string, kind string) {
	if slug == "" {
		v.add(path, "must not be empty")
		return
	}
	if first, dup := seen[slug]; dup {
		v.add(path, "duplicate %s slug %q, already used at %s", kind, slug, first)
		return
	}
	seen[slug] = path
}

func (v *validator) checkNode(path, parent string, n NodeItem) {
	v.checkID(path+".id", n.ID)
	if ids.IsValid(n.ID) {
		v.nodeIDs[n.ID] = true
		if _, seen := v.parentOf[n.ID]; !seen {
			v.parentOf[n.ID] = parent
		}
	}
	v.checkSlug(path+".slug", n.Slug, v.nodeSlugs, "node")
	if n.HasContent {
		v.hasContent = true
	}
	for i, c := range n.Children {
		v.checkNode(fmt.Sprintf("%s.children[%d]", path, i), n.ID, c)
	}
}

func (v *validator) checkComposition(path string, c BuildComposition) {
	v.checkID(path+".id", c.ID)
	switch c.Mode {
	case ModeMerged, ModeSplitPerNode:
	default:
		v.add(path+".mode", "must be %q or %q, got %q", ModeMerged, ModeSplitPerNode, c.Mode)
	}
	switch c.Selection.Strategy {
	case StrategyAll:
	case StrategyExplicit:
		// A node listed twice, or inside another listed node's subtree, would be
		// exported twice (in split_per_node, to colliding paths): LW-128.
		listed := make(map[string]int, len(c.Selection.NodeIDs))
		for i, id := range c.Selection.NodeIDs {
			if _, dup := listed[id]; !dup {
				listed[id] = i
			}
		}
		for i, id := range c.Selection.NodeIDs {
			at := fmt.Sprintf("%s.selection.nodeIds[%d]", path, i)
			if !v.nodeIDs[id] {
				v.add(at, "node %q does not exist in the tree", id)
				continue
			}
			if first := listed[id]; first != i {
				v.add(at, "composition %q lists node %q twice (first at nodeIds[%d])", c.ID, id, first)
				continue
			}
			for anc, steps := v.parentOf[id], 0; anc != "" && steps <= len(v.parentOf); anc, steps = v.parentOf[anc], steps+1 {
				if j, ok := listed[anc]; ok {
					v.add(at, "composition %q lists node %q, which is inside node %q (nodeIds[%d]) and already selected with it", c.ID, id, anc, j)
					break
				}
			}
		}
	default:
		v.add(path+".selection.strategy", "must be %q or %q, got %q", StrategyAll, StrategyExplicit, c.Selection.Strategy)
	}
}

func (v *validator) checkProfile(path string, p ExportProfile, compositionIDs map[string]bool) {
	v.checkID(path+".id", p.ID)
	if !compositionIDs[p.CompositionID] {
		v.add(path+".compositionId", "composition %q does not exist", p.CompositionID)
	}
	switch p.TargetFormat {
	case FormatPDF, FormatEPUB, FormatTexBundle:
	default:
		v.add(path+".targetFormat", "must be %q, %q or %q, got %q", FormatPDF, FormatEPUB, FormatTexBundle, p.TargetFormat)
	}
	switch p.PreambleSource {
	case PreambleSourceSolver, PreambleSourcePluginPreset:
	case PreambleSourceCustomFile:
		if p.CustomPreamblePath == "" {
			v.add(path+".customPreamblePath", "must not be empty when preambleSource is %q", PreambleSourceCustomFile)
		}
	default:
		v.add(path+".preambleSource", "must be %q, %q or %q, got %q",
			PreambleSourceSolver, PreambleSourceCustomFile, PreambleSourcePluginPreset, p.PreambleSource)
	}
	if p.UsesTeX() {
		if err := p.PageGeometry.Validate(); err != nil {
			v.errs = append(v.errs, ValidationError{
				Path:    path + ".pageGeometry" + geometryFieldSuffix(err),
				Message: err.Error(),
				cause:   err,
			})
		}
	}
}

// geometryFields are the PageGeometry JSON names that Validate can name in
// its error message.
var geometryFields = []string{
	"trimWidthMm", "trimHeightMm", "bleedMm",
	"marginTopMm", "marginBottomMm", "marginInnerMm", "marginOuterMm",
}

// geometryFieldSuffix returns ".<field>" for the first PageGeometry field
// named in a Validate error (for a sum such as "marginInnerMm+marginOuterMm",
// the first operand), or "" when it names none.
func geometryFieldSuffix(err error) string {
	msg := strings.TrimPrefix(err.Error(), ErrInvalidPageGeometry.Error()+": ")
	end := strings.IndexAny(msg, " +")
	if end < 0 {
		end = len(msg)
	}
	name := msg[:end]
	for _, f := range geometryFields {
		if f == name {
			return "." + f
		}
	}
	return ""
}
