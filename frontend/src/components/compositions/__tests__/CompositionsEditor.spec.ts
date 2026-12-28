import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type DOMWrapper, type VueWrapper } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport, type Transport } from '../../../bridge'
import type { BuildComposition, NodeItem, ProjectManifest } from '../../../types/manifest'
import { useWorkspaceStore } from '../../../stores/workspace'
import CompositionsEditor from '../CompositionsEditor.vue'

function node(id: string, children: NodeItem[] = []): NodeItem {
  return { id, title: `Node ${id}`, slug: id, role: 'chapter', hasContent: true, excludeFromDefaultBuild: false, children } as NodeItem
}

const ALL: BuildComposition = {
  id: '01JALL00000000000000000000',
  name: 'Whole book',
  mode: 'merged',
  selection: { strategy: 'all', nodeIds: [], respectExcludeFlag: true },
}

function manifest(compositions: BuildComposition[] = [ALL]): ProjectManifest {
  return {
    schemaVersion: '1.0.0',
    projectId: 'p1',
    title: 'Book',
    authors: [],
    tree: [node('a', [node('a1')]), node('b')],
    compositions,
    exportProfiles: [],
  } as unknown as ProjectManifest
}

class FakeTransport implements Transport {
  calls: [string, unknown[]][] = []
  fail: unknown = null
  call<T>(method: string, args: unknown[]): Promise<T> {
    this.calls.push([method, args])
    if (method === 'ProjectBridge.SaveCompositions' && this.fail) return Promise.reject(this.fail)
    return Promise.resolve(undefined as T)
  }
  private subs = new Map<string, (p: unknown) => void>()
  on(topic: string, cb: (p: unknown) => void): () => void {
    this.subs.set(topic, cb)
    return () => this.subs.delete(topic)
  }
  emit(topic: string, payload: unknown): void {
    this.subs.get(topic)?.({ topic, seq: 1, payload })
  }
  saves(): BuildComposition[][] {
    return this.calls.filter(([m]) => m === 'ProjectBridge.SaveCompositions').map(([, a]) => a[0] as BuildComposition[])
  }
}

let t: FakeTransport
let w: VueWrapper

function mountEditor(m = manifest()): VueWrapper {
  useWorkspaceStore().manifest = m
  w = mount(CompositionsEditor)
  return w
}

const preview = () => w.findAll('[data-testid="luz-composition-preview-node"]').map((e) => e.text())
const save = () => w.get('[data-testid="luz-compositions-save"]')

beforeEach(() => {
  t = new FakeTransport()
  setTransport(t)
  setActivePinia(createPinia())
})

afterEach(() => {
  w?.unmount()
  setTransport(null)
})

describe('CompositionsEditor', () => {
  it('shows the compositions and previews the resolved order', () => {
    mountEditor()
    expect(w.findAll('[data-testid="luz-composition-item"]').map((e) => e.text())).toEqual(['Whole book'])
    expect(preview()).toEqual(['Node a', 'Node a1', 'Node b'])
    expect(save().attributes('disabled')).toBeDefined()
  })

  it('offers only the modes merged and split_per_node', () => {
    mountEditor()
    const modes = w.findAll('input[type="radio"][name$="-mode"]').map((e) => (e.element as HTMLInputElement).value)
    expect(modes).toEqual(['merged', 'split_per_node'])
  })

  it('edits mode, strategy and node list, then saves the edited list', async () => {
    mountEditor()
    await w.get('[data-testid="luz-composition-mode-split_per_node"]').setValue(true)
    await w.get('[data-testid="luz-composition-strategy-explicit"]').setValue(true)
    // Explicit with no nodes blocks Save.
    expect(w.find('[data-testid="luz-composition-problem"]').exists()).toBe(true)
    expect(save().attributes('disabled')).toBeDefined()

    for (const id of ['a1', 'b']) {
      await w.get('[data-testid="luz-composition-node-select"]').setValue(id)
      await w.get('[data-testid="luz-composition-node-add"]').trigger('click')
    }
    // Reorder: b first.
    await w.findAll('[data-testid="luz-composition-node-up"]')[1]!.trigger('click')
    expect(w.findAll('[data-testid="luz-composition-unit"] h4').map((e) => e.text())).toEqual(['Node b', 'Node a1'])
    expect(w.find('[data-testid="luz-composition-problem"]').exists()).toBe(false)

    await save().trigger('click')
    await flushPromises()
    expect(t.saves()).toHaveLength(1)
    expect(t.saves()[0]).toEqual([
      { ...ALL, mode: 'split_per_node', selection: { strategy: 'explicit', nodeIds: ['b', 'a1'], respectExcludeFlag: true } },
    ])
  })

  it('creates, duplicates and deletes compositions with valid ids', async () => {
    mountEditor()
    await w.get('[data-testid="luz-composition-add"]').trigger('click')
    await w.get('[data-testid="luz-composition-duplicate"]').trigger('click')
    expect(w.findAll('[data-testid="luz-composition-item"]').map((e) => e.text())).toEqual([
      'Whole book',
      'Composition 2',
      'Composition 2 (copy)',
    ])
    // Delete needs a second click.
    await w.get('[data-testid="luz-composition-delete"]').trigger('click')
    expect(w.findAll('[data-testid="luz-composition-item"]')).toHaveLength(3)
    await w.get('[data-testid="luz-composition-delete"]').trigger('click')
    expect(w.findAll('[data-testid="luz-composition-item"]')).toHaveLength(2)

    await save().trigger('click')
    await flushPromises()
    const saved = t.saves()[0]!
    expect(saved.map((c) => c.name)).toEqual(['Whole book', 'Composition 2'])
    expect(saved[1]!.id).toMatch(/^[0-7][0-9A-HJKMNP-TV-Z]{25}$/)
  })

  it('blocks deleting a composition used by an export profile', () => {
    const m = manifest()
    ;(m as unknown as { exportProfiles: unknown[] }).exportProfiles = [{ compositionId: ALL.id, name: 'Print PDF' }]
    mountEditor(m)
    expect(w.get('[data-testid="luz-composition-delete"]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-testid="luz-composition-used-by"]').text()).toContain('Print PDF')
  })

  it('blocks Save on an empty name', async () => {
    mountEditor()
    await w.get('[data-testid="luz-composition-name"]').setValue('  ')
    expect(save().attributes('disabled')).toBeDefined()
  })

  it('shows a Go validation error and keeps the draft', async () => {
    t.fail = { code: 'ERR_VALIDATION_FAILED', message: 'bad composition' }
    mountEditor()
    await w.get('[data-testid="luz-composition-name"]').setValue('Renamed')
    await save().trigger('click')
    await flushPromises()
    expect(useWorkspaceStore().lastError?.code).toBe('ERR_VALIDATION_FAILED')
    expect(w.find('[data-testid="luz-compositions-dirty"]').exists()).toBe(true)
    expect((w.get('[data-testid="luz-composition-name"]').element as HTMLInputElement).value).toBe('Renamed')
  })

  it('blocks Save while chosen nodes are missing, and removes them on request', async () => {
    const GONE: BuildComposition = { ...ALL, selection: { strategy: 'explicit', nodeIds: ['b', 'gone'], respectExcludeFlag: true } }
    mountEditor(manifest([GONE]))
    await w.get('[data-testid="luz-composition-name"]').setValue('Edited')
    expect(w.get('[data-testid="luz-composition-problem"]').text()).toContain('no longer exist')
    expect(save().attributes('disabled')).toBeDefined()

    await w.get('[data-testid="luz-composition-remove-missing"]').trigger('click')
    expect(w.find('[data-testid="luz-composition-problem"]').exists()).toBe(false)
    await save().trigger('click')
    await flushPromises()
    expect(t.saves()[0]![0]!.selection.nodeIds).toEqual(['b'])
  })

  it('previews a node listed twice in a split composition without duplicate keys', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const TWICE: BuildComposition = { ...ALL, mode: 'split_per_node', selection: { strategy: 'explicit', nodeIds: ['b', 'b'], respectExcludeFlag: true } }
    mountEditor(manifest([TWICE]))
    expect(w.findAll('[data-testid="luz-composition-unit"]')).toHaveLength(2)
    // Vue checks keys when it patches a keyed list, so re-render it (merged, then split again).
    await w.get('[data-testid="luz-composition-mode-merged"]').trigger('change')
    await w.get('[data-testid="luz-composition-mode-split_per_node"]').trigger('change')
    expect(w.findAll('[data-testid="luz-composition-unit"]')).toHaveLength(2)
    expect(warn.mock.calls.some((c) => String(c[0]).includes('Duplicate keys'))).toBe(false)
    warn.mockRestore()
  })

  it('blocks Save on a node listed twice or inside another listed node (LW-128)', async () => {
    const TWICE: BuildComposition = { ...ALL, selection: { strategy: 'explicit', nodeIds: ['b', 'b'], respectExcludeFlag: true } }
    mountEditor(manifest([TWICE]))
    await w.get('[data-testid="luz-composition-name"]').setValue('Edited')
    expect(w.get('[data-testid="luz-composition-problem"]').text()).toContain('Node b is listed twice')
    expect(save().attributes('disabled')).toBeDefined()
    w.unmount()
    setActivePinia(createPinia()) // the draft outlives its editor (LW-285)

    const NESTED: BuildComposition = { ...ALL, selection: { strategy: 'explicit', nodeIds: ['a1', 'b', 'a'], respectExcludeFlag: true } }
    mountEditor(manifest([NESTED]))
    await w.get('[data-testid="luz-composition-name"]').setValue('Edited')
    expect(w.get('[data-testid="luz-composition-problem"]').text()).toContain('Node a1 is inside Node a')
    expect(save().attributes('disabled')).toBeDefined()
    w.unmount()
    setActivePinia(createPinia()) // the draft outlives its editor (LW-285)

    const FINE: BuildComposition = { ...ALL, selection: { strategy: 'explicit', nodeIds: ['a1', 'b'], respectExcludeFlag: true } }
    mountEditor(manifest([FINE]))
    await w.get('[data-testid="luz-composition-name"]').setValue('Edited')
    expect(w.find('[data-testid="luz-composition-problem"]').exists()).toBe(false)
    expect(save().attributes('disabled')).toBeUndefined()
  })

  it('keeps an edit made while a save runs unsaved (LW-215)', async () => {
    let finish!: () => void
    t.call = <T>(method: string, args: unknown[]): Promise<T> => {
      t.calls.push([method, args])
      return new Promise<T>((r) => { finish = () => r(undefined as T) })
    }
    mountEditor()
    await w.get('[data-testid="luz-composition-name"]').setValue('First')
    await save().trigger('click')
    await w.get('[data-testid="luz-composition-name"]').setValue('Second')
    finish()
    await flushPromises()
    expect(t.saves()[0]![0]!.name).toBe('First')
    expect(w.find('[data-testid="luz-compositions-dirty"]').exists()).toBe(true)
    expect(save().attributes('disabled')).toBeUndefined()
    await save().trigger('click')
    finish()
    await flushPromises()
    expect(t.saves()).toHaveLength(2)
    expect(t.saves()[1]![0]!.name).toBe('Second')
    expect(w.find('[data-testid="luz-compositions-dirty"]').exists()).toBe(false)
  })

  it('keeps the saved list on screen until the manifest catches up', async () => {
    mountEditor()
    await w.get('[data-testid="luz-composition-name"]').setValue('Saved name')
    await save().trigger('click')
    await flushPromises()
    // Go has not published the new manifest yet: the store still holds the old list.
    expect(useWorkspaceStore().manifest?.compositions[0]!.name).toBe('Whole book')
    expect(w.get('[data-testid="luz-composition-item"]').text()).toBe('Saved name')
    expect(w.find('[data-testid="luz-compositions-dirty"]').exists()).toBe(false)

    useWorkspaceStore().manifest = manifest([{ ...ALL, name: 'Saved name' }])
    await flushPromises()
    expect(w.get('[data-testid="luz-composition-item"]').text()).toBe('Saved name')
  })

  it('gives each editor instance its own radio groups', () => {
    useWorkspaceStore().manifest = manifest()
    w = mount(defineComponent({ components: { CompositionsEditor }, template: '<CompositionsEditor /><CompositionsEditor />' }))
    const [first, second] = w.findAll('[data-testid="luz-compositions"]')
    const names = (x: DOMWrapper<Element>) => new Set(x.findAll('input[type="radio"]').map((e) => e.attributes('name')))
    const a = names(first!)
    const b = names(second!)
    expect(a.size).toBe(2)
    expect(b.size).toBe(2)
    expect([...a].some((n) => b.has(n))).toBe(false)
  })

  it('follows manifest updates while clean, keeps the draft while dirty, and reverts', async () => {
    mountEditor()
    const store = useWorkspaceStore()
    store.manifest = manifest([{ ...ALL, name: 'From Go' }])
    await flushPromises()
    expect(w.get('[data-testid="luz-composition-item"]').text()).toBe('From Go')

    await w.get('[data-testid="luz-composition-name"]').setValue('Mine')
    store.manifest = manifest([{ ...ALL, name: 'Again from Go' }])
    await flushPromises()
    expect(w.get('[data-testid="luz-composition-item"]').text()).toBe('Mine')

    await w.get('[data-testid="luz-compositions-revert"]').trigger('click')
    expect(w.get('[data-testid="luz-composition-item"]').text()).toBe('Again from Go')
  })

  it('keeps unsaved changes when the editor is left, and shares them between editors (LW-285)', async () => {
    mountEditor()
    await w.get('[data-testid="luz-composition-name"]').setValue('Mine')
    w.unmount()
    w = mount(CompositionsEditor)
    expect(w.get('[data-testid="luz-composition-item"]').text()).toBe('Mine')
    expect(w.find('[data-testid="luz-compositions-dirty"]').exists()).toBe(true)
    await save().trigger('click')
    await flushPromises()
    expect(t.saves()[0]![0]!.name).toBe('Mine')
  })

  it('selects another composition when a second editor deletes the selected one (LW-289)', async () => {
    mountEditor(manifest([ALL, { ...ALL, id: '01JTWO00000000000000000000', name: 'Two' }]))
    const other = mount(CompositionsEditor)
    const click = (e: VueWrapper, id: string) => e.get(`[data-testid="luz-composition-${id}"]`).trigger('click')
    const name = (e: VueWrapper) => (e.get('[data-testid="luz-composition-name"]').element as HTMLInputElement).value
    try {
      expect([name(w), name(other)]).toEqual(['Whole book', 'Whole book'])
      await click(other, 'delete')
      await click(other, 'delete')
      expect([name(w), name(other)]).toEqual(['Two', 'Two'])

      // The last one goes, and a new one comes.
      await click(other, 'delete')
      await click(other, 'delete')
      expect(w.find('[data-testid="luz-composition-name"]').exists()).toBe(false)
      await click(other, 'add')
      expect(name(w)).toBe(name(other))
    } finally {
      other.unmount()
    }
  })

  it('refuses to close the project until the changes are saved or reverted (LW-285)', async () => {
    mountEditor()
    const store = useWorkspaceStore()
    const closes = () => t.calls.filter(([m]) => m === 'ProjectBridge.CloseProject').length
    await w.get('[data-testid="luz-composition-name"]').setValue('Mine')
    await store.closeProject()
    expect(closes()).toBe(0)
    expect(store.lastError?.message).toContain('Unsaved composition changes')
    expect(w.get('[data-testid="luz-composition-item"]').text()).toBe('Mine')

    await w.get('[data-testid="luz-compositions-revert"]').trigger('click')
    await store.closeProject()
    expect(closes()).toBe(1)
    expect(w.findAll('[data-testid="luz-composition-item"]')).toHaveLength(0)
  })

  it('drops the changes when another window switched the project (LW-285)', async () => {
    mountEditor()
    await w.get('[data-testid="luz-composition-name"]').setValue('Mine')
    t.emit('project:manifest-updated', { ...manifest([{ ...ALL, name: 'Other book' }]), projectId: 'p2' })
    await flushPromises()
    expect(w.get('[data-testid="luz-composition-item"]').text()).toBe('Other book')
    expect(w.find('[data-testid="luz-compositions-dirty"]').exists()).toBe(false)
  })
})
