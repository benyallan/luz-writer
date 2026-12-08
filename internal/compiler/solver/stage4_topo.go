package solver

import (
	"cmp"
	"container/heap"
	"fmt"
	"slices"
	"strings"
)

// ErrCyclicPreambleDependency is returned by stage 4 when the Requires,
// Before and After declarations of the active options form a cycle. The
// bridge maps it to ERR_CYCLIC_DEPENDENCY.
//
// Nodes holds, sorted ascending, the IDs that lie on a cycle: members of a
// strongly connected component with more than one option, or options with an
// edge to themselves. Options that are only blocked because they depend on a
// cycle are not listed.
type ErrCyclicPreambleDependency struct {
	Nodes []string
}

// Error implements error.
func (e *ErrCyclicPreambleDependency) Error() string {
	return fmt.Sprintf("solver: cyclic preamble dependency among options [%s]",
		strings.Join(e.Nodes, ", "))
}

// topoOrder is solver stage 4 (specs/03 §4). It returns the IDs of active in
// the order their TeX must be emitted. active must hold only the active
// options (Active && !DisabledByEngine), each ID once.
//
// Edges are taken only between options of active; references to any other
// ID are ignored:
//   - R in X.Requires => R before X;
//   - B in X.Before   => X before B;
//   - A in X.After    => A before X.
//
// Repeated declarations of the same edge count once. Among the options whose
// predecessors are all emitted, the one with the lowest (Weight, ID) goes
// first (Kahn's algorithm with a min-heap), so the result depends only on the
// set of options, never on the order of active. If some options can never be
// emitted, it returns a nil order and *ErrCyclicPreambleDependency.
func topoOrder(active []PreambleOption) ([]string, error) {
	idx := make(map[string]int, len(active))
	for i, o := range active {
		if _, dup := idx[o.ID]; !dup {
			idx[o.ID] = i
		}
	}

	// succ[i] is the set of options that must come after option i.
	succ := make([]map[int]struct{}, len(active))
	indeg := make([]int, len(active))
	addEdge := func(from, to string) {
		f, okF := idx[from]
		t, okT := idx[to]
		if !okF || !okT {
			return
		}
		if succ[f] == nil {
			succ[f] = make(map[int]struct{})
		}
		if _, dup := succ[f][t]; dup {
			return
		}
		succ[f][t] = struct{}{}
		indeg[t]++
	}
	for id, i := range idx {
		o := active[i]
		for _, r := range o.Requires {
			addEdge(r, id)
		}
		for _, b := range o.Before {
			addEdge(id, b)
		}
		for _, a := range o.After {
			addEdge(a, id)
		}
	}

	h := &optionHeap{opts: active}
	for _, i := range idx {
		if indeg[i] == 0 {
			h.idx = append(h.idx, i)
		}
	}
	heap.Init(h)

	order := make([]string, 0, len(idx))
	for h.Len() > 0 {
		i := heap.Pop(h).(int)
		order = append(order, active[i].ID)
		for s := range succ[i] {
			indeg[s]--
			if indeg[s] == 0 {
				heap.Push(h, s)
			}
		}
	}

	if len(order) < len(idx) {
		return nil, &ErrCyclicPreambleDependency{Nodes: cyclicNodes(active, idx, succ, indeg)}
	}
	return order, nil
}

// optionHeap is a min-heap of indexes into opts keyed by (Weight, ID).
type optionHeap struct {
	opts []PreambleOption
	idx  []int
}

func (h *optionHeap) Len() int { return len(h.idx) }

func (h *optionHeap) Less(i, j int) bool {
	a, b := h.opts[h.idx[i]], h.opts[h.idx[j]]
	return cmp.Or(cmp.Compare(a.Weight, b.Weight), cmp.Compare(a.ID, b.ID)) < 0
}

func (h *optionHeap) Swap(i, j int) { h.idx[i], h.idx[j] = h.idx[j], h.idx[i] }

func (h *optionHeap) Push(x any) { h.idx = append(h.idx, x.(int)) }

func (h *optionHeap) Pop() any {
	n := len(h.idx) - 1
	x := h.idx[n]
	h.idx = h.idx[:n]
	return x
}

// cyclicNodes returns, sorted, the IDs of the options Kahn's algorithm left
// over (indeg > 0) that lie on a cycle: those in a strongly connected
// component of size > 1, or with a self-loop. It uses Tarjan's algorithm on
// the leftover subgraph; every leftover option is on a cycle or reachable
// from one, so the result is never empty.
func cyclicNodes(active []PreambleOption, idx map[string]int, succ []map[int]struct{}, indeg []int) []string {
	const unvisited = -1
	index := make([]int, len(active))
	low := make([]int, len(active))
	onStack := make([]bool, len(active))
	for i := range index {
		index[i] = unvisited
	}
	var (
		stack []int
		next  int
		nodes []string
	)

	var strongConnect func(v int)
	strongConnect = func(v int) {
		index[v], low[v] = next, next
		next++
		stack = append(stack, v)
		onStack[v] = true

		for w := range succ[v] {
			if indeg[w] == 0 {
				continue // emitted, not part of the leftover subgraph
			}
			if index[w] == unvisited {
				strongConnect(w)
				low[v] = min(low[v], low[w])
			} else if onStack[w] {
				low[v] = min(low[v], index[w])
			}
		}

		if low[v] != index[v] {
			return
		}
		var comp []int
		for {
			w := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[w] = false
			comp = append(comp, w)
			if w == v {
				break
			}
		}
		_, selfLoop := succ[v][v]
		if len(comp) > 1 || selfLoop {
			for _, w := range comp {
				nodes = append(nodes, active[w].ID)
			}
		}
	}

	for _, i := range idx {
		if indeg[i] > 0 && index[i] == unvisited {
			strongConnect(i)
		}
	}
	slices.Sort(nodes)
	return nodes
}
