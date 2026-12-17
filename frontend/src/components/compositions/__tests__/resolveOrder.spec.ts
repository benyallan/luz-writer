import { describe, expect, it } from 'vitest'
import type { BuildComposition, NodeItem } from '../../../types/manifest'
import { newUlid, resolveOrder } from '../resolveOrder'

function node(id: string, children: NodeItem[] = [], opts: Partial<NodeItem> = {}): NodeItem {
  return {
    id,
    title: id.toUpperCase(),
    slug: id,
    role: 'chapter',
    hasContent: true,
    excludeFromDefaultBuild: false,
    children,
    ...opts,
  } as NodeItem
}

// a
// ├─ a1
// └─ a2 (excluded)
//    └─ a2x
// g (group, no content)
// ├─ g1
// └─ g2
// b (excluded)
// c
const tree: NodeItem[] = [
  node('a', [node('a1'), node('a2', [node('a2x')], { excludeFromDefaultBuild: true })]),
  node('g', [node('g1'), node('g2')], { hasContent: false, role: '' }),
  node('b', [], { excludeFromDefaultBuild: true }),
  node('c'),
]

function comp(mode: string, strategy: string, nodeIds: string[] = [], respectExcludeFlag = true): BuildComposition {
  return { id: 'X', name: 'x', mode, selection: { strategy, nodeIds, respectExcludeFlag } }
}

const ids = (r: ReturnType<typeof resolveOrder>, u = 0) => r.units[u]?.nodes.map((n) => n.id)

describe('resolveOrder', () => {
  it('strategy all: pre-order DFS in children order, groups traversed but not emitted', () => {
    const r = resolveOrder(tree, comp('merged', 'all', [], false))
    expect(r.units).toHaveLength(1)
    expect(r.units[0]?.rootId).toBeNull()
    expect(ids(r)).toEqual(['a', 'a1', 'a2', 'a2x', 'g1', 'g2', 'b', 'c'])
    expect(r.units[0]?.nodes.map((n) => n.depth)).toEqual([0, 1, 1, 2, 1, 1, 0, 0])
  })

  it('respectExcludeFlag skips excluded nodes with their subtrees', () => {
    expect(ids(resolveOrder(tree, comp('merged', 'all')))).toEqual(['a', 'a1', 'g1', 'g2', 'c'])
  })

  it('strategy explicit keeps the declared order, each with its subtree', () => {
    const r = resolveOrder(tree, comp('merged', 'explicit', ['c', 'g', 'a1']))
    expect(ids(r)).toEqual(['c', 'g1', 'g2', 'a1'])
  })

  it('explicit honours exclusion of a listed node and of nodes inside an excluded subtree', () => {
    expect(ids(resolveOrder(tree, comp('merged', 'explicit', ['a2x', 'b', 'c'])))).toEqual(['c'])
    expect(ids(resolveOrder(tree, comp('merged', 'explicit', ['a2x', 'b', 'c'], false)))).toEqual(['a2x', 'b', 'c'])
  })

  it('merged de-duplicates overlapping explicit ids; split does not', () => {
    expect(ids(resolveOrder(tree, comp('merged', 'explicit', ['a1', 'a'])))).toEqual(['a1', 'a'])
    expect(ids(resolveOrder(tree, comp('merged', 'explicit', ['a', 'a1'])))).toEqual(['a', 'a1'])
    const split = resolveOrder(tree, comp('split_per_node', 'explicit', ['a', 'a1']))
    expect(split.units.map((u) => u.rootId)).toEqual(['a', 'a1'])
    expect(ids(split, 0)).toEqual(['a', 'a1'])
    expect(ids(split, 1)).toEqual(['a1'])
  })

  it('split_per_node with all: one unit per top-level node, excluded roots give none', () => {
    const r = resolveOrder(tree, comp('split_per_node', 'all'))
    expect(r.units.map((u) => u.rootId)).toEqual(['a', 'g', 'c'])
    expect(r.units.map((u) => u.rootTitle)).toEqual(['A', 'G', 'C'])
    expect(ids(r, 1)).toEqual(['g1', 'g2'])
  })

  it('reports explicit ids missing from the tree', () => {
    const r = resolveOrder(tree, comp('merged', 'explicit', ['nope', 'c']))
    expect(r.missing).toEqual(['nope'])
    expect(ids(r)).toEqual(['c'])
  })
})

describe('newUlid', () => {
  it('produces canonical ULIDs (26 Crockford chars, first <= 7) that sort by time', () => {
    const a = newUlid(1_700_000_000_000)
    const b = newUlid(1_700_000_000_001)
    expect(a).toMatch(/^[0-7][0-9A-HJKMNP-TV-Z]{25}$/)
    expect(a.slice(0, 10) < b.slice(0, 10)).toBe(true)
    expect(newUlid()).not.toBe(newUlid())
  })
})
