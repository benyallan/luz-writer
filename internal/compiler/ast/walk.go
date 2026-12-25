package ast

// Walk visits n and its descendants depth-first in document order (pre-order),
// following Content (which includes footnote bodies). path holds the child
// indices from n to the visited node (empty for n itself). It is valid only
// during the call: the walk reuses it, so fn must clone it to keep it. When fn
// returns false the children of the visited node are skipped; the walk
// continues with its siblings.
func Walk(n Node, fn func(path []int, n Node) bool) {
	walk(n, nil, fn)
}

func walk(n Node, path []int, fn func(path []int, n Node) bool) {
	if !fn(path, n) {
		return
	}
	for i, child := range n.Content {
		walk(child, append(path, i), fn)
	}
}
