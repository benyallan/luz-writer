// Pure TS mirror of Go's workspace.ResolveComposition (internal/workspace/composition.go), used
// only to preview the build order in the compositions editor. Go stays the source of truth.
//
// - strategy "all": whole tree, DFS pre-order, children in array order; roots = top-level nodes.
// - strategy "explicit": each listed node with its whole subtree, in declared order.
// - respectExcludeFlag: excludeFromDefaultBuild=true skips the node with its subtree, also when
//   a listed node is excluded or lies inside an excluded subtree.
// - mode "merged": one unit; a node is emitted at most once (overlapping explicit ids).
// - mode "split_per_node": one unit per root (excluded roots yield none), not de-duplicated.
// Only content nodes (hasContent) are emitted; groups count towards depth.
import type { BuildComposition, NodeItem } from '../../types/manifest'

export const MODES = ['merged', 'split_per_node'] as const
export type CompositionMode = (typeof MODES)[number]
export const STRATEGIES = ['all', 'explicit'] as const
export type SelectionStrategy = (typeof STRATEGIES)[number]

export interface ResolvedNode {
  id: string
  title: string
  /** Absolute depth in the project tree (top level = 0). */
  depth: number
}

export interface ResolvedUnit {
  /** Root node of a split_per_node unit; null for merged. */
  rootId: string | null
  rootTitle: string | null
  nodes: ResolvedNode[]
}

export interface Resolution {
  units: ResolvedUnit[]
  /** Explicit ids that do not exist in the tree (Go rejects these). */
  missing: string[]
}

interface Root {
  node: NodeItem
  depth: number
  excluded: boolean
}

function indexTree(tree: NodeItem[], depth: number, excludedAbove: boolean, index: Map<string, Root>): void {
  for (const node of tree) {
    const excluded = excludedAbove || node.excludeFromDefaultBuild
    if (!index.has(node.id)) index.set(node.id, { node, depth, excluded })
    indexTree(node.children, depth + 1, excluded, index)
  }
}

function walk(n: NodeItem, depth: number, respect: boolean, seen: Set<string> | null, out: ResolvedNode[]): void {
  if (respect && n.excludeFromDefaultBuild) return
  if (seen) {
    if (seen.has(n.id)) return
    seen.add(n.id)
  }
  if (n.hasContent) out.push({ id: n.id, title: n.title, depth })
  for (const c of n.children) walk(c, depth + 1, respect, seen, out)
}

/** Resolves `comp` against `tree` exactly as Go would order it for the build. */
export function resolveOrder(tree: NodeItem[], comp: BuildComposition): Resolution {
  const missing: string[] = []
  let roots: Root[]
  if (comp.selection.strategy === 'explicit') {
    const index = new Map<string, Root>()
    indexTree(tree, 0, false, index)
    roots = []
    for (const id of comp.selection.nodeIds) {
      const r = index.get(id)
      if (r) roots.push(r)
      else missing.push(id)
    }
  } else {
    roots = tree.map((node) => ({ node, depth: 0, excluded: node.excludeFromDefaultBuild }))
  }
  const respect = comp.selection.respectExcludeFlag

  if (comp.mode === 'split_per_node') {
    const units: ResolvedUnit[] = []
    for (const r of roots) {
      if (respect && r.excluded) continue
      const nodes: ResolvedNode[] = []
      walk(r.node, r.depth, respect, null, nodes)
      units.push({ rootId: r.node.id, rootTitle: r.node.title, nodes })
    }
    return { units, missing }
  }

  const nodes: ResolvedNode[] = []
  const seen = new Set<string>()
  for (const r of roots) {
    if (respect && r.excluded) continue
    walk(r.node, r.depth, respect, seen, nodes)
  }
  return { units: [{ rootId: null, rootTitle: null, nodes }], missing }
}

const CROCKFORD = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'

/** A new canonical ULID (26 chars, Crockford base32), the id format Go validates. */
export function newUlid(now: number = Date.now()): string {
  let time = ''
  let t = now
  for (let i = 0; i < 10; i++) {
    time = CROCKFORD[t % 32] + time
    t = Math.floor(t / 32)
  }
  const bytes = new Uint8Array(16)
  crypto.getRandomValues(bytes)
  let rand = ''
  for (let i = 0; i < 16; i++) rand += CROCKFORD[(bytes[i] ?? 0) % 32]
  return time + rand
}
