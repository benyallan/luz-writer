import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { Editor, JSONContent } from '@tiptap/core'
import { setTransport } from '../../../bridge'
import { completeUrl } from '../../../editor/links'
import { CROSS_REF_DISPLAY_MODES } from '../../../editor/schema'
import { requestAnchor } from '../../../editor/revealAnchor'
import { modalOpen, modalsCovered } from '../../../lifecycle/modals'
import { RELOAD_DELAY_MS, anchorIdsOf, useAnchorsStore, type AnchorSummary } from '../../../stores/anchors'
import { useDocumentsStore } from '../../../stores/documents'
import { useLayoutStore } from '../../../stores/layout'
import { useWorkspaceStore } from '../../../stores/workspace'
import type { ProjectManifest } from '../../../types/manifest'
import NodeEditorTab from '../NodeEditorTab.vue'

const text = (value: string, ...marks: NonNullable<JSONContent['marks']>): JSONContent => ({ type: 'text', text: value, ...(marks.length ? { marks } : {}) })
const p = (...content: JSONContent[]): JSONContent => ({ type: 'paragraph', content })
const ref = (anchorId: string, nodeId = 'n2', displayMode = 'selection') => ({ type: 'crossRef', attrs: { targetNodeId: nodeId, targetAnchorId: anchorId, displayMode } })
const link = (url: string, more = {}) => ({ type: 'externalLink', attrs: { url, title: null, ...more } })
const anchor = (nodeId: string, nodeTitle: string, anchorId: string, previewText: string): AnchorSummary => ({ nodeId, nodeTitle, anchorId, previewText, role: 'none' }) as AnchorSummary
const chapter = (id: string, title: string) => ({ id, title, slug: id, hasContent: true, excludeFromDefaultBuild: false, children: [] })

let anchors: AnchorSummary[]
let content: JSONContent[]
let failure: unknown
/** What ListAllAnchors waits for, one for each read. */
let answers: Promise<void>[]
/** What is open in Go. */
let project: ProjectManifest
let calls: string[]
let saved: (envelope: unknown) => void
let w: VueWrapper
let editor: Editor
let tabs = 0

beforeEach(() => {
  // jsdom has no layout; the editor asks where the cursor is, to scroll to it.
  Object.assign(Range.prototype, { getClientRects: () => [], getBoundingClientRect: () => new DOMRect() })
  anchors = [
    anchor('n1', 'One', 'here', 'Hello world'),
    anchor('n2', 'Capítulo dois', 'sec-1', 'The first section'),
    anchor('n2', 'Capítulo dois', 'sec-2', 'A storm'),
    anchor('n2', 'Capítulo dois', 'sec-2', 'The same id again'),
    anchor('n3', 'Capítulo dois', 'img', ''),
  ]
  content = [p(text('Hello world'))]
  failure = null
  answers = []
  calls = []
  setActivePinia(createPinia())
  setTransport({
    call: async <T>(method: string, args: unknown[]) => {
      calls.push(method.split('.')[1]!)
      if (method.endsWith('LoadNodeDocument')) {
        return { document: { schemaVersion: '1.0.0', nodeId: args[0], doc: { type: 'doc', content }, annotations: [], pluginData: {} }, revision: 1 } as T
      }
      if (method.endsWith('ListAllAnchors')) {
        if (failure) throw failure
        const list = structuredClone(anchors)
        await answers.shift()
        return list as T
      }
      if (method.endsWith('GetActiveProject')) return project as T
      if (method.endsWith('GetInspectorSchema')) return [] as T
      return 2 as T
    },
    on: (topic, cb) => {
      if (topic === 'document:updated') saved = cb as typeof saved
      return () => {}
    },
  })
  useWorkspaceStore().manifest = { projectId: 'p', title: 'Book', tree: [chapter('n1', 'One'), chapter('n2', 'Capítulo dois')], compositions: [], exportProfiles: [] } as unknown as ProjectManifest
})

afterEach(() => {
  w.unmount()
  useAnchorsStore().$dispose() // with its timer
  setTransport(null)
  vi.useRealTimers()
  Reflect.deleteProperty(Range.prototype, 'getClientRects')
  Reflect.deleteProperty(Range.prototype, 'getBoundingClientRect')
})

async function open(...blocks: JSONContent[]): Promise<void> {
  if (blocks.length) content = blocks
  const tab = { id: `t${tabs += 1}`, kind: 'node-editor' as const, targetId: 'n1', title: 'One', pinned: false }
  useLayoutStore().open(tab)
  w = mount(NodeEditorTab, { props: { tab, groupId: 'g' }, attachTo: document.body })
  await flushPromises()
  editor = (w.get('.ProseMirror').element as HTMLElement & { editor: Editor }).editor
}
const page = new DOMWrapper(document.body)
const at = (id: string) => page.find(`[data-testid="${id}"]`)
const all = (id: string) => page.findAll(`[data-testid="${id}"]`)
const click = async (id: string) => {
  await at(id).trigger('click')
  await flushPromises()
}
const submit = async (id: string) => {
  await at(id).trigger('submit')
  await flushPromises()
}
/** The texts of the first paragraph, each with its marks. */
const pieces = (block = 0) => (editor.getJSON().content![block]!.content ?? []).map((n) => [n.text ?? n.type, ...(n.marks ?? []).map((m) => [m.type, m.attrs?.url ?? m.attrs?.targetAnchorId ?? null].join(' ').trim())])

describe('AnchorPicker and CrossRefDialog', () => {
  it('lists the anchors by chapter and filters them by text, without case and accents', async () => {
    await open()
    editor.commands.setTextSelection({ from: 1, to: 6 })
    await click('luz-toolbar-crossRef')
    const chapters = () => all('luz-anchor-chapter').map((c) => [c.get('legend').text(), ...c.findAll('code').map((x) => x.text())])
    // Two chapters may have one title; an id twice in a chapter is one place.
    expect(chapters()).toEqual([['One', 'here'], ['Capítulo dois', 'sec-1', 'sec-2'], ['Capítulo dois', 'img']])
    expect(document.activeElement).toBe(at('luz-anchor-filter').element)
    await at('luz-anchor-filter').setValue('capitulo STORM')
    expect(chapters()).toEqual([['Capítulo dois', 'sec-2']])
    await at('luz-anchor-filter').setValue('SEC-1')
    expect(chapters()).toEqual([['Capítulo dois', 'sec-1']])
    await at('luz-anchor-filter').setValue('zzz')
    expect(at('luz-anchor-none').text()).toBe('Nothing found.')
  })

  it.each(CROSS_REF_DISPLAY_MODES)('sets the target and the display mode %s on the selected text', async (mode) => {
    await open()
    editor.commands.setTextSelection({ from: 1, to: 6 })
    await click('luz-toolbar-crossRef')
    expect(at('luz-crossref-text').exists()).toBe(false)
    expect(at('luz-crossref-save').attributes('disabled')).toBeDefined()
    await all('luz-anchor')[1]!.get('input').setValue(true)
    await at('luz-crossref-mode').setValue(mode)
    await submit('luz-crossref-dialog')
    expect(editor.getJSON().content![0]!.content![0]).toMatchObject({ text: 'Hello', marks: [{ type: 'crossRef', attrs: { targetNodeId: 'n2', targetAnchorId: 'sec-1', displayMode: mode } }] })
    expect(pieces()[1]).toEqual([' world'])
    expect(at('luz-modal').exists()).toBe(false)
    expect(document.activeElement).toBe(editor.view.dom)
    expect([editor.state.selection.from, editor.state.selection.to]).toEqual([1, 6])
    editor.commands.undo()
    expect(pieces()).toEqual([['Hello world']])
  })

  it('writes a text of its own at the cursor, and what is typed next is not part of it', async () => {
    await open()
    editor.commands.setTextSelection(6)
    await click('luz-toolbar-crossRef')
    await all('luz-anchor')[2]!.get('input').setValue(true)
    await submit('luz-crossref-dialog')
    editor.commands.insertContent('!')
    expect(pieces()).toEqual([['Hello'], ['A storm', 'crossRef sec-2'], ['! world']])
    await click('luz-toolbar-crossRef')
    await click('luz-crossref-save') // no place chosen yet
    expect(at('luz-crossref-dialog').exists()).toBe(true)
    await all('luz-anchor').at(-1)!.get('input').setValue(true)
    await submit('luz-crossref-dialog')
    expect(pieces()).toContainEqual(['img', 'crossRef img'])
  })

  it('says how to make a place when there is none, and why the list cannot be read', async () => {
    anchors = []
    await open()
    await click('luz-toolbar-crossRef')
    expect(at('luz-anchor-none').text()).toContain('give it an anchor id')
    failure = { code: 'ERR_INTERNAL', message: 'a chapter is damaged' }
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(at('luz-modal').exists()).toBe(false)
    expect(modalOpen.value).toBe(false)
    await click('luz-toolbar-crossRef')
    expect(at('luz-anchor-error').text()).toContain('a chapter is damaged')
  })

  it('keeps a reference whose target is gone, flags it, and lets the author repair or remove it', async () => {
    await open(p(text('see '), text('there', ref('gone')), text(' and '), text('here', ref('sec-1'))))
    await vi.waitFor(() => expect(w.findAll('.luz-broken-ref').map((e) => e.text())).toEqual(['there']))
    expect(pieces()[1]).toEqual(['there', 'crossRef gone'])
    editor.commands.setTextSelection(7)
    await click('luz-toggle-inspector')
    expect(at('luz-inspector-broken').text()).toContain('gone')
    expect(at('luz-inspector-go').attributes('disabled')).toBeDefined()

    await click('luz-inspector-edit-ref')
    expect(at('luz-crossref-broken').exists()).toBe(true)
    await submit('luz-crossref-dialog')
    expect(at('luz-crossref-dialog').exists()).toBe(true)
    await all('luz-anchor')[0]!.get('input').setValue(true)
    expect(at('luz-crossref-broken').exists()).toBe(false)
    await submit('luz-crossref-dialog')
    expect(pieces()).toEqual([['see '], ['there', 'crossRef here'], [' and '], ['here', 'crossRef sec-1']])
    expect(w.find('.luz-broken-ref').exists()).toBe(false)
    expect(at('luz-inspector-crossRef').text()).toContain('One › Hello world')

    await click('luz-inspector-edit-ref')
    await click('luz-crossref-remove')
    expect(pieces()).toEqual([['see there and '], ['here', 'crossRef sec-1']])
  })

  it('goes to the target, also in a tab that is open already', async () => {
    await open(p(text('self', ref('here', 'n1'))), { type: 'paragraph', attrs: { anchorId: 'here' }, content: [text('Target')] }, p(text('other', ref('sec-1'))))
    await click('luz-toggle-inspector')
    await click('luz-inspector-go')
    expect(editor.state.selection.$from.parent.textContent).toBe('Target')
    expect(document.activeElement).toBe(editor.view.dom)
    // Ctrl+Click does the same.
    editor.commands.setTextSelection(2)
    w.get('[data-type="cross-ref"]').element.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ctrlKey: true }))
    await flushPromises()
    expect(editor.state.selection.$from.parent.textContent).toBe('Target')
    editor.commands.setTextSelection(18)
    await flushPromises()
    await click('luz-inspector-go')
    const { root } = useLayoutStore()
    expect(root.type === 'tabGroup' && root.tabs.map((t) => [t.targetId, t.id === root.activeTabId])).toEqual([['n1', false], ['n2', true]])
  })

  it('shows the anchor of a new tab only once its text is in the page', async () => {
    const scrolled: boolean[] = []
    Object.assign(Element.prototype, { scrollIntoView(this: Element) { scrolled.push(this.isConnected) } })
    requestAnchor(`t${tabs + 1}`, 'here')
    await open(p(text('Start')), { type: 'paragraph', attrs: { anchorId: 'here' }, content: [text('Target')] })
    Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
    expect(editor.state.selection.$from.parent.textContent).toBe('Target')
    expect(document.activeElement).toBe(editor.view.dom)
    expect(scrolled).toEqual([true])
  })
})

describe('LinkDialog', () => {
  it('refuses addresses that are not http, https or mailto', async () => {
    await open()
    editor.commands.setTextSelection({ from: 1, to: 6 })
    await click('luz-toolbar-externalLink')
    for (const bad of ['', 'javascript:alert(1)', ' JavaScript:alert(1)', 'data:text/html,x', 'file:///etc/passwd', 'no address', 'https:']) {
      await at('luz-link-url').setValue(bad)
      await submit('luz-link-dialog')
      expect(at('luz-link-problem').exists()).toBe(true)
      expect(pieces()).toEqual([['Hello world']])
    }
    await at('luz-link-url').setValue('example.com/a')
    expect(at('luz-link-problem').exists()).toBe(false)
    await submit('luz-link-dialog')
    expect(pieces()).toEqual([['Hello', 'externalLink https://example.com/a'], [' world']])
  })

  it('edits the whole link around the cursor or a part of it, keeps its title, and removes it', async () => {
    await open(p(text('a '), text('li', link('https://old.org', { title: 'T' })), text('nk', link('https://old.org', { title: 'T' }), { type: 'bold' }), text(' z'), text('x', link('https://old.org', { title: 'T' }))))
    editor.commands.setTextSelection({ from: 4, to: 6 })
    await click('luz-toolbar-externalLink')
    expect((at('luz-link-url').element as HTMLInputElement).value).toBe('https://old.org')
    await at('luz-link-url').setValue('mailto:a@b.org')
    await submit('luz-link-dialog')
    expect(pieces().map((x) => [x[0], x.find((m) => m!.startsWith('externalLink'))])).toEqual([
      ['a ', undefined], ['li', 'externalLink mailto:a@b.org'], ['nk', 'externalLink mailto:a@b.org'], [' z', undefined], ['x', 'externalLink https://old.org'],
    ])
    expect(JSON.stringify(editor.getJSON())).toContain('"url":"mailto:a@b.org","title":"T"')
    editor.commands.setTextSelection(3)
    await click('luz-toolbar-externalLink')
    await click('luz-link-remove')
    expect(pieces()).toEqual([['a li'], ['nk', 'bold'], [' z'], ['x', 'externalLink https://old.org']])
    // Also with the cursor at the end of the paragraph.
    editor.commands.setTextSelection(10)
    await click('luz-toolbar-externalLink')
    await click('luz-link-remove')
    expect(pieces().at(-1)).toEqual([' zx'])
  })

  it('replaces a cross-reference, spans paragraphs, and leaves a footnote in between alone', async () => {
    const footnote = { type: 'footnote', attrs: { id: '01JXXXXXXXXXXXXXXXXXXXFN01' }, content: [text('note')] }
    await open(p(text('one', ref('sec-1')), footnote, text('two')), p(text('three')))
    editor.commands.selectAll()
    await click('luz-toolbar-externalLink')
    await at('luz-link-url').setValue('https://e.org')
    await submit('luz-link-dialog')
    expect(pieces()).toEqual([['one', 'externalLink https://e.org'], ['footnote'], ['two', 'externalLink https://e.org']])
    expect(pieces(1)).toEqual([['three', 'externalLink https://e.org']])
    expect(JSON.stringify(editor.getJSON().content![0]!.content![1])).not.toContain('externalLink')
  })

  it('is not on offer for a selected image, and is inert behind the question about quitting', async () => {
    await open(p(text('Hello')), { type: 'sceneBreak' })
    editor.commands.setNodeSelection(7)
    await flushPromises()
    expect(at('luz-toolbar-externalLink').attributes('disabled')).toBeDefined()
    editor.commands.setTextSelection(3)
    await flushPromises()
    await click('luz-toolbar-externalLink')
    expect(modalOpen.value).toBe(true)
    modalsCovered.value = true
    await flushPromises()
    expect(page.find('.luz-modal').attributes('inert')).toBeDefined()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(at('luz-modal').exists()).toBe(true)
    modalsCovered.value = false
  })

  it('completes a site or mail address', () => {
    expect(['example.com', 'www.a.org/x?y', 'a@b.org', 'HTTP://x', 'file:x.y', 'a b.c', 'word', '', 'example.com:8080/a', 'javascript:a.b', 'mailto:a@b.org', 'a@b.org:80'].map(completeUrl)).toEqual([
      'https://example.com', 'https://www.a.org/x?y', 'mailto:a@b.org', 'HTTP://x', 'file:x.y', 'a b.c', 'word', '', 'https://example.com:8080/a', 'javascript:a.b', 'mailto:a@b.org', 'mailto:a@b.org:80',
    ])
  })
})

describe('the anchors store', () => {
  const event = (nodeId: string) => saved({ topic: 'document:updated', seq: 1, originWindowId: 'main', payload: { nodeId, revision: 2 } })
  const reads = () => calls.filter((c) => c === 'ListAllAnchors').length

  it('reads the list only when something needs it, and again when an anchor may have changed', async () => {
    await open()
    const store = useAnchorsStore()
    vi.useFakeTimers()
    const wait = () => vi.advanceTimersByTimeAsync(RELOAD_DELAY_MS)
    event('n2')
    await wait()
    expect(reads()).toBe(0)
    expect(store.isBroken('n2', 'gone')).toBe(false) // not known yet
    await wait()
    expect(reads()).toBe(1)
    expect([store.isBroken('n2', 'gone'), store.isBroken('n2', 'sec-1')]).toEqual([true, false])

    // This chapter is open: the list is read again only when its anchors differ.
    anchors = anchors.slice(1)
    await store.load()
    event('n1')
    await wait()
    expect(reads()).toBe(2)
    useDocumentsStore().get('n1')!.document!.doc.content![0]!.attrs = { anchorId: 'new' }
    event('n1')
    await wait()
    expect(reads()).toBe(3)
    event('n2')
    event('n2')
    event('n2')
    await wait()
    expect(reads()).toBe(4)
    const workspace = useWorkspaceStore()
    workspace.manifest = { ...workspace.manifest!, tree: [chapter('n1', 'One')] }
    await wait()
    expect(reads()).toBe(5)
  })

  /** Makes the next read of the list wait until the function is called. */
  const hold = () => {
    let release!: () => void
    answers.push(new Promise((resolve) => (release = resolve)))
    return async () => {
      release()
      await flushPromises()
    }
  }

  it('keeps the newer list when the answer to an older read comes later', async () => {
    await open()
    const store = useAnchorsStore()
    const [first, second] = [hold(), hold()]
    void store.load()
    anchors = anchors.slice(0, 1)
    void store.load()
    await second()
    expect(store.list).toHaveLength(1)
    await first()
    expect(store.list).toHaveLength(1)
  })

  it('forgets the list, and a read in progress, when the project changes', async () => {
    await open()
    const store = useAnchorsStore()
    const workspace = useWorkspaceStore()
    const change = async (projectId: string) => {
      project = { ...workspace.manifest!, projectId }
      await workspace.init()
      expect(workspace.manifest?.projectId).toBe(projectId)
    }
    await store.load()
    expect(store.list).not.toBeNull()
    await change('p2')
    expect(store.list).toBeNull()
    const answer = hold()
    void store.load()
    await change('p3')
    await answer()
    expect(store.list).toBeNull()
  })

  it('saves what was typed before it reads the list again', async () => {
    await open()
    editor.commands.insertContentAt(1, 'New ')
    calls = []
    await useAnchorsStore().refresh()
    expect(calls).toEqual(['SaveNodeDocument', 'ListAllAnchors'])
  })

  it('finds the anchors that Go finds', () => {
    const doc = { type: 'doc', content: [
      { type: 'heading', attrs: { anchorId: 'h' }, content: [text('x', { type: 'semanticSpan', attrs: { anchorId: 's' } }), { type: 'annotationAnchor', attrs: { anchorId: 'no' } }] },
      { type: 'blockquote', attrs: { anchorId: null }, content: [{ type: 'paragraph', attrs: { anchorId: 'q' } }] },
      { type: 'paragraph', content: [text('y', ref('target'))] },
    ] }
    expect([...anchorIdsOf(doc)]).toEqual(['h', 's', 'q'])
  })
})
