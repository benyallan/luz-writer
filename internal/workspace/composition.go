package workspace

import (
	"errors"
	"fmt"
	"sync"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// ErrCompositionNotFound is returned by ResolveComposition when no composition
// has the requested id.
var ErrCompositionNotFound = errors.New("workspace: composition not found")

// ErrInvalidComposition is returned by ResolveComposition when the composition
// has an unknown mode or strategy, or an explicit node id that is not in the
// tree.
var ErrInvalidComposition = errors.New("workspace: invalid composition")

// errNoProject is returned by SaveCompositions when no project is open.
//
// LW-016 owns ErrProjectNotOpen (internal/workspace/errors.go); when it lands,
// SaveCompositions must return that sentinel instead.
var errNoProject = errors.New("workspace: no project open")

// Service holds the single open project.
//
// MINIMAL STUB (LW-019): LW-016 owns this type and its constructor in
// project.go. It is declared here only because SaveCompositions is a method
// on it and LW-016 is not merged yet. The field names match LW-016's
// contract; LW-016 moves the declaration into project.go and deletes it here.
type Service struct {
	mu       sync.RWMutex
	root     string
	manifest *workspace.ProjectManifest
}

// SaveCompositions replaces the compositions of the open project and writes
// project.luz.json atomically.
//
// The new manifest is checked with workspace.ValidateManifest first; when it
// is invalid the workspace.ValidationErrors are returned and neither the disk
// nor the in-memory manifest changes. The slice is copied, so the caller may
// reuse it afterwards.
func (s *Service) SaveCompositions(c []workspace.BuildComposition) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.manifest == nil {
		return errNoProject
	}

	next := *s.manifest
	next.Compositions = cloneCompositions(c)
	if err := workspace.ValidateManifest(next); err != nil {
		return err
	}

	path, err := fsutil.SafeJoin(s.root, "project.luz.json")
	if err != nil {
		return err
	}
	if err := fsutil.WriteJSONAtomic(path, next); err != nil {
		return fmt.Errorf("workspace: save compositions: %w", err)
	}
	s.manifest = &next
	return nil
}

// cloneCompositions deep-copies c. Nil NodeIDs become empty slices, so the
// in-memory manifest equals what a reload of the saved file gives.
func cloneCompositions(c []workspace.BuildComposition) []workspace.BuildComposition {
	out := make([]workspace.BuildComposition, len(c))
	for i, comp := range c {
		out[i] = comp
		out[i].Selection.NodeIDs = append([]string{}, comp.Selection.NodeIDs...)
	}
	return out
}

// ResolvedUnit is one output artifact of a composition: the content nodes to
// compile, in order.
//
// RootNodeID and RootSlug are "" for a merged composition, and name the unit's
// root node for split_per_node. Nodes holds only content nodes
// (hasContent=true), in DFS pre-order. Depths[i] is the absolute depth of
// Nodes[i] in the project tree (a top-level node has depth 0); group nodes are
// traversed and count towards depth but are never emitted. Each emitted
// NodeItem is a copy with Children set to nil (the tree shape is carried by
// Depths) and its own copy of PluginData.
type ResolvedUnit struct {
	RootNodeID string
	RootSlug   string
	Nodes      []workspace.NodeItem
	Depths     []int
}

// ResolveComposition turns the composition compositionID of m into the units
// to compile.
//
//   - mode merged: exactly one unit, with RootNodeID "".
//   - mode split_per_node: one unit per root. The roots are the
//     selection.nodeIds entries (strategy explicit) or the top-level tree
//     nodes (strategy all), in that order.
//   - strategy all: the whole tree in DFS pre-order, children in array order.
//   - strategy explicit: each listed node with its whole subtree, in the
//     declared array order.
//   - respectExcludeFlag: a node with excludeFromDefaultBuild=true is skipped
//     with its whole subtree. This also applies to a listed node that is
//     excluded or lies inside an excluded subtree; for split_per_node such a
//     root yields no unit. A unit whose roots hold no content node is still
//     returned, with no Nodes.
//   - In merged mode a node is emitted at most once: when explicit ids
//     overlap (one listed node inside another's subtree), later occurrences
//     are skipped. Split units are independent and are not de-duplicated
//     against each other.
//
// An unknown compositionID returns ErrCompositionNotFound; an unknown mode or
// strategy, or an explicit id missing from the tree, returns an error wrapping
// ErrInvalidComposition. m itself is never modified.
func ResolveComposition(m workspace.ProjectManifest, compositionID string) ([]ResolvedUnit, error) {
	comp, ok := findComposition(m.Compositions, compositionID)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrCompositionNotFound, compositionID)
	}
	if comp.Mode != workspace.ModeMerged && comp.Mode != workspace.ModeSplitPerNode {
		return nil, fmt.Errorf("%w: composition %q: unknown mode %q", ErrInvalidComposition, comp.ID, comp.Mode)
	}

	roots, err := selectRoots(m.Tree, comp)
	if err != nil {
		return nil, err
	}
	respect := comp.Selection.RespectExcludeFlag

	if comp.Mode == workspace.ModeMerged {
		unit := ResolvedUnit{}
		seen := map[string]bool{}
		for _, r := range roots {
			if respect && r.excluded {
				continue
			}
			walk(r.node, r.depth, respect, seen, &unit)
		}
		return []ResolvedUnit{unit}, nil
	}

	units := make([]ResolvedUnit, 0, len(roots))
	for _, r := range roots {
		if respect && r.excluded {
			continue
		}
		unit := ResolvedUnit{RootNodeID: r.node.ID, RootSlug: r.node.Slug}
		walk(r.node, r.depth, respect, nil, &unit)
		units = append(units, unit)
	}
	return units, nil
}

// selectedRoot is a selected subtree root with its absolute depth and whether it, or
// one of its ancestors, has excludeFromDefaultBuild=true.
type selectedRoot struct {
	node     *workspace.NodeItem
	depth    int
	excluded bool
}

func findComposition(cs []workspace.BuildComposition, id string) (workspace.BuildComposition, bool) {
	for _, c := range cs {
		if c.ID == id {
			return c, true
		}
	}
	return workspace.BuildComposition{}, false
}

// selectRoots returns the subtree roots of comp's selection, in order.
func selectRoots(tree []workspace.NodeItem, comp workspace.BuildComposition) ([]selectedRoot, error) {
	switch comp.Selection.Strategy {
	case workspace.StrategyAll:
		roots := make([]selectedRoot, len(tree))
		for i := range tree {
			roots[i] = selectedRoot{node: &tree[i], depth: 0, excluded: tree[i].ExcludeFromDefaultBuild}
		}
		return roots, nil
	case workspace.StrategyExplicit:
		index := map[string]selectedRoot{}
		indexTree(tree, 0, false, index)
		roots := make([]selectedRoot, 0, len(comp.Selection.NodeIDs))
		for i, id := range comp.Selection.NodeIDs {
			r, ok := index[id]
			if !ok {
				return nil, fmt.Errorf("%w: composition %q: selection.nodeIds[%d]: node %q does not exist in the tree",
					ErrInvalidComposition, comp.ID, i, id)
			}
			roots = append(roots, r)
		}
		return roots, nil
	default:
		return nil, fmt.Errorf("%w: composition %q: unknown strategy %q",
			ErrInvalidComposition, comp.ID, comp.Selection.Strategy)
	}
}

// indexTree records every node of tree by id with its depth and inherited
// exclusion. The first occurrence of a duplicated id wins.
func indexTree(tree []workspace.NodeItem, depth int, excludedAbove bool, index map[string]selectedRoot) {
	for i := range tree {
		n := &tree[i]
		excluded := excludedAbove || n.ExcludeFromDefaultBuild
		if _, dup := index[n.ID]; !dup {
			index[n.ID] = selectedRoot{node: n, depth: depth, excluded: excluded}
		}
		indexTree(n.Children, depth+1, excluded, index)
	}
}

// walk appends n and its descendants to unit in DFS pre-order. Only content
// nodes are emitted. With respect, excluded nodes are skipped with their
// subtrees. When seen is non-nil, nodes already in it are skipped (with their
// subtrees, which were emitted with them) and emitted nodes are added to it.
func walk(n *workspace.NodeItem, depth int, respect bool, seen map[string]bool, unit *ResolvedUnit) {
	if respect && n.ExcludeFromDefaultBuild {
		return
	}
	if seen != nil {
		if seen[n.ID] {
			return
		}
		seen[n.ID] = true
	}
	if n.HasContent {
		item := *n
		item.Children = nil
		item.PluginData = n.PluginData.Clone()
		unit.Nodes = append(unit.Nodes, item)
		unit.Depths = append(unit.Depths, depth)
	}
	for i := range n.Children {
		walk(&n.Children[i], depth+1, respect, seen, unit)
	}
}
