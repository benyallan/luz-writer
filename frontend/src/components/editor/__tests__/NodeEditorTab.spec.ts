import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import type { Editor } from '@tiptap/core'
import { EditorView } from '@tiptap/pm/view'
import { setTransport, type Transport } from '../../../bridge'
import { SAVE_DELAY_MS, docOf, useDocumentsStore, type DocJSON } from '../../../stores/documents'
import { useLayoutStore } from '../../../stores/layout'
import { useWorkspaceStore } from '../../../stores/workspace'
import { openChapter, wantsFocus } from '../../../layout/openChapter'
import { requestAnchor } from '../../../editor/revealAnchor'
import type { WorkspaceTab } from '../../../layout/types'
import { resolveTabKind } from '../../layout/tabRegistry'
import NodeEditorTab from '../NodeEditorTab.vue'
import App from '../../../App.vue'

function para(text: string): DocJSON {
  return { type: 'doc', content: [{ type: 'paragraph', attrs: { anchorId: 'a1' }, content: [{ type: 'text', text }] }] }
}

class FakeTransport implements Transport {
  calls: [string, unknown[]][] = []
  text = 'Hello world'
  /** When set, loaded instead of a paragraph holding `text`. */
  doc: DocJSON | null = null
  /** When set, every save is refused with it. */
  saveError: unknown = null
  private subs = new Map<string, Set<(p: unknown) => void>>()
  private seq = 0
  private loads = 0
  call<T>(method: string, args: unknown[]): Promise<T> {
    this.calls.push([method, args])
    if (method === 'DocumentBridge.LoadNodeDocument') {
      const document = { schemaVersion: '1.0.0', nodeId: args[0], doc: this.doc ?? para(this.text), annotations: [], pluginData: {} }
      return Promise.resolve({ document, revision: this.loads += 1 } as T)
    }
    if (method === 'DocumentBridge.SaveNodeDocument' && this.saveError) return Promise.reject(this.saveError)
    if (method === 'PluginAndWindowBridge.GetInspectorSchema') {
      const title = { key: 'tocTitle', namespace: 'core', target: 'block', group: 'Structure', label: 'Title', control: 'text', defaultValue: null }
      const align = { key: 'textAlign', namespace: 'core', target: 'block', group: 'Appearance', label: 'Text alignment', control: 'select', defaultValue: 'inherit' }
      return Promise.resolve([title, { ...align, options: ['inherit', 'center'].map((value) => ({ value, label: value })) }] as T)
    }
    if (method === 'ProjectBridge.GetActiveProject') return Promise.reject({ code: 'ERR_PROJECT_NOT_OPEN', message: 'x' })
    return Promise.resolve(undefined as T)
  }
  on(topic: string, cb: (p: unknown) => void): () => void {
    const set = this.subs.get(topic) ?? new Set()
    this.subs.set(topic, set)
    set.add(cb)
    return () => set.delete(cb)
  }
  emit(topic: string, payload: unknown, originWindowId?: string): void {
    const env = { topic, seq: ++this.seq, payload, ...(originWindowId ? { originWindowId } : {}) }
    for (const cb of [...(this.subs.get(topic) ?? [])]) cb(env)
  }
  saves(): unknown[][] {
    return this.calls.filter(([m]) => m === 'DocumentBridge.SaveNodeDocument').map(([, a]) => a)
  }
}

const tab = (id: string): WorkspaceTab => ({ id, kind: 'node-editor', targetId: 'n1', title: 'Chapter', pinned: false })

let t: FakeTransport
const mounted: VueWrapper[] = []

function mountTab(id: string, groupId = 'g1'): VueWrapper {
  const w = mount(NodeEditorTab, { props: { tab: tab(id), groupId }, attachTo: document.body })
  mounted.push(w)
  return w
}

function text(w: VueWrapper): string {
  return w.get('[data-testid="luz-node-editor-content"]').text()
}

beforeEach(() => {
  t = new FakeTransport()
  setTransport(t)
  setActivePinia(createPinia())
})

afterEach(() => {
  for (const w of mounted.splice(0)) w.unmount()
  vi.useRealTimers()
  setTransport(null)
})

describe('NodeEditorTab', () => {
  it('loads the node document into TipTap', async () => {
    const w = mountTab('t1')
    expect(w.find('[data-testid="luz-node-editor-loading"]').exists()).toBe(true)
    await flushPromises()
    expect(text(w)).toBe('Hello world')
    expect(w.get('[data-testid="luz-editor-state"]').text()).toBe('Saved')
  })

  it('typing marks the doc dirty and saves after 400 ms', async () => {
    const w = mountTab('t1')
    await flushPromises()
    vi.useFakeTimers()
    const store = useDocumentsStore()
    // Simulate an edit through the editor API (jsdom has no real input pipeline).
    const vm = w.findComponent(NodeEditorTab).vm as unknown as { $: unknown }
    expect(vm).toBeTruthy()
    const editorEl = w.get('.ProseMirror').element as HTMLElement & { editor?: { commands: { insertContent(s: string): boolean } } }
    editorEl.editor!.commands.insertContent('!')
    await nextTick()
    expect(store.get('n1')?.dirty).toBe(true)
    expect(w.get('[data-testid="luz-editor-state"]').text()).toBe('Unsaved changes')
    vi.advanceTimersByTime(SAVE_DELAY_MS)
    await flushPromises()
    expect(t.saves()).toHaveLength(1)
    expect(t.saves()[0]!.slice(1)).toEqual([1, 'main'])
  })

  it('marks what is copied with its chapter, so that another one drops its anchors (LW-258)', async () => {
    const w = mountTab('t1')
    await flushPromises()
    const { view } = (w.get('.ProseMirror').element as HTMLElement & { editor: { view: EditorView } }).editor
    const { dom } = view.serializeForClipboard(view.state.doc.slice(0, view.state.doc.content.size))
    expect(dom.innerHTML).toContain('data-luz-source="n1"')
  })

  it('opens the Inspector from the toolbar, saves its changes, and keeps it open when the tab comes back (LW-094)', async () => {
    const w = mountTab('t-inspect')
    await flushPromises()
    const button = () => w.get('[data-testid="luz-toggle-inspector"]')
    expect(w.find('[data-testid="luz-inspector"]').exists()).toBe(false)
    await button().trigger('click')
    await flushPromises()
    vi.useFakeTimers()
    await w.get('[data-property="core:textAlign"] select').setValue('center')
    vi.advanceTimersByTime(SAVE_DELAY_MS)
    await flushPromises()
    expect(t.saves()[0]![0]).toMatchObject({ doc: { content: [{ attrs: { textAlign: 'center', anchorId: 'a1' } }] } })
    vi.useRealTimers()

    w.unmount()
    const again = mountTab('t-inspect')
    await flushPromises()
    expect(again.find('[data-testid="luz-inspector"]').exists()).toBe(true)
    await again.get('[data-testid="luz-toggle-inspector"]').trigger('click')
    expect(again.find('[data-testid="luz-inspector"]').exists()).toBe(false)
    expect(again.get('[data-testid="luz-toggle-inspector"]').attributes('aria-pressed')).toBe('false')
  })

  it('takes the cursor when asked, once the project is ready, unless the author is elsewhere (LW-334)', async () => {
    const layout = useLayoutStore()
    const workspace = useWorkspaceStore()
    const open = () => {
      openChapter({ id: 'n1', title: 'Chapter' }, true)
      return layout.root.type === 'tabGroup' ? layout.root.activeTabId! : ''
    }
    const elsewhere = document.body.appendChild(document.createElement('input'))
    try {
      workspace.busy = true
      const id = open()
      const w = mountTab(id)
      await flushPromises()
      const content = w.get<HTMLElement>('[data-testid="luz-node-editor-content"]').element
      expect(document.activeElement).toBe(document.body)
      workspace.busy = false
      await flushPromises()
      expect(document.activeElement).toBe(content)

      // The project is ready before the text.
      w.unmount()
      open()
      const again = mountTab(id)
      await flushPromises()
      expect(document.activeElement).toBe(again.get('[data-testid="luz-node-editor-content"]').element)

      // Asked again from the tree, which has the focus.
      elsewhere.focus()
      expect(open()).toBe(id)
      await flushPromises()
      expect(document.activeElement).toBe(again.get('[data-testid="luz-node-editor-content"]').element)

      // The author goes on to another field while the text is not ready.
      ;(document.activeElement as HTMLElement).blur()
      workspace.busy = true
      open()
      elsewhere.focus()
      workspace.busy = false
      await flushPromises()
      expect(document.activeElement).toBe(elsewhere)
      expect(wantsFocus(id)).toBe(false)
    } finally {
      elsewhere.remove()
    }
  })

  it('a tab that is closed before it has its text no longer waits for the focus (LW-336)', async () => {
    const layout = useLayoutStore()
    const [first, second] = [openChapter({ id: 'n1', title: 'One' }, true), openChapter({ id: 'n2', title: 'Two' }, true)]
    await nextTick()
    layout.close(layout.focusedGroupId, first)
    await nextTick()
    expect([first, second].map(wantsFocus)).toEqual([false, true])
    layout.close(layout.focusedGroupId, second)
  })

  it('loses nothing typed in the Inspector when the author does not leave the field first (LW-094)', async () => {
    const w = mountTab('t-draft')
    await flushPromises()
    await w.get('[data-testid="luz-toggle-inspector"]').trigger('click')
    await flushPromises()
    const { editor } = w.get('.ProseMirror').element as HTMLElement & { editor: Editor }
    const typed = async (title: string) => {
      const input = w.get('[data-property="core:tocTitle"] input')
      ;(input.element as HTMLInputElement).value = title
      await input.trigger('input')
      expect(editor.state.doc.firstChild!.attrs.tocTitle).not.toBe(title)
    }
    const stored = () => docOf(useDocumentsStore().get('n1')!.document!).content![0]!.attrs!.tocTitle as string

    await typed('bold')
    await w.get('[data-testid="luz-toolbar-bold"]').trigger('mousedown')
    expect(stored()).toBe('bold')
    await typed('other field')
    await w.get('[data-property="core:tocTitle"]').trigger('mousedown')
    expect(stored()).toBe('bold')
    // With the keyboard there is no mousedown.
    await w.get('[data-testid="luz-toggle-inspector"]').trigger('click')
    expect(stored()).toBe('other field')
    await w.get('[data-testid="luz-toggle-inspector"]').trigger('click')
    await typed('quit')
    await useDocumentsStore().flushAll()
    expect(t.saves().at(-1)![0]).toMatchObject({ doc: { content: [{ attrs: { tocTitle: 'quit' } }] } })
    await typed('maximized')
    w.unmount()
    await flushPromises()
    expect(t.saves().at(-1)![0]).toMatchObject({ doc: { content: [{ attrs: { tocTitle: 'maximized' } }] } })
  })

  describe('a text typed in the Inspector while another window changes the chapter (LW-335)', () => {
    const para = (text: string) => ({ type: 'paragraph', content: [{ type: 'text', text }] })
    const quote = (...content: object[]) => ({ type: 'blockquote', content })
    const input = (w: VueWrapper) => w.get<HTMLInputElement>('[data-property="core:tocTitle"] input')

    let opened = 0

    /** Opens `before` with the cursor at `pos`, types a title, gets `after`, and saves everything. */
    async function titles(before: object[], pos: number, after: object[], outer = false, click?: number): Promise<unknown[]> {
      const doc = (content: object[]) => ({ type: 'doc', content }) as unknown as DocJSON
      t.doc = doc(before)
      const w = mountTab(`lw335-${++opened}`) // the panel stays open with its tab
      await flushPromises()
      const editor = (w.get('.ProseMirror').element as HTMLElement & { editor: Editor }).editor
      editor.commands.setTextSelection(pos)
      await w.get('[data-testid="luz-toggle-inspector"]').trigger('click')
      await flushPromises()
      if (outer) await w.get('[data-testid="luz-inspector-choose"]').trigger('click')
      input(w).element.value = 'Mine'
      await input(w).trigger('input')
      t.doc = doc(after)
      t.emit('document:updated', { nodeId: 'n1', revision: 50 }, 'other')
      await flushPromises()
      if (click) editor.commands.setTextSelection(click)
      const typed = input(w).element.value
      await useDocumentsStore().flushAll()
      const found: [string, string][] = []
      editor.state.doc.descendants((n) => void (n.attrs.tocTitle && found.push([n.textContent, n.attrs.tocTitle as string])))
      return [typed, ...found]
    }

    it('goes to its block, whatever changed around it', async () => {
      expect(await titles([para('one'), para('two'), para('three')], 7, [para('zero'), para('one'), para('two'), para('three!')]))
        .toEqual(['Mine', ['two', 'Mine']])
    })

    it('goes to its block also when the author then clicks where the cursor was before', async () => {
      expect((await titles([para('one'), para('two')], 7, [para('zero'), para('one'), para('two')], false, 7)).slice(1))
        .toEqual([['two', 'Mine']])
    })

    it('goes nowhere when its block is gone', async () => {
      expect(await titles([para('one'), para('two'), para('three')], 7, [para('one'), para('three')])).toEqual([''])
    })

    it('goes to the chosen outer block when only the inner one is gone', async () => {
      expect(await titles([quote(para('one'), para('two'))], 8, [quote(para('one'))], true)).toEqual(['Mine', ['one', 'Mine']])
    })

    it('goes nowhere when the inner block is gone from the outer one', async () => {
      expect(await titles([quote(para('one'), para('two'))], 8, [quote(para('one'))])).toEqual([''])
    })
  })

  it('saves core attrs this version does not know, unchanged (D-47)', async () => {
    const future = { nested: [1, { role: 'x' }, null] }
    t.doc = {
      type: 'doc',
      attrs: { futureDoc: 'kept' },
      content: [
        {
          type: 'paragraph',
          attrs: { role: 'section', futureCoreKey: future, luzUnknownAttrs: 1, hasOwnProperty: 'kept' },
          content: [{ type: 'text', text: 'Hello', marks: [{ type: 'bold', attrs: { weight: 600 } }] }, { type: 'hardBreak', attrs: { page: true } }],
        },
      ],
    }
    const a = mountTab('t1', 'g1')
    const b = mountTab('t2', 'g2')
    await flushPromises()
    vi.useFakeTimers()
    type WithEditor = HTMLElement & { editor?: { commands: { insertContentAt(pos: number, s: string): boolean } } }
    // Edit in one pane, then in the other, which got the content through setContent.
    for (const w of [a, b]) {
      (w.get('.ProseMirror').element as WithEditor).editor!.commands.insertContentAt(3, '!')
      await nextTick()
    }
    vi.advanceTimersByTime(SAVE_DELAY_MS)
    await flushPromises()
    const saved = (t.saves()[0]![0] as { doc: DocJSON }).doc
    expect(saved.attrs).toEqual({ futureDoc: 'kept' })
    const p = saved.content![0]!
    expect(p.attrs).toMatchObject({ role: 'section', futureCoreKey: future, luzUnknownAttrs: 1 })
    expect(Object.entries(p.attrs!)).toContainEqual(['hasOwnProperty', 'kept'])
    expect(p.content!.map((n) => n.text).join('')).toContain('!')
    expect(p.content![0]!.marks).toEqual([{ type: 'bold', attrs: { weight: 600 } }])
    expect(p.content!.at(-1)).toEqual({ type: 'hardBreak', attrs: { page: true } })
  })

  it('what is typed in one pane is few Undo steps in the other, like there', async () => {
    const [a, b] = [mountTab('t1'), mountTab('t2', 'g2')]
    await flushPromises()
    const ed = (w: VueWrapper) => (w.get('.ProseMirror').element as HTMLElement & { editor: Editor }).editor
    for (const c of 'typed') {
      ed(a).commands.insertContentAt(ed(a).state.doc.content.size - 1, c)
      await nextTick()
    }
    expect(text(b)).toBe('Hello worldtyped')
    ed(b).commands.undo()
    expect(text(b)).toBe('Hello world')
  })

  it('two panes on one node share the entry and mirror each other\'s edits', async () => {
    const a = mountTab('t1', 'g1')
    const b = mountTab('t2', 'g2')
    await flushPromises()
    expect(t.calls.filter(([m]) => m === 'DocumentBridge.LoadNodeDocument')).toHaveLength(1)
    const elA = a.get('.ProseMirror').element as HTMLElement & { editor?: { commands: { insertContent(s: string): boolean } } }
    elA.editor!.commands.insertContent('Big ')
    await nextTick()
    expect(text(b)).toBe(text(a))
    expect(text(b)).toContain('Big')

    a.unmount()
    mounted.splice(mounted.indexOf(a), 1)
    await flushPromises()
    expect(t.saves()).toHaveLength(0) // pane b still has it open
    b.unmount()
    mounted.splice(mounted.indexOf(b), 1)
    await flushPromises()
    expect(t.saves()).toHaveLength(1) // last pane closed: saved
  })

  it('a remote update replaces a clean doc; a dirty one shows the conflict banner', async () => {
    const w = mountTab('t1')
    await flushPromises()
    t.text = 'Remote text'
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await flushPromises()
    expect(text(w)).toBe('Remote text')
    expect(w.find('[data-testid="luz-node-editor-conflict"]').exists()).toBe(false)

    vi.useFakeTimers()
    const el = w.get('.ProseMirror').element as HTMLElement & { editor?: { commands: { insertContent(s: string): boolean } } }
    el.editor!.commands.insertContent('local ')
    await nextTick()
    t.text = 'Third version'
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 3 }, 'w2')
    await nextTick()
    const notice = () => w.get('[data-testid="luz-node-editor-conflict"] span').text()
    expect(notice()).toBe('This text was changed in another window.')
    expect(text(w)).toContain('local')
    vi.useRealTimers()

    // Saved elsewhere once more before Keep mine lands: the notice says so (LW-272).
    t.saveError = { code: 'ERR_REVISION_CONFLICT', message: '', details: { currentRevision: 4 } }
    await w.get('[data-testid="luz-conflict-keep-mine"]').trigger('click')
    await flushPromises()
    expect(notice()).toBe('This text was changed again in another window.')
    expect(text(w)).toContain('local')

    await w.get('[data-testid="luz-conflict-load-theirs"]').trigger('click')
    await flushPromises()
    expect(text(w)).toBe('Third version')
    expect(w.find('[data-testid="luz-node-editor-conflict"]').exists()).toBe(false)
  })

  it('a reload of the same text adds no Undo step and keeps the selection (LW-288)', async () => {
    const w = mountTab('t1')
    await flushPromises()
    const { editor } = w.get('.ProseMirror').element as HTMLElement & { editor: Editor }
    editor.commands.setTextSelection({ from: 2, to: 5 })
    const before = editor.state
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await flushPromises()
    expect(useDocumentsStore().get('n1')?.rev).toBe(2) // it was loaded again
    expect(editor.can().undo()).toBe(false)
    expect(editor.state).toBe(before)

    // Only an attribute differs: that is another text.
    t.doc = para('Hello world')
    t.doc.content![0]!.attrs = { anchorId: 'a2' }
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 3 }, 'w2')
    await flushPromises()
    expect(editor.getJSON().content![0]!.attrs?.anchorId).toBe('a2')
  })

  it('is inert while a project is being opened or closed (LW-277)', async () => {
    const w = mountTab('t1')
    await flushPromises()
    const inert = () => w.get('[data-testid="luz-node-editor"]').attributes('inert') !== undefined
    expect(inert()).toBe(false)
    useWorkspaceStore().busy = true
    await nextTick()
    expect(inert()).toBe(true)
    useWorkspaceStore().busy = false
    await nextTick()
    expect(inert()).toBe(false)
  })

  it('ignores its own echo', async () => {
    const w = mountTab('t1')
    await flushPromises()
    t.text = 'Should not load'
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'main', revision: 2 }, 'main')
    await flushPromises()
    expect(text(w)).toBe('Hello world')
  })

  it('opens at the anchor requested for the tab, without changing the text (LW-210)', async () => {
    const scroll = vi.fn()
    const had = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = scroll
    try {
      requestAnchor('t1', 'missing')
      mountTab('t1')
      await flushPromises()
      expect(scroll).not.toHaveBeenCalled()
      requestAnchor('t2', 'a1')
      const w = mountTab('t2')
      await flushPromises()
      expect(scroll).toHaveBeenCalledTimes(1)
      expect((scroll.mock.contexts[0] as Element).textContent).toBe(text(w))
      expect(t.saves()).toEqual([])
    } finally {
      Element.prototype.scrollIntoView = had
    }
  })

  it('opening at an anchor leaves the focus alone when the author moved on (LW-257)', async () => {
    const [opener, elsewhere] = [document.createElement('button'), document.createElement('input')]
    document.body.append(opener, elsewhere)
    const focus = vi.spyOn(EditorView.prototype, 'focus')
    try {
      opener.focus()
      requestAnchor('t1', 'a1')
      mountTab('t1')
      await flushPromises()
      expect(focus).toHaveBeenCalledTimes(1)
      requestAnchor('t2', 'a1')
      mountTab('t2')
      elsewhere.focus()
      await flushPromises()
      expect(focus).toHaveBeenCalledTimes(1)
      expect(document.activeElement).toBe(elsewhere)
    } finally {
      focus.mockRestore()
      opener.remove()
      elsewhere.remove()
    }
  })

  it('toolbar toggles bold on the selection', async () => {
    const w = mountTab('t1')
    await flushPromises()
    const el = w.get('.ProseMirror').element as HTMLElement & {
      editor?: { commands: { selectAll(): boolean }; isActive(n: string): boolean }
    }
    el.editor!.commands.selectAll()
    await w.get('[data-testid="luz-toolbar-bold"]').trigger('click')
    expect(el.editor!.isActive('bold')).toBe(true)
    expect(w.get('[data-testid="luz-toolbar-bold"]').attributes('aria-pressed')).toBe('true')
  })
})

describe('a pane that is mounted again (LW-330)', () => {
  const editorOf = (w: VueWrapper) => (w.get('[data-testid="luz-node-editor-content"]').element as HTMLElement & { editor: Editor }).editor
  const at = (w: VueWrapper) => [editorOf(w).state.selection.from, editorOf(w).state.selection.to]
  async function open(id: string): Promise<VueWrapper> {
    const w = mountTab(id)
    await flushPromises()
    return w
  }

  it('keeps the selection of its tab', async () => {
    const w = await open('again')
    editorOf(w).commands.setTextSelection({ from: 3, to: 6 })
    w.unmount()
    expect(at(await open('again'))).toEqual([3, 6])
    expect(at(await open('another'))).not.toEqual([3, 6])
  })

  it('stays inside a text that got shorter', async () => {
    const w = await open('shorter')
    editorOf(w).commands.setTextSelection(12)
    w.unmount()
    await flushPromises()
    setActivePinia(createPinia())
    t.text = 'Hi'
    expect(at(await open('shorter'))).toEqual([3, 3])
  })
})

describe('sync groups (LW-097)', () => {
  it('another pane of the group scrolls to the place of the cursor, and does not answer', async () => {
    const paragraph = (text: string) => ({ type: 'paragraph', content: [{ type: 'text', text }] }) // no anchors, as the app writes it
    t.doc = { type: 'doc', content: ['one', 'two', 'three'].map(paragraph) }
    const group = (id: string) => ({ type: 'tabGroup', id, tabs: [], activeTabId: null, syncGroupId: 'A' })
    useLayoutStore().setRoot({ type: 'split', id: 's', direction: 'horizontal', sizes: [50, 50], first: group('g1'), second: { type: 'split', id: 's2', direction: 'horizontal', sizes: [50, 50], first: group('g2'), second: { ...group('g3'), syncGroupId: null } } })
    const scrolled: string[] = []
    Object.assign(Element.prototype, {
      scrollIntoView(this: Element) { scrolled.push(`${this.closest('[data-pane]')?.getAttribute('data-pane')}:${this.textContent}`) },
    })
    const frame = () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))
    try {
      const panes = ['g1', 'g2'].map((g) => mountTab(`sync-${g}`, g))
      await flushPromises()
      const [a, b] = panes.map((w, i) => {
        w.element.setAttribute('data-pane', `g${i + 1}`)
        return (w.get('[data-testid="luz-node-editor-content"]').element as HTMLElement & { editor: Editor }).editor
      })
      a!.view.focus()
      a!.commands.setTextSelection(a!.state.doc.content.size - 2)
      await frame()
      expect(scrolled).toEqual(['g2:three'])

      // Typing in the same paragraph sends nothing, nor does the second pane, which changes too.
      const before = b!.state.selection.from
      a!.commands.insertContent('x')
      await frame()
      expect(b!.getText()).toMatch(/thre?xe/)
      expect(b!.state.selection.from).toBe(before)
      b!.commands.setTextSelection(7) // not by the author: this pane has no focus
      await frame()
      expect(scrolled).toEqual(['g2:three'])

      b!.view.focus() // its cursor is in another paragraph
      await frame()
      expect(scrolled).toEqual(['g2:three', 'g1:two'])

      // Another chapter does not follow by position.
      useLayoutStore().setSyncGroup('g2', null)
      useLayoutStore().setSyncGroup('g3', 'A')
      const other = mount(NodeEditorTab, { props: { tab: { ...tab('sync-g3'), targetId: 'n2' }, groupId: 'g3' }, attachTo: document.body })
      mounted.push(other)
      await flushPromises()
      a!.view.focus()
      a!.commands.setTextSelection(1)
      await frame()
      expect(scrolled).toHaveLength(2)
    } finally {
      Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
    }
  })
})

describe('App', () => {
  it('registers the node-editor tab kind', () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const w = mount(App, { global: { plugins: [pinia] } })
    mounted.push(w)
    expect(resolveTabKind('node-editor')).not.toBeNull()
  })
})

describe('table toolbar (LW-255)', () => {
  const click = (w: VueWrapper, id: string) => w.get(`[data-testid="luz-toolbar-${id}"]`).trigger('click')
  const rows = (w: VueWrapper) => w.findAll('tr').map((r) => r.findAll('th, td').map((c) => c.element.tagName).join(' '))

  it('inserts a table and runs every table command from the buttons', async () => {
    t.text = ''
    t.doc = { type: 'doc', content: [{ type: 'paragraph' }] }
    const w = mountTab('t1')
    await flushPromises()
    expect(w.find('[data-testid="luz-table-toolbar"]').exists()).toBe(false)
    await click(w, 'insertTable')
    expect(rows(w)).toEqual(['TH TH TH', 'TD TD TD', 'TD TD TD'])
    // The cursor is in the new table: its commands show, and a table in a table is not offered.
    expect(w.get('[data-testid="luz-table-toolbar"]').attributes('aria-label')).toBe('Table')
    expect(w.get('[data-testid="luz-toolbar-insertTable"]').attributes('disabled')).toBeDefined()
    expect(w.get('[data-testid="luz-toolbar-toggleHeaderRow"]').attributes('aria-pressed')).toBe('true')

    await click(w, 'addRowAfter')
    expect(rows(w)).toHaveLength(4)
    await click(w, 'addColumnAfter')
    expect(rows(w)[1]).toBe('TD TD TD TD')
    await click(w, 'addColumnBefore')
    expect(rows(w)[1]).toBe('TD TD TD TD TD')
    await click(w, 'deleteColumn')
    expect(rows(w)[1]).toBe('TD TD TD TD')
    await click(w, 'toggleHeaderRow')
    expect(rows(w)[0]).toBe('TD TD TD TD')
    expect(w.get('[data-testid="luz-toolbar-toggleHeaderRow"]').attributes('aria-pressed')).toBe('false')
    await click(w, 'addRowBefore')
    expect(rows(w)).toHaveLength(5)
    await click(w, 'deleteRow')
    expect(rows(w)).toHaveLength(4)
    await click(w, 'deleteTable')
    expect(w.find('table').exists()).toBe(false)
    expect(w.find('[data-testid="luz-table-toolbar"]').exists()).toBe(false)
  })
})
