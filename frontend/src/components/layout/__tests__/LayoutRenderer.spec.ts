import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { defineComponent, h, nextTick, type PropType } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia, type Pinia } from 'pinia'
import { findGroup } from '../../../layout/ops'
import type { LayoutNode, WorkspaceTab } from '../../../layout/types'
import { useLayoutStore } from '../../../stores/layout'
import LayoutRenderer from '../LayoutRenderer.vue'
import TabGroup from '../TabGroup.vue'
import { POP_OUT, clearTabKinds, registerTabKind } from '../tabRegistry'

function tab(id: string, kind: WorkspaceTab['kind'] = 'node-editor'): WorkspaceTab {
  return { id, kind, targetId: `target-${id}`, title: `Tab ${id}`, pinned: false }
}

// Nested fixture: g1 | (g2 / g3)
function fixture(): LayoutNode {
  return {
    type: 'split',
    id: 'split-outer',
    direction: 'horizontal',
    sizes: [30, 70],
    first: { type: 'tabGroup', id: 'g1', tabs: [tab('a'), tab('b')], activeTabId: 'a', syncGroupId: null },
    second: {
      type: 'split',
      id: 'split-inner',
      direction: 'vertical',
      sizes: [50, 50],
      first: { type: 'tabGroup', id: 'g2', tabs: [tab('c', 'plugin-panel')], activeTabId: 'c', syncGroupId: null },
      second: { type: 'tabGroup', id: 'g3', tabs: [], activeTabId: null, syncGroupId: null },
    },
  }
}

const EditorStub = defineComponent({
  props: {
    tab: { type: Object as PropType<WorkspaceTab>, required: true },
    groupId: { type: String, required: true },
  },
  setup(props) {
    return () => h('div', { 'data-testid': 'editor-stub' }, `${props.groupId}:${props.tab.targetId}`)
  },
})

let pinia: Pinia
let wrapper: VueWrapper | null = null

async function render(root: LayoutNode = fixture()): Promise<VueWrapper> {
  useLayoutStore().setRoot(root)
  wrapper = mount(LayoutRenderer, { global: { plugins: [pinia] }, attachTo: document.body })
  // Reka's SplitterGroup computes its first layout in a deferred watcher.
  await flushPromises()
  return wrapper
}

/** Minimal DataTransfer stand-in (jsdom has none). */
class FakeDataTransfer {
  private data = new Map<string, string>()
  dropEffect = 'none'
  effectAllowed = 'all'
  get types(): string[] {
    return [...this.data.keys()]
  }
  setData(type: string, value: string): void {
    this.data.set(type, value)
  }
  getData(type: string): string {
    return this.data.get(type) ?? ''
  }
}

function tabEl(w: VueWrapper, id: string) {
  return w.get(`[data-tab-id="${id}"]`)
}

function groupEl(w: VueWrapper, id: string) {
  return w.get(`[data-group-id="${id}"]`)
}

async function openMenu(w: VueWrapper, tabId: string): Promise<void> {
  await tabEl(w, tabId).trigger('contextmenu', { clientX: 10, clientY: 10 })
  await flushPromises()
}

async function selectMenuItem(action: string): Promise<void> {
  const item = document.body.querySelector<HTMLElement>(`[data-testid="luz-tab-menu"] [data-action="${action}"]`)
  expect(item, `menu item ${action}`).not.toBeNull()
  item?.click()
  await flushPromises()
}

beforeEach(() => {
  pinia = createPinia()
  setActivePinia(pinia)
  clearTabKinds()
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  document.body.innerHTML = ''
})

describe('LayoutRenderer', () => {
  it('renders nested splits and tab groups from a fixture tree', async () => {
    const w = await render()
    const splits = w.findAll('[data-testid="luz-split"]')
    expect(splits.map((s) => s.attributes('data-split-id'))).toEqual(['split-outer', 'split-inner'])
    expect(splits.map((s) => s.attributes('data-orientation'))).toEqual(['horizontal', 'vertical'])
    expect(w.findAll('[data-testid="luz-tabgroup"]').map((g) => g.attributes('data-group-id'))).toEqual([
      'g1',
      'g2',
      'g3',
    ])
    expect(w.findAll('[data-testid="luz-splitter"]')).toHaveLength(2)
    expect(groupEl(w, 'g1').findAll('[data-testid="luz-tab"]').map((t) => t.text())).toEqual([
      expect.stringContaining('Tab a'),
      expect.stringContaining('Tab b'),
    ])
    expect(groupEl(w, 'g3').find('[data-testid="luz-tabgroup-empty"]').exists()).toBe(true)
  })

  it('an empty pane says how to open a chapter, where there is a list of them (LW-334)', () => {
    const group = { type: 'tabGroup' as const, id: 'g', tabs: [], activeTabId: null, syncGroupId: null }
    const text = (provide: Record<symbol, unknown>) => {
      const w = mount(TabGroup, { props: { group }, global: { plugins: [createPinia()], provide } })
      const shown = w.get('[data-testid="luz-tabgroup-empty"]').text()
      w.unmount()
      return shown
    }
    expect(text({ [POP_OUT as symbol]: () => {} })).toBe('No open tabs. Click a chapter in the side panel to open it.')
    expect(text({})).toBe('No open tabs.')
  })

  it('mounts the registered component for the active tab kind', async () => {
    registerTabKind('node-editor', EditorStub)
    const w = await render()
    expect(groupEl(w, 'g1').get('[data-testid="editor-stub"]').text()).toBe('g1:target-a')
  })

  it('renders a placeholder for an unregistered tab kind without throwing', async () => {
    registerTabKind('node-editor', EditorStub)
    const w = await render()
    const g2 = groupEl(w, 'g2')
    expect(g2.find('[data-testid="editor-stub"]').exists()).toBe(false)
    expect(g2.get('[data-testid="luz-tab-placeholder"]').text()).toContain('plugin-panel')
  })

  it('drops a tab of a kind outside the contract union (D-49)', async () => {
    const bogus = { ...tab('x'), kind: 'made-up' } as unknown as WorkspaceTab
    const w = await render({ type: 'tabGroup', id: 'g1', tabs: [bogus], activeTabId: 'x', syncGroupId: null })
    expect(w.find('[data-testid="luz-tab-placeholder"]').exists()).toBe(false)
    expect(findGroup(useLayoutStore().root, 'g1')?.tabs).toEqual([])
  })

  it('activates a tab on click and closes it from its close button', async () => {
    registerTabKind('node-editor', EditorStub)
    const w = await render()
    await tabEl(w, 'b').trigger('click')
    expect(groupEl(w, 'g1').get('[data-testid="editor-stub"]').text()).toBe('g1:target-b')
    await tabEl(w, 'b').get('[data-testid="luz-tab-close"]').trigger('click')
    expect(findGroup(useLayoutStore().root, 'g1')?.tabs.map((t) => t.id)).toEqual(['a'])
  })

  it('splits right from the tab context menu (move)', async () => {
    const w = await render()
    await openMenu(w, 'b')
    await selectMenuItem('split-horizontal-move')
    const store = useLayoutStore()
    expect(findGroup(store.root, 'g1')?.tabs.map((t) => t.id)).toEqual(['a'])
    const outer = store.root.type === 'split' ? store.root.first : null
    expect(outer?.type === 'split' && outer.direction).toBe('horizontal')
    expect(store.focusedGroupId).not.toBe('g1')
    expect(findGroup(store.root, store.focusedGroupId)?.tabs.map((t) => t.id)).toEqual(['b'])
    await nextTick()
    expect(w.findAll('[data-testid="luz-tabgroup"]')).toHaveLength(4)
  })

  it('splits down from the tab context menu (duplicate)', async () => {
    const w = await render()
    await openMenu(w, 'a')
    await selectMenuItem('split-vertical-duplicate')
    const store = useLayoutStore()
    expect(findGroup(store.root, 'g1')?.tabs.map((t) => t.id)).toEqual(['a', 'b'])
    const created = findGroup(store.root, store.focusedGroupId)
    expect(created?.tabs[0]?.targetId).toBe('target-a')
    const outer = store.root.type === 'split' ? store.root.first : null
    expect(outer?.type === 'split' && outer.direction).toBe('vertical')
  })

  it('disables split-move for a group with a single tab', async () => {
    const w = await render()
    await openMenu(w, 'c')
    const item = document.body.querySelector('[data-action="split-horizontal-move"]')
    expect(item?.hasAttribute('data-disabled')).toBe(true)
  })

  it('pins and closes from the tab context menu', async () => {
    const w = await render()
    await openMenu(w, 'a')
    await selectMenuItem('pin')
    const store = useLayoutStore()
    expect(findGroup(store.root, 'g1')?.tabs.find((t) => t.id === 'a')?.pinned).toBe(true)
    expect(tabEl(w, 'a').find('[data-testid="luz-tab-close"]').exists()).toBe(false)

    await openMenu(w, 'a')
    await selectMenuItem('close')
    expect(findGroup(store.root, 'g1')?.tabs.map((t) => t.id)).toEqual(['b'])
  })

  it('drags a tab onto another group', async () => {
    const w = await render()
    const dataTransfer = new FakeDataTransfer()
    await tabEl(w, 'a').trigger('dragstart', { dataTransfer })
    await tabEl(w, 'c').trigger('dragover', { dataTransfer })
    await tabEl(w, 'c').trigger('drop', { dataTransfer })
    const store = useLayoutStore()
    expect(findGroup(store.root, 'g2')?.tabs.map((t) => t.id)).toEqual(['a', 'c'])
    expect(findGroup(store.root, 'g1')?.tabs.map((t) => t.id)).toEqual(['b'])
    expect(store.focusedGroupId).toBe('g2')
  })

  it('drops onto an empty group body and reorders within a strip', async () => {
    const w = await render()
    const store = useLayoutStore()

    const toEmpty = new FakeDataTransfer()
    await tabEl(w, 'b').trigger('dragstart', { dataTransfer: toEmpty })
    await groupEl(w, 'g3').get('[data-testid="luz-tabpanel"]').trigger('drop', { dataTransfer: toEmpty })
    expect(findGroup(store.root, 'g3')?.tabs.map((t) => t.id)).toEqual(['b'])

    store.open(tab('d'), 'g3')
    await nextTick()
    const reorder = new FakeDataTransfer()
    await tabEl(w, 'd').trigger('dragstart', { dataTransfer: reorder })
    await tabEl(w, 'b').trigger('drop', { dataTransfer: reorder })
    expect(findGroup(store.root, 'g3')?.tabs.map((t) => t.id)).toEqual(['d', 'b'])
  })

  // LW-191: dropping near an edge of a group's body splits it on that side.
  it('drops a tab on a group edge to split it, highlighting the zone while dragging', async () => {
    const w = await render()
    const store = useLayoutStore()
    const body = groupEl(w, 'g2').get('[data-testid="luz-tabpanel"]')
    // jsdom computes no layout: give the body a box.
    body.element.getBoundingClientRect = () =>
      ({ left: 0, top: 0, width: 200, height: 100, right: 200, bottom: 100, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
    const dataTransfer = new FakeDataTransfer()
    await tabEl(w, 'a').trigger('dragstart', { dataTransfer })

    await body.trigger('dragover', { dataTransfer, clientX: 190, clientY: 50 })
    expect(groupEl(w, 'g2').get('[data-testid="luz-dropzone"]').attributes('data-edge')).toBe('right')
    await body.trigger('dragover', { dataTransfer, clientX: 100, clientY: 50 })
    expect(groupEl(w, 'g2').find('[data-testid="luz-dropzone"]').exists()).toBe(false)
    await body.trigger('dragover', { dataTransfer, clientX: 190, clientY: 50 })

    await body.trigger('drop', { dataTransfer, clientX: 190, clientY: 50 })
    expect(findGroup(store.root, 'g1')?.tabs.map((t) => t.id)).toEqual(['b'])
    expect(findGroup(store.root, 'g2')?.tabs.map((t) => t.id)).toEqual(['c'])
    const created = findGroup(store.root, store.focusedGroupId)
    expect(created?.id).not.toBe('g2')
    expect(created?.tabs.map((t) => t.id)).toEqual(['a'])
    await nextTick()
    expect(w.find('[data-testid="luz-dropzone"]').exists()).toBe(false)
  })

  it("shows no edge highlight for a group's only tab over its own edge (LW-231)", async () => {
    const w = await render()
    const rect = () =>
      ({ left: 0, top: 0, width: 200, height: 100, right: 200, bottom: 100, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
    const over = async (group: string, dataTransfer: FakeDataTransfer) => {
      const body = groupEl(w, group).get('[data-testid="luz-tabpanel"]')
      body.element.getBoundingClientRect = rect
      await body.trigger('dragover', { dataTransfer, clientX: 190, clientY: 50 })
      return groupEl(w, group).find('[data-testid="luz-dropzone"]').exists()
    }
    const only = new FakeDataTransfer()
    await tabEl(w, 'c').trigger('dragstart', { dataTransfer: only })
    expect(await over('g2', only)).toBe(false)
    expect(await over('g1', only)).toBe(true)
    await tabEl(w, 'c').trigger('dragend', { dataTransfer: only })

    const oneOfTwo = new FakeDataTransfer()
    await tabEl(w, 'a').trigger('dragstart', { dataTransfer: oneOfTwo })
    expect(await over('g1', oneOfTwo)).toBe(true)
    expect(await over('g2', oneOfTwo)).toBe(true)
  })

  it('keeps the edge highlight out of the scrolling body (LW-231)', async () => {
    const w = await render()
    const dataTransfer = new FakeDataTransfer()
    await tabEl(w, 'a').trigger('dragstart', { dataTransfer })
    const body = groupEl(w, 'g2').get('[data-testid="luz-tabpanel"]')
    body.element.getBoundingClientRect = () =>
      ({ left: 0, top: 0, width: 200, height: 100, right: 200, bottom: 100, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
    await body.trigger('dragover', { dataTransfer, clientX: 190, clientY: 50 })
    const zone = groupEl(w, 'g2').get('[data-testid="luz-dropzone"]')
    expect(body.element.contains(zone.element)).toBe(false)
    expect(zone.element.parentElement).toBe(body.element.parentElement)
    // The drag ends elsewhere, without a dragleave: the highlight goes.
    await tabEl(w, 'a').trigger('dragend', { dataTransfer })
    expect(groupEl(w, 'g2').find('[data-testid="luz-dropzone"]').exists()).toBe(false)
  })

  it('drops on the centre of a group body to append, as before', async () => {
    const w = await render()
    const store = useLayoutStore()
    const body = groupEl(w, 'g2').get('[data-testid="luz-tabpanel"]')
    body.element.getBoundingClientRect = () =>
      ({ left: 0, top: 0, width: 200, height: 100, right: 200, bottom: 100, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
    const dataTransfer = new FakeDataTransfer()
    await tabEl(w, 'a').trigger('dragstart', { dataTransfer })
    await body.trigger('drop', { dataTransfer, clientX: 100, clientY: 50 })
    expect(findGroup(store.root, 'g2')?.tabs.map((t) => t.id)).toEqual(['c', 'a'])
  })

  it('ignores drops without a tab payload', async () => {
    const w = await render()
    const before = useLayoutStore().root
    const dataTransfer = new FakeDataTransfer()
    dataTransfer.setData('text/plain', 'hello')
    await tabEl(w, 'c').trigger('drop', { dataTransfer })
    expect(useLayoutStore().root).toBe(before)
  })

  it('resizes a split from the splitter keyboard handle', async () => {
    const w = await render()
    const handle = w.findAll('[data-testid="luz-splitter"]')[0]
    expect(handle).toBeDefined()
    await handle?.trigger('keydown', { key: 'ArrowRight' })
    await flushPromises()
    const root = useLayoutStore().root
    expect(root.type === 'split' && root.sizes).toEqual([35, 65])
  })

  it('pushes store size changes back into the panels', async () => {
    const w = await render()
    useLayoutStore().resize('split-outer', [60, 40])
    await flushPromises()
    const pane = w.get('[data-testid="luz-split"]').element.querySelector<HTMLElement>('[data-panel]')
    expect(pane?.style.flex ?? pane?.getAttribute('style')).toContain('60')
  })

  it('renders only the maximized group and restores the full layout', async () => {
    const w = await render()
    await groupEl(w, 'g2').get('[data-testid="luz-maximize"]').trigger('click')
    expect(w.findAll('[data-testid="luz-tabgroup"]').map((g) => g.attributes('data-group-id'))).toEqual(['g2'])
    expect(w.find('[data-testid="luz-split"]').exists()).toBe(false)
    await groupEl(w, 'g2').get('[data-testid="luz-maximize"]').trigger('click')
    expect(w.findAll('[data-testid="luz-tabgroup"]')).toHaveLength(3)
  })

  it('focuses the group that Tab brings the keyboard into (LW-330)', async () => {
    const w = await render()
    await groupEl(w, 'g2').get('[role="tab"]').trigger('keyup', { key: 'Tab' })
    expect(useLayoutStore().focusedGroupId).toBe('g2')
    await groupEl(w, 'g1').get('[role="tab"]').trigger('keyup', { key: 'a' })
    expect(useLayoutStore().focusedGroupId).toBe('g2')
  })

  it('chooses the sync group of a pane, while there is more than one pane (LW-097)', async () => {
    const w = await render()
    const select = () => groupEl(w, 'g1').get<HTMLSelectElement>('[data-testid="luz-sync-group"]')
    const own = () => findGroup(useLayoutStore().root, 'g1')?.syncGroupId
    expect(select().element.value).toBe('')
    await select().setValue('B')
    expect(own()).toBe('B')
    await select().setValue('')
    expect(own()).toBeNull()

    const one = { type: 'tabGroup', id: 'g1', tabs: [], activeTabId: null, syncGroupId: null }
    useLayoutStore().setRoot(one)
    await flushPromises()
    expect(w.find('[data-testid="luz-sync-group"]').exists()).toBe(false)
    useLayoutStore().setRoot({ ...one, syncGroupId: 'poem' }) // from a file: it can be cleared
    await flushPromises()
    expect(select().element.value).toBe('poem')
  })

  it('focuses a group on mousedown', async () => {
    const w = await render()
    await groupEl(w, 'g3').trigger('mousedown')
    expect(useLayoutStore().focusedGroupId).toBe('g3')
    expect(groupEl(w, 'g3').classes()).toContain('luz-tabgroup--focused')
  })
})
