import { beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { allGroups, findGroup } from '../../../layout/ops'
import type { LayoutNode, WorkspaceTab } from '../../../layout/types'
import { DEFAULT_GROUP_ID, useLayoutStore } from '../../../stores/layout'

function tab(id: string, kind: WorkspaceTab['kind'] = 'node-editor'): WorkspaceTab {
  return { id, kind, targetId: `target-${id}`, title: `Tab ${id}`, pinned: false }
}

const twoGroups: LayoutNode = {
  type: 'split',
  id: 'split-1',
  direction: 'horizontal',
  sizes: [50, 50],
  first: { type: 'tabGroup', id: 'g1', tabs: [tab('a'), tab('b')], activeTabId: 'a', syncGroupId: null },
  second: { type: 'tabGroup', id: 'g2', tabs: [tab('c')], activeTabId: 'c', syncGroupId: null },
}

describe('useLayoutStore', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('starts with one empty focused group and nothing maximized', () => {
    const store = useLayoutStore()
    expect(store.root).toEqual({
      type: 'tabGroup',
      id: DEFAULT_GROUP_ID,
      tabs: [],
      activeTabId: null,
      syncGroupId: null,
    })
    expect(store.focusedGroupId).toBe(DEFAULT_GROUP_ID)
    expect(store.maximizedGroupId).toBeNull()
  })

  it('opens tabs in the focused group by default', () => {
    const store = useLayoutStore()
    store.open(tab('a'))
    store.open(tab('b'))
    const group = findGroup(store.root, DEFAULT_GROUP_ID)
    expect(group?.tabs.map((t) => t.id)).toEqual(['a', 'b'])
    expect(group?.activeTabId).toBe('b')
  })

  it('falls back to the first group when opening into an unknown group', () => {
    const store = useLayoutStore()
    store.open(tab('a'), 'missing')
    expect(findGroup(store.root, DEFAULT_GROUP_ID)?.tabs).toHaveLength(1)
    expect(store.focusedGroupId).toBe(DEFAULT_GROUP_ID)
  })

  it('splits a group and focuses the new group', () => {
    const store = useLayoutStore()
    store.open(tab('a'))
    store.open(tab('b'))
    store.split(DEFAULT_GROUP_ID, 'horizontal', 'b', 'move')
    expect(store.root.type).toBe('split')
    const groups = allGroups(store.root)
    expect(groups.map((g) => g.tabs.map((t) => t.id))).toEqual([['a'], ['b']])
    expect(store.focusedGroupId).toBe(groups[1]?.id)
  })

  it('duplicates a tab into a new group', () => {
    const store = useLayoutStore()
    store.open(tab('a'))
    store.split(DEFAULT_GROUP_ID, 'vertical', 'a', 'duplicate')
    expect(store.root.type === 'split' && store.root.direction).toBe('vertical')
    const groups = allGroups(store.root)
    expect(groups).toHaveLength(2)
    expect(groups[1]?.tabs[0]?.targetId).toBe('target-a')
    expect(groups[1]?.tabs[0]?.id).not.toBe('a')
  })

  it('closing the last tab of a non-root group collapses it and repairs focus and maximize', () => {
    const store = useLayoutStore()
    store.setRoot(twoGroups)
    store.toggleMaximize('g2')
    expect(store.focusedGroupId).toBe('g2')
    expect(store.maximizedGroupId).toBe('g2')
    store.close('g2', 'c')
    expect(store.root.id).toBe('g1')
    expect(store.focusedGroupId).toBe('g1')
    expect(store.maximizedGroupId).toBeNull()
  })

  it('moves tabs between groups and focuses the target', () => {
    const store = useLayoutStore()
    store.setRoot(twoGroups)
    store.move('g1', 'g2', 'a', 0)
    expect(findGroup(store.root, 'g2')?.tabs.map((t) => t.id)).toEqual(['a', 'c'])
    expect(findGroup(store.root, 'g1')?.tabs.map((t) => t.id)).toEqual(['b'])
    expect(store.focusedGroupId).toBe('g2')
  })

  it('resizes a split with the ops.ts normalisation', () => {
    const store = useLayoutStore()
    store.setRoot(twoGroups)
    store.resize('split-1', [95, 5])
    expect(store.root.type === 'split' && store.root.sizes).toEqual([90, 10])
  })

  it('activates and pins tabs without touching other subtrees', () => {
    const store = useLayoutStore()
    store.setRoot(twoGroups)
    const before = store.root.type === 'split' ? store.root.second : null
    store.activate('g1', 'b')
    store.togglePin('g1', 'b')
    const g1 = findGroup(store.root, 'g1')
    expect(g1?.activeTabId).toBe('b')
    expect(g1?.tabs.find((t) => t.id === 'b')?.pinned).toBe(true)
    expect(store.root.type === 'split' && store.root.second).toBe(before)
    store.togglePin('g1', 'b')
    expect(findGroup(store.root, 'g1')?.tabs.find((t) => t.id === 'b')?.pinned).toBe(false)
  })

  it('cycles focus and keeps maximize on the focused group', () => {
    const store = useLayoutStore()
    store.setRoot(twoGroups)
    store.focus('g1')
    store.toggleMaximize()
    expect(store.maximizedGroupId).toBe('g1')
    store.focusNext()
    expect(store.focusedGroupId).toBe('g2')
    expect(store.maximizedGroupId).toBe('g2')
    store.toggleMaximize('g2')
    expect(store.maximizedGroupId).toBeNull()
  })

  it('ignores unknown ids', () => {
    const store = useLayoutStore()
    store.setRoot(twoGroups)
    const before = store.root
    store.close('nope', 'a')
    store.activate('g1', 'nope')
    store.togglePin('nope', 'a')
    store.resize('nope', [30, 70])
    store.focus('nope')
    store.toggleMaximize('nope')
    expect(store.root).toBe(before)
    expect(store.maximizedGroupId).toBeNull()
  })
})

// LW-108: a tree restored from .luz-workspace.json is repaired before any op runs on it.
describe('useLayoutStore.setRoot repairs restored trees', () => {
  beforeEach(() => setActivePinia(createPinia()))

  it('renames a duplicate group id so ops target the right group', () => {
    const store = useLayoutStore()
    const dupe: unknown = {
      type: 'split',
      id: 'split-1',
      direction: 'horizontal',
      sizes: [5, 95],
      first: { type: 'tabGroup', id: 'g', tabs: [{ id: 't1', kind: 'node-editor', targetId: 'n1', title: 'One', pinned: false }], activeTabId: 'gone', syncGroupId: null },
      second: { type: 'tabGroup', id: 'g', tabs: [{ id: 't2', kind: 'node-editor', targetId: 'n2', title: 'Two', pinned: false }], activeTabId: 't2', syncGroupId: null },
    }
    store.setRoot(dupe)
    const groups = allGroups(store.root)
    expect(groups.map((g) => g.id)).toEqual(['g', 'tabGroup-1'])
    expect(groups[0]?.activeTabId).toBe('t1')
    expect(store.root.type === 'split' && store.root.sizes).toEqual([10, 90])

    store.close('tabGroup-1', 't2')
    expect(findGroup(store.root, 'g')?.tabs.map((t) => t.id)).toEqual(['t1'])
  })

  it('falls back to one empty group for unusable input', () => {
    const store = useLayoutStore()
    store.setRoot('not a tree')
    expect(store.root).toEqual({ type: 'tabGroup', id: 'tabGroup-1', tabs: [], activeTabId: null, syncGroupId: null })
    expect(store.focusedGroupId).toBe('tabGroup-1')
  })
})
