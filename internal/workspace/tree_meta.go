package workspace

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// ErrUnknownRole is returned by Service.CreateNode and Service.UpdateNodeMetadata when the role
// is not empty and the role catalog does not know it. It wraps ast.ErrValidationFailed, so the
// bridge maps it to ERR_VALIDATION_FAILED.
var ErrUnknownRole = fmt.Errorf("workspace: unknown node role: %w", ast.ErrValidationFailed)

// UpdateNodeMetadata sets the role and the excludeFromDefaultBuild flag of nodeID and merges
// pluginData into the node's plugin data per namespace (specs/05 EP-01): a namespace present in
// pluginData replaces the node's namespace of the same id as a whole, and a namespace absent from
// it is kept untouched. A nil or empty pluginData keeps every namespace. pluginData is copied, so
// the caller may reuse it afterwards. hasContent cannot be changed here (G-04).
//
// role must be empty (no role) or a block role of the service's role catalog (ast.CoreRoles when
// none was given); any other value returns ErrUnknownRole. An unknown nodeID returns
// ErrNodeNotFound, and an integer of pluginData outside ±(2^53-1) an error wrapping
// ast.ErrValidationFailed: it must be a string (D-47). On any error the manifest on disk and in memory is unchanged. No node file is
// touched.
//
// On success it returns a deep copy of the saved manifest, for the project:manifest-updated event.
func (s *Service) UpdateNodeMetadata(nodeID, role string, excludeFromDefaultBuild bool, pluginData workspace.PluginDataMap) (*workspace.ProjectManifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manifest == nil {
		return nil, ErrProjectNotOpen
	}
	if role != "" && !s.roleCatalog().IsBlockRole(role) {
		return nil, fmt.Errorf("workspace: update node %s: role %q: %w", nodeID, role, ErrUnknownRole)
	}

	for _, ns := range slices.Sorted(maps.Keys(pluginData)) {
		if at, n, found := workspace.FindUnsafeNumber(pluginData[ns]); found {
			return nil, fmt.Errorf("workspace: update node %s: pluginData.%s%s: integers outside ±(2^53-1) must be strings, got %s: %w",
				nodeID, ns, at, n, ast.ErrValidationFailed)
		}
	}

	m := cloneManifest(s.manifest)
	path, ok := findNode(m.Tree, nodeID)
	if !ok {
		return nil, fmt.Errorf("workspace: update node %s: %w", nodeID, ErrNodeNotFound)
	}
	n := nodeAt(m.Tree, path)
	n.Role = role
	n.ExcludeFromDefaultBuild = excludeFromDefaultBuild
	if len(pluginData) > 0 {
		if n.PluginData == nil {
			n.PluginData = make(workspace.PluginDataMap, len(pluginData))
		}
		for ns, data := range pluginData.Clone() {
			n.PluginData[ns] = data
		}
	}

	if err := s.writeManifestLocked(*m); err != nil {
		return nil, fmt.Errorf("workspace: update node %s: %w", nodeID, err)
	}
	s.manifest = m
	return cloneManifest(m), nil
}

// DeleteNode removes nodeID with its whole subtree (D-08). The ids of the removed nodes are taken
// out of every explicit composition selection. The manifest is saved first; the node files of the
// removed content nodes are deleted only after it (see the Service doc). A node file that is
// already gone is the desired end state; any other failure to remove one is logged and leaves an
// orphan file, which Open ignores, and DeleteNode still succeeds because the manifest no longer
// names the node.
//
// When no content node would remain in the tree (I-WS-01), DeleteNode returns
// ErrLastNodeProtected. An unknown nodeID returns ErrNodeNotFound. On any error the manifest on
// disk and in memory is unchanged and no node file is touched.
//
// On success it returns a deep copy of the saved manifest, for the project:manifest-updated event.
func (s *Service) DeleteNode(nodeID string) (*workspace.ProjectManifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manifest == nil {
		return nil, ErrProjectNotOpen
	}

	m := cloneManifest(s.manifest)
	path, ok := findNode(m.Tree, nodeID)
	if !ok {
		return nil, fmt.Errorf("workspace: delete node %s: %w", nodeID, ErrNodeNotFound)
	}

	siblings := &m.Tree
	if len(path) > 1 {
		siblings = &nodeAt(m.Tree, path[:len(path)-1]).Children
	}
	i := path[len(path)-1]
	removed := map[string]bool{}
	var files []string
	collectSubtree((*siblings)[i], removed, &files)
	*siblings = slices.Delete(*siblings, i, i+1)

	if countContent(m.Tree) == 0 {
		return nil, fmt.Errorf("workspace: delete node %s: %w", nodeID, ErrLastNodeProtected)
	}
	for c := range m.Compositions {
		sel := &m.Compositions[c].Selection
		if sel.Strategy == workspace.StrategyExplicit {
			sel.NodeIDs = slices.DeleteFunc(sel.NodeIDs, func(id string) bool { return removed[id] })
		}
	}

	if err := s.writeManifestLocked(*m); err != nil {
		return nil, fmt.Errorf("workspace: delete node %s: %w", nodeID, err)
	}
	s.manifest = m

	for _, id := range files {
		if s.docs == nil {
			break
		}
		if err := s.docs.Delete(id); err != nil && !errors.Is(err, ErrNodeFileMissing) {
			s.logger.Warn("workspace: removing the node file of a deleted node failed",
				"node", id, "err", err)
		}
	}
	return cloneManifest(m), nil
}

// roleCatalog returns the service's role catalog, or ast.CoreRoles when none was given.
func (s *Service) roleCatalog() ast.RoleCatalog {
	if s.roles == nil {
		return ast.CoreRoles{}
	}
	return s.roles
}

// collectSubtree adds the id of n and of every descendant to ids, and appends the ids of the
// content nodes among them to files, in DFS pre-order.
func collectSubtree(n workspace.NodeItem, ids map[string]bool, files *[]string) {
	ids[n.ID] = true
	if n.HasContent {
		*files = append(*files, n.ID)
	}
	for _, c := range n.Children {
		collectSubtree(c, ids, files)
	}
}

// countContent returns the number of content nodes in tree, at any depth.
func countContent(tree []workspace.NodeItem) int {
	count := 0
	for _, n := range tree {
		if n.HasContent {
			count++
		}
		count += countContent(n.Children)
	}
	return count
}
