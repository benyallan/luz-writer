package workspace

// NormalizeSelections removes from every explicit composition selection the node ids that
// ValidateManifest rejects as redundant (LW-128): a repeat of an id listed earlier, and an id
// inside the subtree of another listed id, which that ancestor already includes. The first
// occurrence of each kept id keeps its place. Ids not in the tree are left for the validator to
// report. It reports whether anything was removed.
func NormalizeSelections(m *ProjectManifest) bool {
	parentOf := map[string]string{}
	var visit func(nodes []NodeItem, parent string)
	visit = func(nodes []NodeItem, parent string) {
		for _, n := range nodes {
			if _, seen := parentOf[n.ID]; !seen {
				parentOf[n.ID] = parent
			}
			visit(n.Children, n.ID)
		}
	}
	visit(m.Tree, "")

	changed := false
	for ci := range m.Compositions {
		sel := &m.Compositions[ci].Selection
		if sel.Strategy != StrategyExplicit {
			continue
		}
		listed := make(map[string]bool, len(sel.NodeIDs))
		for _, id := range sel.NodeIDs {
			listed[id] = true
		}
		kept := make([]string, 0, len(sel.NodeIDs))
		seen := make(map[string]bool, len(sel.NodeIDs))
		for _, id := range sel.NodeIDs {
			if seen[id] || hasListedAncestor(parentOf, listed, id) {
				changed = true
				continue
			}
			seen[id] = true
			kept = append(kept, id)
		}
		if len(kept) != len(sel.NodeIDs) {
			sel.NodeIDs = kept
		}
	}
	return changed
}

// hasListedAncestor reports whether a proper ancestor of id is in listed. The step bound guards
// against a malformed parent map.
func hasListedAncestor(parentOf map[string]string, listed map[string]bool, id string) bool {
	for anc, steps := parentOf[id], 0; anc != "" && steps <= len(parentOf); anc, steps = parentOf[anc], steps+1 {
		if listed[anc] {
			return true
		}
	}
	return false
}
