package workspace

import (
	"errors"
	"fmt"
	"slices"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// ErrNodeNotFound is returned by the tree operations when a node id (or a parent id) names no
// node in the active project's tree. It wraps ast.ErrValidationFailed, so the bridge maps it to
// ERR_VALIDATION_FAILED.
var ErrNodeNotFound = fmt.Errorf("workspace: node not found: %w", ast.ErrValidationFailed)

// ErrInvalidMove is returned by Service.MoveNode when the new parent is the node itself or one
// of its descendants, which would cut the subtree off the tree (D-13). It wraps
// ast.ErrValidationFailed, so the bridge maps it to ERR_VALIDATION_FAILED.
var ErrInvalidMove = fmt.Errorf("workspace: cannot move a node into its own subtree: %w", ast.ErrValidationFailed)

// CreateNodeRequest is the input of Service.CreateNode (specs/06 §3.1 ProjectBridge.CreateNode).
// An empty ParentID adds the node at the root of the tree.
type CreateNodeRequest struct {
	ParentID   string `json:"parentId"`
	Title      string `json:"title"`
	Role       string `json:"role"`
	HasContent bool   `json:"hasContent"`
}

// CreateNode adds a new node as the last child of req.ParentID (the root when it is empty) and
// returns a copy of it.
//
// The node gets a new ULID and a slug made from req.Title that is unique project-wide (D-12:
// "title", then "title-2", "title-3", …). When req.HasContent is true, its empty node file
// nodes/<id>.ast.json is written first and the manifest after it (see the Service doc); an
// existing file with that id (an orphan) fails the call with ErrNodeFileExists and the manifest
// is not touched. When the manifest cannot be saved, the node file just written is removed.
//
// A non-empty Role must be a block role of the role catalog, as in UpdateNodeMetadata; any other
// returns ErrUnknownRole. An unknown ParentID returns ErrNodeNotFound. Both are checked before the
// node file is written. On any error the manifest on disk and in memory is unchanged.
//
// On success it returns the new node and a deep copy of the saved manifest, for the
// project:manifest-updated event.
func (s *Service) CreateNode(req CreateNodeRequest) (*workspace.NodeItem, *workspace.ProjectManifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manifest == nil {
		return nil, nil, ErrProjectNotOpen
	}
	if req.Role != "" && !s.roleCatalog().IsBlockRole(req.Role) {
		return nil, nil, fmt.Errorf("workspace: create node: role %q: %w", req.Role, ErrUnknownRole)
	}

	m := cloneManifest(s.manifest)
	siblings := &m.Tree
	if req.ParentID != "" {
		path, ok := findNode(m.Tree, req.ParentID)
		if !ok {
			return nil, nil, fmt.Errorf("workspace: create node: parent %s: %w", req.ParentID, ErrNodeNotFound)
		}
		siblings = &nodeAt(m.Tree, path).Children
	}

	node := workspace.NodeItem{
		ID:         s.ids.New(),
		Title:      req.Title,
		Slug:       workspace.UniqueSlug(workspace.Slugify(req.Title), takenSlugs(m.Tree)),
		Role:       req.Role,
		HasContent: req.HasContent,
		Children:   []workspace.NodeItem{},
	}
	*siblings = append(*siblings, node)

	if node.HasContent {
		if s.docs == nil {
			return nil, nil, ErrProjectNotOpen
		}
		if err := s.docs.Create(node.ID); err != nil {
			return nil, nil, fmt.Errorf("workspace: create node: %w", err)
		}
	}
	if err := s.writeManifestLocked(*m); err != nil {
		if node.HasContent {
			if delErr := s.docs.Delete(node.ID); delErr != nil && !errors.Is(delErr, ErrNodeFileMissing) {
				s.logger.Warn("workspace: removing the node file of a failed CreateNode failed",
					"node", node.ID, "err", delErr)
			}
		}
		return nil, nil, fmt.Errorf("workspace: create node: %w", err)
	}
	s.manifest = m

	out := node
	out.Children = []workspace.NodeItem{}
	return &out, cloneManifest(m), nil
}

// RenameNode sets the title of nodeID to newTitle. Only the title changes: the slug stays as it
// is, and so does the node file, which is named after the node id (I-WS-03).
//
// An unknown nodeID returns ErrNodeNotFound. On any error the manifest on disk and in memory is
// unchanged.
//
// On success it returns a deep copy of the saved manifest, for the project:manifest-updated event.
func (s *Service) RenameNode(nodeID, newTitle string) (*workspace.ProjectManifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manifest == nil {
		return nil, ErrProjectNotOpen
	}

	m := cloneManifest(s.manifest)
	path, ok := findNode(m.Tree, nodeID)
	if !ok {
		return nil, fmt.Errorf("workspace: rename node %s: %w", nodeID, ErrNodeNotFound)
	}
	nodeAt(m.Tree, path).Title = newTitle

	if err := s.writeManifestLocked(*m); err != nil {
		return nil, fmt.Errorf("workspace: rename node %s: %w", nodeID, err)
	}
	s.manifest = m
	return cloneManifest(m), nil
}

// MoveNode moves nodeID, with its whole subtree, under newParentID (the root when it is empty,
// D-13) at position targetIndex among the new parent's children. targetIndex counts the
// children after the node has been taken out of its old place, so moving a node within the same
// parent works as "remove, then insert at targetIndex". It is clamped: a negative index means
// first, an index past the end means last.
//
// Moving a node under itself or under one of its descendants returns ErrInvalidMove; an unknown
// nodeID or newParentID returns ErrNodeNotFound. On any error the manifest on disk and in memory
// is unchanged. No node file is touched.
//
// On success it returns a deep copy of the saved manifest, for the project:manifest-updated event.
func (s *Service) MoveNode(nodeID, newParentID string, targetIndex int) (*workspace.ProjectManifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manifest == nil {
		return nil, ErrProjectNotOpen
	}

	m := cloneManifest(s.manifest)
	from, ok := findNode(m.Tree, nodeID)
	if !ok {
		return nil, fmt.Errorf("workspace: move node %s: %w", nodeID, ErrNodeNotFound)
	}
	if newParentID != "" {
		to, ok := findNode(m.Tree, newParentID)
		if !ok {
			return nil, fmt.Errorf("workspace: move node %s: parent %s: %w", nodeID, newParentID, ErrNodeNotFound)
		}
		if len(to) >= len(from) && slices.Equal(to[:len(from)], from) {
			return nil, fmt.Errorf("workspace: move node %s under %s: %w", nodeID, newParentID, ErrInvalidMove)
		}
	}

	// Take the node out of its old siblings.
	oldSiblings := &m.Tree
	if len(from) > 1 {
		oldSiblings = &nodeAt(m.Tree, from[:len(from)-1]).Children
	}
	i := from[len(from)-1]
	node := (*oldSiblings)[i]
	*oldSiblings = slices.Delete(*oldSiblings, i, i+1)

	// Find the new parent again: taking the node out may have shifted its path.
	newSiblings := &m.Tree
	if newParentID != "" {
		to, _ := findNode(m.Tree, newParentID)
		newSiblings = &nodeAt(m.Tree, to).Children
	}
	targetIndex = max(0, min(targetIndex, len(*newSiblings)))
	*newSiblings = slices.Insert(*newSiblings, targetIndex, node)
	// A move can put a node listed in an explicit selection inside another listed node, which
	// ValidateManifest rejects (LW-128). The ancestor already includes it: drop the nested id.
	workspace.NormalizeSelections(m)

	if err := s.writeManifestLocked(*m); err != nil {
		return nil, fmt.Errorf("workspace: move node %s: %w", nodeID, err)
	}
	s.manifest = m
	return cloneManifest(m), nil
}

// findNode returns the path to the node with the given id: the index in tree, then the index in
// that node's children, and so on. ok is false when no node has that id. The search is
// depth-first, pre-order.
func findNode(tree []workspace.NodeItem, id string) (path []int, ok bool) {
	for i := range tree {
		if tree[i].ID == id {
			return []int{i}, true
		}
		if sub, ok := findNode(tree[i].Children, id); ok {
			return append([]int{i}, sub...), true
		}
	}
	return nil, false
}

// nodeAt returns a pointer to the node at path, which must come from findNode on the same tree.
func nodeAt(tree []workspace.NodeItem, path []int) *workspace.NodeItem {
	n := &tree[path[0]]
	for _, i := range path[1:] {
		n = &n.Children[i]
	}
	return n
}

// takenSlugs returns the set of every node slug in tree, at any depth.
func takenSlugs(tree []workspace.NodeItem) map[string]bool {
	taken := map[string]bool{}
	var walk func([]workspace.NodeItem)
	walk = func(nodes []workspace.NodeItem) {
		for _, n := range nodes {
			taken[n.Slug] = true
			walk(n.Children)
		}
	}
	walk(tree)
	return taken
}
