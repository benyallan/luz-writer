import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { nextTick } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport, type Transport } from '../../../bridge'
import type { NodeItem, ProjectManifest } from '../../../types/manifest'
import { useWorkspaceStore } from '../../../stores/workspace'
import { useLayoutStore } from '../../../stores/layout'
import { findGroup } from '../../../layout/ops'
import { wantsFocus } from '../../../layout/openChapter'
import ProjectTree, { countContent, locate, resolveMove } from '../ProjectTree.vue'
import TreeNodeItem from '../TreeNodeItem.vue'

function node(id: string, children: NodeItem[] = [], extra: Partial<NodeItem> = {}): NodeItem {
  return { id, title: `T ${id}`, slug: id, hasContent: true, excludeFromDefaultBuild: false, children, ...extra }
}

//  a            (content)
//  ├─ a1        (content)
//  └─ a2        (content, excluded)
//  g            (group)
//  └─ g1        (content)
//  b            (content)
function sampleTree(): NodeItem[] {
  return [
    node('a', [node('a1'), node('a2', [], { excludeFromDefaultBuild: true })]),
    node('g', [node('g1')], { hasContent: false, title: 'Group' }),
    node('b'),
  ]
}

function manifest(tree: NodeItem[]): ProjectManifest {
  return {
    schemaVersion: '1.0.0',
    projectId: 'p1',
    title: 'Book',
    authors: [],
    defaultLanguage: 'pt-BR',
    engineConfig: { defaultEngine: 'lualatex', preambleOptions: {}, customPreambleFile: null },
    tree,
    compositions: [],
    exportProfiles: [],
  }
}

class FakeTransport implements Transport {
  calls: [string, unknown[]][] = []
  results: Record<string, unknown> = {}
  private subs = new Map<string, Set<(p: unknown) => void>>()
  private seq = 0
  call<T>(method: string, args: unknown[]): Promise<T> {
    this.calls.push([method, args])
    return Promise.resolve(this.results[method] as T)
  }
  on(topic: string, cb: (p: unknown) => void): () => void {
    const set = this.subs.get(topic) ?? new Set()
    this.subs.set(topic, set)
    set.add(cb)
    return () => set.delete(cb)
  }
  emit(topic: string, payload: unknown): void {
    for (const cb of [...(this.subs.get(topic) ?? [])]) cb({ topic, seq: ++this.seq, payload })
  }
}

let t: FakeTransport
let w: VueWrapper | null = null

function mountTree(tree: NodeItem[] = sampleTree()): VueWrapper {
  const pinia = createPinia()
  setActivePinia(pinia)
  const store = useWorkspaceStore()
  t.emit('project:manifest-updated', manifest(tree))
  expect(store.isOpen).toBe(true)
  w = mount(ProjectTree, { global: { plugins: [pinia] }, attachTo: document.body })
  return w
}

function row(id: string) {
  return w!.get(`[data-node-id="${id}"] > [data-testid="luz-tree-row"]`)
}

function titles(): string[] {
  return w!.findAll('[data-testid="luz-tree-title"]').map((e) => e.text())
}

beforeEach(() => {
  t = new FakeTransport()
  setTransport(t)
})

afterEach(() => {
  w?.unmount()
  w = null
  setTransport(null)
})

describe('tree helpers', () => {
  it('locate finds a node with its parent and index', () => {
    expect(locate(sampleTree(), 'g1')).toMatchObject({ parentId: 'g', index: 0 })
    expect(locate(sampleTree(), 'b')).toMatchObject({ parentId: '', index: 2 })
    expect(locate(sampleTree(), 'nope')).toBeNull()
  })

  it('countContent counts content nodes in every subtree', () => {
    expect(countContent(sampleTree())).toBe(5)
  })

  it('resolveMove converts display slots into post-removal MoveNode indexes', () => {
    const tree = sampleTree()
    // a (root index 0) dropped before b (slot 2): after removal b is at 1.
    expect(resolveMove(tree, 'a', '', 2)).toEqual({ parentId: '', index: 1 })
    // b (root index 2) dropped before a (slot 0).
    expect(resolveMove(tree, 'b', '', 0)).toEqual({ parentId: '', index: 0 })
    // a dropped at the end of the root list.
    expect(resolveMove(tree, 'a', '', 3)).toEqual({ parentId: '', index: 2 })
    // a1 moved into g as last child.
    expect(resolveMove(tree, 'a1', 'g', 1)).toEqual({ parentId: 'g', index: 1 })
  })

  it('resolveMove rejects no-ops and moves into the own subtree', () => {
    const tree = sampleTree()
    expect(resolveMove(tree, 'a', '', 0)).toBeNull()
    expect(resolveMove(tree, 'a', '', 1)).toBeNull()
    expect(resolveMove(tree, 'a', 'a', 0)).toBeNull()
    expect(resolveMove(tree, 'a', 'a1', 0)).toBeNull()
    expect(resolveMove(tree, 'missing', '', 0)).toBeNull()
  })
})

describe('ProjectTree', () => {
  it('renders nested nodes in children order and dims excluded ones', () => {
    mountTree()
    expect(titles()).toEqual(['T a', 'T a1', 'T a2', 'Group', 'T g1', 'T b'])
    expect(row('a2').classes()).toContain('luz-tree-node__row--excluded')
    expect(row('a1').classes()).not.toContain('luz-tree-node__row--excluded')
  })

  it('follows project:manifest-updated', async () => {
    mountTree()
    t.emit('project:manifest-updated', manifest([node('x'), node('y')]))
    await flushPromises()
    expect(titles()).toEqual(['T x', 'T y'])
  })

  it('double-click or Enter on a content node opens a node-editor tab in the focused group', async () => {
    mountTree()
    const layout = useLayoutStore()
    await row('a1').trigger('dblclick')
    await row('b').trigger('keydown', { key: 'Enter' })
    const group = findGroup(layout.root, layout.focusedGroupId)
    expect(group?.tabs.map((tab) => [tab.kind, tab.targetId, tab.title])).toEqual([
      ['node-editor', 'a1', 'T a1'],
      ['node-editor', 'b', 'T b'],
    ])
    expect(group?.activeTabId).toBe(group?.tabs[1]?.id)
    // Opening again activates the existing tab instead of adding one.
    await row('a1').trigger('dblclick')
    expect(findGroup(layout.root, layout.focusedGroupId)?.tabs).toHaveLength(2)
  })

  it('one click opens a chapter; a double click or Enter asks for the cursor in its text too (LW-334)', async () => {
    mountTree()
    const layout = useLayoutStore()
    const active = () => findGroup(layout.root, layout.focusedGroupId)!.activeTabId!
    await row('a1').trigger('click')
    const tab = active()
    expect(findGroup(layout.root, layout.focusedGroupId)?.tabs.map((x) => x.targetId)).toEqual(['a1'])
    expect(wantsFocus(tab)).toBe(false)
    await row('a1').trigger('dblclick')
    expect(active()).toBe(tab)
    expect(wantsFocus(tab)).toBe(true)
    await row('b').trigger('keydown', { key: 'Enter' })
    expect(wantsFocus(active())).toBe(true)

    // A click on a group, or in the field of a name, opens nothing.
    await row('g').trigger('click')
    expect(titles()).toContain('T g1')
    await row('a').trigger('keydown', { key: 'F2' })
    await row('a').get('[data-testid="luz-tree-rename-input"]').trigger('click')
    expect(findGroup(layout.root, layout.focusedGroupId)?.tabs.map((x) => x.targetId)).toEqual(['a1', 'b'])
  })

  it('logical groups only expand and collapse', async () => {
    mountTree()
    const layout = useLayoutStore()
    await row('g').trigger('dblclick')
    expect(titles()).not.toContain('T g1')
    await row('g').trigger('keydown', { key: 'Enter' })
    expect(titles()).toContain('T g1')
    expect(layout.root.type === 'tabGroup' && layout.root.tabs).toEqual([])
    expect(t.calls).toEqual([])
  })

  it('the twisty collapses content nodes with children too', async () => {
    mountTree()
    await row('a').get('[data-testid="luz-tree-toggle"]').trigger('click')
    expect(titles()).toEqual(['T a', 'Group', 'T g1', 'T b'])
  })

  it('creates root chapters and groups, then starts renaming the new node', async () => {
    mountTree()
    t.results['ProjectBridge.CreateNode'] = node('new')
    await w!.get('[data-testid="luz-tree-new-chapter"]').trigger('click')
    await flushPromises()
    await w!.get('[data-testid="luz-tree-new-group"]').trigger('click')
    await flushPromises()
    expect(t.calls).toEqual([
      ['ProjectBridge.CreateNode', [{ parentId: '', title: 'Untitled', role: 'chapter', hasContent: true }]],
      ['ProjectBridge.CreateNode', [{ parentId: '', title: 'New group', role: '', hasContent: false }]],
    ])
    // The new node shows up through the event and opens in rename mode.
    t.emit('project:manifest-updated', manifest([...sampleTree(), node('new')]))
    await flushPromises()
    expect(w!.find('[data-node-id="new"] [data-testid="luz-tree-rename-input"]').exists()).toBe(true)
  })

  it('adds a content child under a node and expands a collapsed parent', async () => {
    mountTree()
    await row('g').trigger('dblclick') // collapse g
    t.results['ProjectBridge.CreateNode'] = node('g2')
    await row('g').get('[data-testid="luz-tree-add-child"]').trigger('click')
    await flushPromises()
    expect(t.calls).toEqual([
      ['ProjectBridge.CreateNode', [{ parentId: 'g', title: 'Untitled', role: 'section', hasContent: true }]],
    ])
    expect(titles()).toContain('T g1')
  })

  it('renames with F2 / Enter, cancels with Escape, and skips unchanged or empty titles', async () => {
    mountTree()
    await row('b').trigger('keydown', { key: 'F2' })
    const input = w!.get('[data-node-id="b"] [data-testid="luz-tree-rename-input"]')
    expect((input.element as HTMLInputElement).value).toBe('T b')
    await input.setValue('  Final chapter ')
    await input.trigger('keydown', { key: 'Enter' })
    expect(t.calls).toEqual([['ProjectBridge.RenameNode', ['b', 'Final chapter']]])

    await row('a').get('[data-testid="luz-tree-rename"]').trigger('click')
    const input2 = w!.get('[data-node-id="a"] [data-testid="luz-tree-rename-input"]')
    await input2.setValue('Ignored')
    await input2.trigger('keydown', { key: 'Escape' })
    expect(w!.find('[data-testid="luz-tree-rename-input"]').exists()).toBe(false)

    await row('a').trigger('keydown', { key: 'F2' })
    const input3 = w!.get('[data-node-id="a"] [data-testid="luz-tree-rename-input"]')
    await input3.setValue('   ')
    await input3.trigger('keydown', { key: 'Enter' })
    await row('a').trigger('keydown', { key: 'F2' })
    await w!.get('[data-node-id="a"] [data-testid="luz-tree-rename-input"]').trigger('keydown', { key: 'Enter' })
    expect(t.calls).toHaveLength(1)
  })

  it('deletes after a confirming second click (or Delete key twice)', async () => {
    mountTree()
    const del = row('a1').get('[data-testid="luz-tree-delete"]')
    await del.trigger('click')
    expect(t.calls).toEqual([])
    expect(del.text()).toBe('Delete?')
    await del.trigger('click')
    expect(t.calls).toEqual([['ProjectBridge.DeleteNode', ['a1']]])

    await row('b').trigger('keydown', { key: 'Delete' })
    await row('b').trigger('keydown', { key: 'Escape' })
    await row('b').trigger('keydown', { key: 'Delete' })
    expect(t.calls).toHaveLength(1)
    await row('b').trigger('keydown', { key: 'Delete' })
    expect(t.calls[1]).toEqual(['ProjectBridge.DeleteNode', ['b']])
  })

  it('disables delete when it would remove the last content node', async () => {
    mountTree([node('only'), node('grp', [], { hasContent: false })])
    const del = row('only').get('[data-testid="luz-tree-delete"]')
    expect(del.attributes('disabled')).toBeDefined()
    await row('only').trigger('keydown', { key: 'Delete' })
    await row('only').trigger('keydown', { key: 'Delete' })
    expect(t.calls).toEqual([])
    expect(row('grp').get('[data-testid="luz-tree-delete"]').attributes('disabled')).toBeUndefined()
  })

  it('disables delete on a group that holds every content node', () => {
    mountTree([node('g', [node('c1'), node('c2')], { hasContent: false })])
    expect(row('g').get('[data-testid="luz-tree-delete"]').attributes('disabled')).toBeDefined()
    expect(row('c1').get('[data-testid="luz-tree-delete"]').attributes('disabled')).toBeUndefined()
  })

  it('drag-move calls moveNode with the target parent and index', async () => {
    mountTree()
    // a1 onto the g row: last child of g.
    await row('a1').trigger('dragstart')
    await row('g').trigger('drop')
    // b before a (root slot 0).
    await row('b').trigger('dragstart')
    await w!.get('[data-node-id="a"] > [data-testid="luz-tree-drop-before"]').trigger('drop')
    // a to the end of the root list (slot 3 -> index 2 after removal).
    await row('a').trigger('dragstart')
    const ends = w!.findAll('[data-testid="luz-tree-drop-end"]')
    await ends[ends.length - 1]!.trigger('drop')
    expect(t.calls).toEqual([
      ['ProjectBridge.MoveNode', ['a1', 'g', 1]],
      ['ProjectBridge.MoveNode', ['b', '', 0]],
      ['ProjectBridge.MoveNode', ['a', '', 2]],
    ])
  })

  it('ignores drops into the own subtree and no-op drops', async () => {
    mountTree()
    await row('a').trigger('dragstart')
    await row('a1').trigger('drop')
    await row('a').trigger('dragstart')
    await w!.get('[data-node-id="g"] > [data-testid="luz-tree-drop-before"]').trigger('drop')
    await row('a').trigger('dragend')
    await row('b').trigger('drop')
    expect(t.calls).toEqual([])
  })

  it('keeps the drop-inside highlight while the pointer crosses child elements (LW-202)', async () => {
    mountTree()
    await row('a1').trigger('dragstart')
    const target = row('g')
    const child = target.get('.luz-tree-node__twisty')
    const lit = () => target.classes('luz-tree-node__row--drop')
    await target.trigger('dragenter')
    expect(lit()).toBe(true)
    // Into a child element: enter(child) then leave(row) from the row's point of view.
    await child.trigger('dragenter')
    await target.trigger('dragleave')
    expect(lit()).toBe(true)
    // Back from the child to the row (enter(row), then leave(child)), then out of the row.
    await target.trigger('dragenter')
    await child.trigger('dragleave')
    expect(lit()).toBe(true)
    await target.trigger('dragleave')
    expect(lit()).toBe(false)
    // A drop clears it, and the next drag starts from zero.
    await target.trigger('dragenter')
    await target.trigger('drop')
    expect(lit()).toBe(false)
    await target.trigger('dragenter')
    await target.trigger('dragleave')
    expect(lit()).toBe(false)
  })

  it('clears a highlight whose dragleave never came when the drag ends (LW-219)', async () => {
    mountTree()
    const target = row('g')
    const lit = () => target.classes('luz-tree-node__row--drop')
    await row('a1').trigger('dragstart')
    await target.trigger('dragenter')
    await row('a1').trigger('dragend')
    expect(lit()).toBe(false)
    // The count starts from zero again: one enter and one leave turn it off.
    await row('a1').trigger('dragstart')
    await target.trigger('dragenter')
    expect(lit()).toBe(true)
    await target.trigger('dragleave')
    expect(lit()).toBe(false)
  })

  it('lights no row while something other than a tree node is dragged (LW-301)', async () => {
    mountTree()
    const target = row('g')
    const lit = () => target.classes('luz-tree-node__row--drop')
    await target.trigger('dragenter')
    expect(lit()).toBe(false)
    // Still handled, so that the webview does not open a file dropped here.
    const over = new Event('dragover', { bubbles: true, cancelable: true })
    target.element.dispatchEvent(over)
    await nextTick()
    expect(lit()).toBe(false)
    expect(over.defaultPrevented).toBe(true)

    await row('a1').trigger('dragstart')
    await target.trigger('dragover')
    expect(lit()).toBe(true)
  })

  it('TreeNodeItem outside ProjectTree fails with a clear error (LW-202)', () => {
    const errors: unknown[] = []
    expect(() =>
      mount(TreeNodeItem, {
        props: { node: sampleTree()[0]!, parentId: '', index: 0, depth: 0 },
        global: { config: { errorHandler: (e) => { errors.push(e); throw e } } },
      }),
    ).toThrow('TreeNodeItem must be rendered inside ProjectTree')
  })

  it('has no hasContent toggle (G-04)', () => {
    mountTree()
    expect(w!.html()).not.toMatch(/hasContent|convert/i)
    expect(t.calls.some(([m]) => m === 'ProjectBridge.UpdateNodeMetadata')).toBe(false)
  })
})
