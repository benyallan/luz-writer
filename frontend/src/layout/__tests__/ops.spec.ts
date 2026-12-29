import { describe, expect, it } from 'vitest'
import {
  activateTab,
  allGroups,
  closeTab,
  defaultLayoutIdGenerator,
  dropEdgeAt,
  findGroup,
  moveTab,
  moveTabToEdge,
  nextGroupId,
  openTab,
  resize,
  setSyncGroup,
  setTabPinned,
  splitGroup,
  type LayoutIdGenerator,
} from '../ops'
import type { LayoutNode, SplitPaneNode, TabGroupNode, WorkspaceTab } from '../types'

// ---------------------------------------------------------------------------
// Fixtures
// ---------------------------------------------------------------------------

function deepFreeze<T>(value: T): T {
  if (value !== null && typeof value === 'object' && !Object.isFrozen(value)) {
    Object.freeze(value)
    for (const key of Object.keys(value)) {
      deepFreeze((value as Record<string, unknown>)[key])
    }
  }
  return value
}

function tab(id: string, targetId = `node-${id}`, kind: WorkspaceTab['kind'] = 'node-editor'): WorkspaceTab {
  return { id, kind, targetId, title: `Title ${id}`, pinned: false }
}

function group(id: string, tabs: WorkspaceTab[], activeTabId: string | null = tabs[0]?.id ?? null): TabGroupNode {
  return { type: 'tabGroup', id, tabs, activeTabId, syncGroupId: null }
}

function split(
  id: string,
  first: LayoutNode,
  second: LayoutNode,
  direction: SplitPaneNode['direction'] = 'horizontal',
  sizes: [number, number] = [50, 50],
): SplitPaneNode {
  return { type: 'split', id, direction, sizes, first, second }
}

/** Frozen single-group tree: g1 = [a, b, c], active b. */
function singleGroup(): LayoutNode {
  return deepFreeze(group('g1', [tab('a'), tab('b'), tab('c')], 'b'))
}

/**
 * Frozen three-group tree:
 *   s1 (horizontal)
 *   ├─ g1 [a, b] active a
 *   └─ s2 (vertical)
 *      ├─ g2 [c]  active c
 *      └─ g3 [d, e] active e
 */
function threeGroups(): LayoutNode {
  return deepFreeze(
    split(
      's1',
      group('g1', [tab('a'), tab('b')], 'a'),
      split('s2', group('g2', [tab('c')], 'c'), group('g3', [tab('d'), tab('e')], 'e'), 'vertical', [30, 70]),
    ),
  )
}

function asSplit(node: LayoutNode): SplitPaneNode {
  if (node.type !== 'split') throw new Error(`expected split, got ${node.type}`)
  return node
}

function asGroup(node: LayoutNode | null): TabGroupNode {
  if (node === null || node.type !== 'tabGroup') throw new Error('expected tab group')
  return node
}

function tabIds(node: LayoutNode | null): string[] {
  return asGroup(node).tabs.map((t) => t.id)
}

function sumsTo100(node: LayoutNode): boolean {
  if (node.type === 'tabGroup') return true
  const [a, b] = node.sizes
  return a + b === 100 && a >= 10 && a <= 90 && b >= 10 && b <= 90 && sumsTo100(node.first) && sumsTo100(node.second)
}

// ---------------------------------------------------------------------------
// Queries
// ---------------------------------------------------------------------------

describe('findGroup / allGroups / nextGroupId', () => {
  it('finds groups at any depth and returns null for unknown or split ids', () => {
    const root = threeGroups()
    expect(findGroup(root, 'g3')?.id).toBe('g3')
    expect(findGroup(root, 'g1')?.id).toBe('g1')
    expect(findGroup(root, 'missing')).toBeNull()
    expect(findGroup(root, 's2')).toBeNull()
  })

  it('lists groups in DFS order, first child before second', () => {
    expect(allGroups(threeGroups()).map((g) => g.id)).toEqual(['g1', 'g2', 'g3'])
    expect(allGroups(singleGroup()).map((g) => g.id)).toEqual(['g1'])
  })

  it('cycles through groups in DFS order and wraps around', () => {
    const root = threeGroups()
    expect(nextGroupId(root, 'g1')).toBe('g2')
    expect(nextGroupId(root, 'g2')).toBe('g3')
    expect(nextGroupId(root, 'g3')).toBe('g1')
  })

  it('returns the only group for a single-group tree and the first group for an unknown id', () => {
    expect(nextGroupId(singleGroup(), 'g1')).toBe('g1')
    expect(nextGroupId(threeGroups(), 'missing')).toBe('g1')
  })
})

// ---------------------------------------------------------------------------
// splitGroup
// ---------------------------------------------------------------------------

describe('splitGroup', () => {
  it('splits a tab group horizontally moving the tab and keeps sizes summing to 100', () => {
    const root = singleGroup()
    const result = asSplit(splitGroup(root, 'g1', 'horizontal', 'b', 'move'))

    expect(result.direction).toBe('horizontal')
    expect(result.sizes).toEqual([50, 50])
    expect(sumsTo100(result)).toBe(true)
    expect(result.first.id).toBe('g1')
    expect(tabIds(result.first)).toEqual(['a', 'c'])
    // Active tab b moved away: its right neighbour becomes active.
    expect(asGroup(result.first).activeTabId).toBe('c')

    const created = asGroup(result.second)
    expect(created.tabs).toEqual([tab('b')])
    expect(created.tabs[0]).toBe(asGroup(root).tabs[1])
    expect(created.activeTabId).toBe('b')
    expect(created.syncGroupId).toBeNull()
  })

  it('duplicates a tab vertically with a fresh id and leaves the source group untouched', () => {
    const root = singleGroup()
    const result = asSplit(splitGroup(root, 'g1', 'vertical', 'a', 'duplicate'))

    expect(result.direction).toBe('vertical')
    expect(result.first).toBe(root)
    const created = asGroup(result.second)
    expect(created.tabs).toHaveLength(1)
    expect(created.tabs[0]).toEqual({ ...tab('a'), id: 'tab-1' })
    expect(created.activeTabId).toBe('tab-1')
  })

  it('splits a nested group and reuses untouched subtrees by reference', () => {
    const root = asSplit(threeGroups())
    const result = asSplit(splitGroup(root, 'g3', 'horizontal', 'd', 'move'))

    expect(result.first).toBe(root.first)
    const s2 = asSplit(result.second)
    expect(s2.first).toBe(asSplit(root.second).first)
    const inner = asSplit(s2.second)
    expect(tabIds(inner.first)).toEqual(['e'])
    expect(asGroup(inner.first).activeTabId).toBe('e')
    expect(tabIds(inner.second)).toEqual(['d'])
    expect(allGroups(result).map((g) => g.id)).toEqual(['g1', 'g2', 'g3', 'tabGroup-1'])
  })

  it('generates deterministic default ids that never collide with existing ones', () => {
    const root = deepFreeze(split('split-1', group('tabGroup-1', [tab('tab-1')]), group('g2', [tab('x')])))
    const result = asSplit(splitGroup(root, 'g2', 'horizontal', 'x', 'duplicate'))
    const created = asSplit(result.second)
    expect(created.id).toBe('split-2')
    expect(created.second.id).toBe('tabGroup-2')
    expect(tabIds(created.second)).toEqual(['tab-2'])
    expect(splitGroup(root, 'g2', 'horizontal', 'x', 'duplicate')).toEqual(result)
  })

  it('uses an injected id generator', () => {
    const calls: string[] = []
    const gen: LayoutIdGenerator = (kind) => {
      calls.push(kind)
      return `custom-${kind}`
    }
    const result = asSplit(splitGroup(singleGroup(), 'g1', 'horizontal', 'c', 'duplicate', gen))
    expect(calls).toEqual(['split', 'tabGroup', 'tab'])
    expect(result.id).toBe('custom-split')
    expect(result.second.id).toBe('custom-tabGroup')
    expect(tabIds(result.second)).toEqual(['custom-tab'])
  })

  it('throws when the injected generator returns an id already in the tree', () => {
    const gen: LayoutIdGenerator = () => 'g1'
    expect(() => splitGroup(singleGroup(), 'g1', 'horizontal', 'a', 'move', gen)).toThrow(/already exists/)
  })

  it('is a no-op when moving the only tab of a group', () => {
    const root = deepFreeze(group('g1', [tab('a')]))
    expect(splitGroup(root, 'g1', 'horizontal', 'a', 'move')).toBe(root)
  })

  it('allows duplicating the only tab of a group', () => {
    const root = deepFreeze(group('g1', [tab('a')]))
    const result = asSplit(splitGroup(root, 'g1', 'horizontal', 'a', 'duplicate'))
    expect(result.first).toBe(root)
    expect(asGroup(result.second).tabs[0]?.targetId).toBe('node-a')
  })

  it('is a no-op for an unknown group, a split id or a tab outside the group', () => {
    const root = threeGroups()
    expect(splitGroup(root, 'missing', 'horizontal', 'a', 'move')).toBe(root)
    expect(splitGroup(root, 's1', 'horizontal', 'a', 'move')).toBe(root)
    expect(splitGroup(root, 'g1', 'horizontal', 'c', 'move')).toBe(root)
  })
})

// ---------------------------------------------------------------------------
// closeTab
// ---------------------------------------------------------------------------

describe('closeTab', () => {
  it('closes an inactive tab and keeps the active one', () => {
    const result = asGroup(closeTab(singleGroup(), 'g1', 'a'))
    expect(tabIds(result)).toEqual(['b', 'c'])
    expect(result.activeTabId).toBe('b')
  })

  it('activates the right neighbour when the active tab closes', () => {
    const result = asGroup(closeTab(singleGroup(), 'g1', 'b'))
    expect(tabIds(result)).toEqual(['a', 'c'])
    expect(result.activeTabId).toBe('c')
  })

  it('activates the left neighbour when the active last tab closes', () => {
    const root = deepFreeze(group('g1', [tab('a'), tab('b')], 'b'))
    expect(asGroup(closeTab(root, 'g1', 'b')).activeTabId).toBe('a')
  })

  it('collapses the parent split into the sibling when a group becomes empty', () => {
    const root = asSplit(threeGroups())
    const result = asSplit(closeTab(root, 'g2', 'c'))
    expect(result.id).toBe('s1')
    expect(result.first).toBe(root.first)
    // s2 is gone: g3 takes its place, same object.
    expect(result.second).toBe(asSplit(root.second).second)
    expect(allGroups(result).map((g) => g.id)).toEqual(['g1', 'g3'])
  })

  it('collapses the root split when one of its direct groups empties', () => {
    const root = deepFreeze(split('s1', group('g1', [tab('a')]), group('g2', [tab('b')])))
    const result = closeTab(root, 'g1', 'a')
    expect(result).toBe(asSplit(root).second)
  })

  it('never empties the root: the root group stays with no tabs', () => {
    const root = deepFreeze(group('g1', [tab('a')]))
    const result = asGroup(closeTab(root, 'g1', 'a'))
    expect(result.id).toBe('g1')
    expect(result.tabs).toEqual([])
    expect(result.activeTabId).toBeNull()
    expect(allGroups(result)).toHaveLength(1)
  })

  it('keeps at least one group after closing every tab of a multi-group tree', () => {
    let root: LayoutNode = threeGroups()
    for (const [g, t] of [
      ['g1', 'a'],
      ['g1', 'b'],
      ['g2', 'c'],
      ['g3', 'd'],
      ['g3', 'e'],
    ] as const) {
      root = closeTab(root, g, t)
    }
    expect(root.type).toBe('tabGroup')
    expect(asGroup(root).tabs).toEqual([])
  })

  it('is a no-op for an unknown group or tab', () => {
    const root = threeGroups()
    expect(closeTab(root, 'missing', 'a')).toBe(root)
    expect(closeTab(root, 'g1', 'missing')).toBe(root)
    expect(closeTab(root, 'g1', 'c')).toBe(root)
  })
})

// ---------------------------------------------------------------------------
// openTab
// ---------------------------------------------------------------------------

describe('openTab', () => {
  it('appends a new tab and activates it', () => {
    const result = asGroup(openTab(singleGroup(), 'g1', tab('d')))
    expect(tabIds(result)).toEqual(['a', 'b', 'c', 'd'])
    expect(result.activeTabId).toBe('d')
  })

  it('activates an existing tab with the same kind and targetId instead of duplicating', () => {
    const root = singleGroup()
    const result = asGroup(openTab(root, 'g1', tab('other-id', 'node-c')))
    expect(tabIds(result)).toEqual(['a', 'b', 'c'])
    expect(result.activeTabId).toBe('c')
    expect(result.tabs).toBe(asGroup(root).tabs)
  })

  it('returns the same tree when the matching tab is already active', () => {
    const root = singleGroup()
    expect(openTab(root, 'g1', tab('x', 'node-b'))).toBe(root)
  })

  it('treats the same targetId with a different kind as a distinct tab', () => {
    const result = asGroup(openTab(singleGroup(), 'g1', tab('p', 'node-a', 'plugin-panel')))
    expect(tabIds(result)).toEqual(['a', 'b', 'c', 'p'])
    expect(result.activeTabId).toBe('p')
  })

  it('dedupes per group only: the same target may be open in another group', () => {
    const root = threeGroups()
    const result = openTab(root, 'g2', tab('a2', 'node-a'))
    expect(tabIds(findGroup(result, 'g2'))).toEqual(['c', 'a2'])
    expect(findGroup(result, 'g1')).toBe(findGroup(root, 'g1'))
  })

  it('opens into an empty root group', () => {
    const root = deepFreeze(group('g1', [], null))
    const result = asGroup(openTab(root, 'g1', tab('a')))
    expect(tabIds(result)).toEqual(['a'])
    expect(result.activeTabId).toBe('a')
  })

  it('throws when the tab id is already used elsewhere in the tree', () => {
    expect(() => openTab(threeGroups(), 'g1', tab('c', 'node-new'))).toThrow(/already exists/)
  })

  it('is a no-op for an unknown group', () => {
    const root = threeGroups()
    expect(openTab(root, 'missing', tab('z'))).toBe(root)
  })
})

// ---------------------------------------------------------------------------
// moveTab
// ---------------------------------------------------------------------------

describe('moveTab', () => {
  it('moves a tab to another group at the given index and activates it', () => {
    const root = threeGroups()
    const result = moveTab(root, 'g1', 'g3', 'b', 1)
    expect(tabIds(findGroup(result, 'g1'))).toEqual(['a'])
    expect(findGroup(result, 'g1')?.activeTabId).toBe('a')
    expect(tabIds(findGroup(result, 'g3'))).toEqual(['d', 'b', 'e'])
    expect(findGroup(result, 'g3')?.activeTabId).toBe('b')
    expect(findGroup(result, 'g2')).toBe(findGroup(root, 'g2'))
  })

  it('reorders within the same group', () => {
    const result = asGroup(moveTab(singleGroup(), 'g1', 'g1', 'a', 2))
    expect(tabIds(result)).toEqual(['b', 'c', 'a'])
    expect(result.activeTabId).toBe('a')
  })

  it('returns the same tree when reordering the active tab onto its own position', () => {
    const root = singleGroup()
    expect(moveTab(root, 'g1', 'g1', 'b', 1)).toBe(root)
  })

  it('clamps out-of-range, negative, fractional and NaN indexes', () => {
    const root = threeGroups()
    expect(tabIds(findGroup(moveTab(root, 'g1', 'g3', 'a', 99), 'g3'))).toEqual(['d', 'e', 'a'])
    expect(tabIds(findGroup(moveTab(root, 'g1', 'g3', 'a', -5), 'g3'))).toEqual(['a', 'd', 'e'])
    expect(tabIds(findGroup(moveTab(root, 'g1', 'g3', 'a', 1.9), 'g3'))).toEqual(['d', 'a', 'e'])
    expect(tabIds(findGroup(moveTab(root, 'g1', 'g3', 'a', Number.NaN), 'g3'))).toEqual(['d', 'e', 'a'])
    expect(tabIds(moveTab(singleGroup(), 'g1', 'g1', 'a', Infinity))).toEqual(['b', 'c', 'a'])
  })

  it('collapses the source split when the moved tab was the last one in its group', () => {
    const root = threeGroups()
    const result = asSplit(moveTab(root, 'g2', 'g1', 'c', 0))
    expect(allGroups(result).map((g) => g.id)).toEqual(['g1', 'g3'])
    expect(tabIds(result.first)).toEqual(['c', 'a', 'b'])
    expect(result.second).toBe(findGroup(root, 'g3'))
  })

  it('collapses the root split when moving the last tab between its two groups', () => {
    const root = deepFreeze(split('s1', group('g1', [tab('a')]), group('g2', [tab('b')])))
    const result = asGroup(moveTab(root, 'g1', 'g2', 'a', 0))
    expect(result.id).toBe('g2')
    expect(tabIds(result)).toEqual(['a', 'b'])
  })

  it('activates the existing tab instead of duplicating when the target already shows it', () => {
    const root = deepFreeze(
      split('s1', group('g1', [tab('a'), tab('b')]), group('g2', [tab('a2', 'node-a'), tab('x')], 'x')),
    )
    const result = moveTab(root, 'g1', 'g2', 'a', 0)
    expect(tabIds(findGroup(result, 'g1'))).toEqual(['b'])
    expect(tabIds(findGroup(result, 'g2'))).toEqual(['a2', 'x'])
    expect(findGroup(result, 'g2')?.activeTabId).toBe('a2')
  })

  it('is a no-op for unknown groups or a tab outside the source group', () => {
    const root = threeGroups()
    expect(moveTab(root, 'missing', 'g1', 'a', 0)).toBe(root)
    expect(moveTab(root, 'g1', 'missing', 'a', 0)).toBe(root)
    expect(moveTab(root, 'g1', 'g2', 'c', 0)).toBe(root)
    expect(moveTab(root, 's1', 'g2', 'a', 0)).toBe(root)
  })
})

// ---------------------------------------------------------------------------
// resize
// ---------------------------------------------------------------------------

describe('resize', () => {
  it('sets valid sizes on a nested split and reuses untouched subtrees', () => {
    const root = asSplit(threeGroups())
    const result = asSplit(resize(root, 's2', [60, 40]))
    expect(asSplit(result.second).sizes).toEqual([60, 40])
    expect(result.sizes).toEqual([50, 50])
    expect(result.first).toBe(root.first)
  })

  it.each([
    { input: [5, 95], expected: [10, 90] },
    { input: [95, 5], expected: [90, 10] },
    { input: [0, 100], expected: [10, 90] },
    { input: [100, 0], expected: [90, 10] },
    { input: [10, 90], expected: [10, 90] },
    { input: [90, 10], expected: [90, 10] },
    { input: [1, 3], expected: [25, 75] },
    { input: [300, 100], expected: [75, 25] },
    { input: [33.333, 66.667], expected: [33.33, 66.67] },
    { input: [1, 2], expected: [33.33, 66.67] },
  ] as { input: [number, number]; expected: [number, number] }[])(
    'normalises $input to $expected (clamped 10..90, sum 100)',
    ({ input, expected }) => {
      const result = asSplit(resize(threeGroups(), 's1', input))
      expect(result.sizes).toEqual(expected)
      expect(sumsTo100(result)).toBe(true)
    },
  )

  it('always sums to exactly 100 and stays within 10..90 over a sweep of inputs', () => {
    const root = threeGroups()
    for (let a = 0; a <= 200; a += 0.37) {
      const result = asSplit(resize(root, 's1', [a, 200 - a]))
      expect(sumsTo100(result)).toBe(true)
    }
  })

  it.each([
    [Number.NaN, 50],
    [50, Infinity],
    [-10, 110],
    [0, 0],
  ] as [number, number][])('ignores invalid sizes [%s, %s]', (a, b) => {
    const root = threeGroups()
    expect(resize(root, 's1', [a, b])).toBe(root)
  })

  it('returns the same tree when sizes do not change', () => {
    const root = threeGroups()
    expect(resize(root, 's2', [30, 70])).toBe(root)
    expect(resize(root, 's2', [3, 7])).toBe(root)
  })

  it('is a no-op for an unknown split or a group id', () => {
    const root = threeGroups()
    expect(resize(root, 'missing', [40, 60])).toBe(root)
    expect(resize(root, 'g1', [40, 60])).toBe(root)
    const single = singleGroup()
    expect(resize(single, 'g1', [40, 60])).toBe(single)
  })
})

// ---------------------------------------------------------------------------
// Immutability and ids
// ---------------------------------------------------------------------------

describe('immutability', () => {
  it('never mutates a deep-frozen input across every operation', () => {
    const root = threeGroups()
    const snapshot = structuredClone(root)

    splitGroup(root, 'g1', 'horizontal', 'a', 'move')
    splitGroup(root, 'g3', 'vertical', 'e', 'duplicate')
    closeTab(root, 'g2', 'c')
    closeTab(root, 'g1', 'a')
    openTab(root, 'g1', tab('z'))
    openTab(root, 'g3', tab('y', 'node-d'))
    moveTab(root, 'g1', 'g3', 'a', 0)
    moveTab(root, 'g3', 'g3', 'e', 0)
    moveTab(root, 'g2', 'g1', 'c', 1)
    resize(root, 's1', [70, 30])
    allGroups(root)
    nextGroupId(root, 'g2')

    expect(root).toEqual(snapshot)
    expect(Object.isFrozen(asSplit(root).first)).toBe(true)
  })

  it('does not alias the tab object passed to openTab', () => {
    const input = tab('z')
    const result = asGroup(openTab(singleGroup(), 'g1', input))
    expect(result.tabs[3]).toEqual(input)
    expect(result.tabs[3]).not.toBe(input)
  })
})

describe('defaultLayoutIdGenerator', () => {
  it('returns the lowest free <kind>-<n>', () => {
    expect(defaultLayoutIdGenerator('tab', new Set())).toBe('tab-1')
    expect(defaultLayoutIdGenerator('split', new Set(['split-1', 'split-2', 'split-4']))).toBe('split-3')
    expect(defaultLayoutIdGenerator('tabGroup', new Set(['tab-1']))).toBe('tabGroup-1')
  })
})

// LW-191: tree edits the store used to do by hand.
describe('activateTab', () => {
  it('activates a tab, keeping other subtrees by reference', () => {
    const root = threeGroups()
    const next = activateTab(root, 'g1', 'b')
    expect(asGroup(findGroup(next, 'g1')).activeTabId).toBe('b')
    expect(asSplit(next).second).toBe(asSplit(root).second)
  })

  it('returns root when already active or ids are unknown', () => {
    const root = threeGroups()
    expect(activateTab(root, 'g1', 'a')).toBe(root)
    expect(activateTab(root, 'g1', 'zz')).toBe(root)
    expect(activateTab(root, 'nope', 'a')).toBe(root)
  })
})

describe('setSyncGroup (LW-097)', () => {
  it('sets and clears the sync group of one group only', () => {
    const root = threeGroups()
    const next = setSyncGroup(root, 'g3', 'A')
    expect(allGroups(next).map((g) => g.syncGroupId)).toEqual(allGroups(root).map((g) => (g.id === 'g3' ? 'A' : g.syncGroupId)))
    expect(asGroup(findGroup(setSyncGroup(next, 'g3', null), 'g3')).syncGroupId).toBeNull()
  })

  it('returns root when unchanged or the id is unknown', () => {
    const root = setSyncGroup(threeGroups(), 'g3', 'A')
    expect(setSyncGroup(root, 'g3', 'A')).toBe(root)
    expect(setSyncGroup(root, 'nope', 'A')).toBe(root)
  })
})

describe('setTabPinned', () => {
  it('sets the flag on one tab only', () => {
    const root = threeGroups()
    const next = setTabPinned(root, 'g3', 'd', true)
    expect(asGroup(findGroup(next, 'g3')).tabs.map((t) => t.pinned)).toEqual([true, false])
    expect(asSplit(next).first).toBe(asSplit(root).first)
    expect(setTabPinned(next, 'g3', 'd', false)).not.toBe(next)
  })

  it('returns root when unchanged or ids are unknown', () => {
    const root = threeGroups()
    expect(setTabPinned(root, 'g3', 'd', false)).toBe(root)
    expect(setTabPinned(root, 'g3', 'zz', true)).toBe(root)
    expect(setTabPinned(root, 'nope', 'd', true)).toBe(root)
  })
})

describe('dropEdgeAt', () => {
  const rect = { left: 100, top: 50, width: 400, height: 200 }

  it.each([
    [110, 150, 'left'],
    [490, 150, 'right'],
    [300, 60, 'top'],
    [300, 240, 'bottom'],
    [300, 150, null],
    [199, 150, 'left'],
    [200, 150, null],
  ] as const)('(%d, %d) -> %s', (x, y, want) => {
    expect(dropEdgeAt(rect, x, y)).toBe(want)
  })

  it('picks the nearest edge in a corner', () => {
    // 5% from the left, 10% from the top.
    expect(dropEdgeAt(rect, 120, 70)).toBe('left')
    // 10% from the left, 2.5% from the top.
    expect(dropEdgeAt(rect, 140, 55)).toBe('top')
  })

  it('is null for an empty rect or a point outside', () => {
    expect(dropEdgeAt({ left: 0, top: 0, width: 0, height: 0 }, 0, 0)).toBeNull()
    expect(dropEdgeAt(rect, 50, 150)).toBeNull()
  })
})

describe('moveTabToEdge', () => {
  it.each([
    ['left', 'horizontal', true],
    ['right', 'horizontal', false],
    ['top', 'vertical', true],
    ['bottom', 'vertical', false],
  ] as const)('across groups, %s makes a %s split', (edge, direction, newFirst) => {
    const root = threeGroups()
    const next = moveTabToEdge(root, 'g1', 'g3', 'b', edge)
    expect(asGroup(findGroup(next, 'g1')).tabs.map((t) => t.id)).toEqual(['a'])
    const s2 = asSplit(asSplit(asSplit(next).second))
    const inner = asSplit(s2.second)
    expect(inner.direction).toBe(direction)
    expect(inner.sizes).toEqual([50, 50])
    const created = asGroup(newFirst ? inner.first : inner.second)
    const target = asGroup(newFirst ? inner.second : inner.first)
    expect(created.tabs.map((t) => t.id)).toEqual(['b'])
    expect(created.activeTabId).toBe('b')
    expect(target.id).toBe('g3')
    expect(target.tabs.map((t) => t.id)).toEqual(['d', 'e'])
  })

  it('collapses the source group when its last tab leaves', () => {
    const root = threeGroups()
    const next = moveTabToEdge(root, 'g2', 'g1', 'c', 'right')
    expect(findGroup(next, 'g2')).toBeNull()
    const ids = allGroups(next).map((g) => g.id)
    expect(ids).toHaveLength(3)
    expect(ids).toContain('g3')
    const left = asSplit(asSplit(next).first)
    expect(asGroup(left.first).id).toBe('g1')
    expect(asGroup(left.second).tabs.map((t) => t.id)).toEqual(['c'])
  })

  it('splits within one group when it has more than one tab', () => {
    const root = singleGroup()
    const next = asSplit(moveTabToEdge(root, 'g1', 'g1', 'a', 'top'))
    expect(next.direction).toBe('vertical')
    expect(asGroup(next.first).tabs.map((t) => t.id)).toEqual(['a'])
    expect(asGroup(next.second).tabs.map((t) => t.id)).toEqual(['b', 'c'])
  })

  it('returns root for a group\'s only tab on its own edge, or unknown ids', () => {
    const root = threeGroups()
    expect(moveTabToEdge(root, 'g2', 'g2', 'c', 'left')).toBe(root)
    expect(moveTabToEdge(root, 'g1', 'nope', 'a', 'left')).toBe(root)
    expect(moveTabToEdge(root, 'nope', 'g1', 'a', 'left')).toBe(root)
    expect(moveTabToEdge(root, 'g1', 'g3', 'zz', 'left')).toBe(root)
  })

  it('mints ids not already in the tree', () => {
    const root = threeGroups()
    const next = moveTabToEdge(root, 'g1', 'g3', 'b', 'right')
    const ids = allGroups(next).map((g) => g.id)
    expect(new Set(ids).size).toBe(ids.length)
  })
})
