import { describe, expect, it } from 'vitest'
import type { LayoutNode, TabGroupNode, WorkspaceTab } from '../types'
import { MAX_LAYOUT_DEPTH, validateLayout } from '../validate'

const tab = (id: string, over: Partial<WorkspaceTab> = {}): WorkspaceTab => ({
  id,
  kind: 'node-editor',
  targetId: `node-${id}`,
  title: `Title ${id}`,
  pinned: false,
  ...over,
})

const group = (id: string, tabs: WorkspaceTab[], activeTabId: string | null = tabs[0]?.id ?? null): TabGroupNode => ({
  type: 'tabGroup',
  id,
  tabs,
  activeTabId,
  syncGroupId: null,
})

const valid: LayoutNode = {
  type: 'split',
  id: 'split-1',
  direction: 'vertical',
  sizes: [30, 70],
  first: group('tabGroup-1', [tab('tab-1'), tab('tab-2', { pinned: true, kind: 'export-profiles' })], 'tab-2'),
  second: {
    type: 'split',
    id: 'split-2',
    direction: 'horizontal',
    sizes: [50, 50],
    first: { ...group('tabGroup-2', [tab('tab-3')]), syncGroupId: 'sync-a' },
    second: group('tabGroup-3', [], null),
  },
}

/** Every id of the tree, in depth-first order. */
function ids(node: LayoutNode): string[] {
  if (node.type === 'tabGroup') return [node.id, ...node.tabs.map((t) => t.id)]
  return [node.id, ...ids(node.first), ...ids(node.second)]
}

describe('validateLayout', () => {
  it('passes a valid tree through unchanged', () => {
    const input: unknown = JSON.parse(JSON.stringify(valid))
    expect(validateLayout(input)).toEqual(valid)
  })

  it.each([null, undefined, 42, 'tree', [], { type: 'window' }, { type: 'split' }])(
    'turns unusable input %j into one empty group',
    (input) => {
      expect(validateLayout(input)).toEqual({ type: 'tabGroup', id: 'tabGroup-1', tabs: [], activeTabId: null, syncGroupId: null })
    },
  )

  it('gives duplicate and empty ids new ones, first occurrence wins, across splits, groups and tabs', () => {
    const input = {
      type: 'split',
      id: 'x',
      direction: 'horizontal',
      sizes: [50, 50],
      first: group('x', [tab('tab-1'), tab('tab-1'), tab('')], 'tab-1'),
      second: { type: 'split', id: '', direction: 'vertical', sizes: [50, 50], first: group('tab-1', [tab('x')]), second: group('g', []) },
    }
    const out = validateLayout(input)
    const all = ids(out)
    expect(new Set(all).size).toBe(all.length)
    expect(all).toEqual(['x', 'tabGroup-1', 'tab-1', 'tab-2', 'tab-3', 'split-1', 'tabGroup-2', 'tab-4', 'g'])
    // The renamed duplicate group keeps its tab; the active tab stays the first occurrence.
    expect(out.type === 'split' && out.first.type === 'tabGroup' && out.first.activeTabId).toBe('tab-1')
  })

  it('never mints an id that appears later in the input', () => {
    const input = { type: 'split', id: '', direction: 'horizontal', sizes: [50, 50], first: group('g', []), second: group('split-1', []) }
    const all = ids(validateLayout(input))
    expect(all).toEqual(['split-2', 'g', 'split-1'])
  })

  it.each<[unknown, [number, number]]>([
    [[5, 95], [10, 90]],
    [[95, 5], [90, 10]],
    [[1, 3], [25, 75]],
    [[0, 0], [50, 50]],
    [[-1, 50], [50, 50]],
    [['30', 70], [50, 50]],
    [[30], [50, 50]],
    [null, [50, 50]],
  ])('repairs split sizes %j to %j', (sizes, want) => {
    const out = validateLayout({ type: 'split', id: 's', direction: 'horizontal', sizes, first: group('a', []), second: group('b', []) })
    expect(out.type === 'split' && out.sizes).toEqual(want)
  })

  it('repairs a dangling activeTabId to the first tab, or null when the group is empty', () => {
    expect(validateLayout(group('g', [tab('a'), tab('b')], 'zzz'))).toMatchObject({ activeTabId: 'a' })
    expect(validateLayout({ ...group('g', [], 'zzz') })).toMatchObject({ activeTabId: null })
    expect(validateLayout({ ...group('g', [tab('a')]), activeTabId: 7 })).toMatchObject({ activeTabId: 'a' })
  })

  it('collapses splits with a missing or invalid child and drops bad nodes and tabs', () => {
    const input = {
      type: 'split',
      id: 's1',
      direction: 'diagonal',
      sizes: [50, 50],
      first: { type: 'split', id: 's2', direction: 'vertical', sizes: [40, 60], first: 'junk', second: group('g1', [tab('a')]) },
      second: {
        type: 'tabGroup',
        id: 'g2',
        tabs: [tab('b'), { id: 'c', kind: '', targetId: 'x' }, { id: 'd', kind: 'node-editor' }, 'e', { id: 'f', kind: 'org.example.panel', targetId: 't' }, { id: 'h', kind: 'toString', targetId: 't' }, { id: 'i', kind: 'plugin-panel', targetId: 't' }],
        activeTabId: 'c',
        syncGroupId: 3,
      },
    }
    expect(validateLayout(input)).toEqual({
      type: 'split',
      id: 's1',
      direction: 'horizontal',
      sizes: [50, 50],
      first: group('g1', [tab('a')]),
      second: { type: 'tabGroup', id: 'g2', tabs: [tab('b'), { id: 'i', kind: 'plugin-panel', targetId: 't', title: '', pinned: false }], activeTabId: 'b', syncGroupId: null },
    })
    expect(validateLayout({ type: 'split', id: 's', first: null, second: null })).toMatchObject({ type: 'tabGroup', tabs: [] })
  })

  // Go counts nodes with the root at level 1 and refuses a node at level MAX_LAYOUT_DEPTH + 1
  // (LayoutNode.validate in session.go), so a path may hold MAX_LAYOUT_DEPTH - 1 splits.
  const chain = (splits: number): LayoutNode => {
    let node: LayoutNode = group('leaf', [tab('t')])
    for (let i = 0; i < splits; i++) {
      node = { type: 'split', id: `s${i}`, direction: 'horizontal', sizes: [50, 50], first: group(`g${i}`, []), second: node }
    }
    return node
  }
  const levels = (node: LayoutNode): number =>
    node.type === 'tabGroup' ? 1 : 1 + Math.max(levels(node.first), levels(node.second))

  it('keeps the deepest tree Go accepts unchanged', () => {
    const deepest = chain(MAX_LAYOUT_DEPTH - 1)
    expect(levels(deepest)).toBe(MAX_LAYOUT_DEPTH)
    expect(validateLayout(deepest)).toEqual(deepest)
  })

  it.each([MAX_LAYOUT_DEPTH, MAX_LAYOUT_DEPTH + 5])('cuts a chain of %i splits to the levels Go accepts', (splits) => {
    const out = validateLayout(chain(splits))
    // The split that is too deep is dropped and its parent collapses to the other pane.
    expect(levels(out)).toBe(MAX_LAYOUT_DEPTH - 1)
    expect(new Set(ids(out)).size).toBe(ids(out).length)
  })
})
