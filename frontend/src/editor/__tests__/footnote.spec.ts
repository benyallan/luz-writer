import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { Editor, JSONContent } from '@tiptap/core'
import { NodeSelection } from '@tiptap/pm/state'
import type { EditorView } from '@tiptap/pm/view'
import { setTransport } from '../../bridge'
import FootnotePopover from '../../components/editor/FootnotePopover.vue'
import NodeEditorTab from '../../components/editor/NodeEditorTab.vue'
import { useAnchorsStore } from '../../stores/anchors'
import { requestAnchor } from '../revealAnchor'
import { canInsertFootnote, insertFootnote } from '../commands/footnote'

const ID = '01J8ZQ6E2H5XKQ3M4N5P6R7S8T'
const ULID = /^[0-7][0-9A-HJKMNP-TV-Z]{25}$/
type Marks = NonNullable<JSONContent['marks']>
const text = (value: string, ...marks: Marks): JSONContent => ({ type: 'text', text: value, ...(marks.length ? { marks } : {}) })
const p = (...content: JSONContent[]): JSONContent => ({ type: 'paragraph', content })
const note = (...content: JSONContent[]): JSONContent => ({ type: 'footnote', attrs: { id: ID, pluginData: {} }, content })
const span = (anchorId: string) => ({ type: 'semanticSpan', attrs: { anchorId } })

let content: JSONContent[]
let saved: JSONContent[]
let w: VueWrapper
let editor: Editor
let tabs = 0

beforeEach(() => {
  // jsdom has no layout; the editors ask where the cursor is.
  Object.assign(Range.prototype, { getClientRects: () => [], getBoundingClientRect: () => new DOMRect() })
  saved = []
  setActivePinia(createPinia())
  setTransport({
    call: async <T>(method: string, args: unknown[]) => {
      if (method.endsWith('LoadNodeDocument')) {
        return { document: { schemaVersion: '1.0.0', nodeId: args[0], doc: { type: 'doc', content }, annotations: [], pluginData: {} }, revision: 1 } as T
      }
      if (method.endsWith('SaveNodeDocument')) saved.push((args.find((a) => typeof a === 'object' && a !== null && 'doc' in a) as { doc: JSONContent }).doc)
      if (method.endsWith('ListAllAnchors') || method.endsWith('GetInspectorSchema')) return [] as T
      return 2 as T
    },
    on: () => () => {},
  })
})

afterEach(() => {
  w.unmount()
  useAnchorsStore().$dispose()
  setTransport(null)
  Reflect.deleteProperty(Range.prototype, 'getClientRects')
  Reflect.deleteProperty(Range.prototype, 'getBoundingClientRect')
})

async function open(...blocks: JSONContent[]): Promise<void> {
  content = blocks
  const tab = { id: `f${(tabs += 1)}`, kind: 'node-editor' as const, targetId: 'n1', title: 'One', pinned: false }
  w = mount(NodeEditorTab, { props: { tab, groupId: 'g' }, attachTo: document.body })
  await flushPromises()
  editor = (w.get('.luz-node-editor__content').element as HTMLElement & { editor: Editor }).editor
}

const popover = () => w.find('[data-testid="luz-footnote-popover"]')
const inner = (): EditorView => (w.getComponent(FootnotePopover).vm as unknown as { note: { view: EditorView } }).note.view
const click = async (id: string) => {
  await w.get(`[data-testid="${id}"]`).trigger('click')
  await flushPromises()
}
const marker = async () => {
  w.get('[data-type="footnote"]').element.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
  await flushPromises()
}
const key = async (name: string, more: KeyboardEventInit = {}) => {
  w.get('.luz-footnote-text').element.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, ...more }))
  await flushPromises()
}
const write = (value: string) => inner().dispatch(inner().state.tr.insertText(value))
/** The first paragraph: texts, and the notes as arrays. */
const shape = (nodes = editor.getJSON().content![0]!.content ?? []): unknown[] =>
  nodes.map((n) => (n.type === 'footnote' ? shape(n.content ?? []) : (n.text ?? n.type)))

describe('insertFootnote', () => {
  it('puts a note with a ULID right after the selection and opens it, with the focus', async () => {
    await open(p(text('Hello world')))
    editor.commands.setTextSelection({ from: 1, to: 6 })
    await click('luz-toolbar-footnote')
    expect(shape()).toEqual(['Hello', [], ' world'])
    const made = editor.state.doc.nodeAt(6)!
    expect(made.attrs).toMatchObject({ id: expect.stringMatching(ULID) as string, pluginData: {} })
    expect(document.activeElement).toBe(inner().dom)
    write('A note')
    expect(shape()).toEqual(['Hello', ['A note'], ' world'])
    await key('Enter')
    expect(popover().exists()).toBe(false)
    expect(document.activeElement).toBe(editor.view.dom)
    editor.commands.insertContent('!')
    expect(shape()).toEqual(['Hello', ['A note'], '! world'])
  })

  it('stays in the span around it, whose anchor would be lost otherwise, and out of a link', async () => {
    await open(p(text('abcd', span('here'))), p(text('link', { type: 'externalLink', attrs: { url: 'https://e.org' } })))
    editor.commands.setTextSelection(3)
    editor.view.dispatch(insertFootnote(editor.state)!.tr)
    const nodes = editor.getJSON().content![0]!.content!
    expect(nodes.map((n) => n.marks?.[0]?.attrs?.anchorId as string)).toEqual(['here', 'here', 'here'])
    expect((editor.state.selection as NodeSelection).node.type.name).toBe('footnote')
    editor.commands.setTextSelection(11)
    editor.view.dispatch(insertFootnote(editor.state)!.tr)
    expect(editor.getJSON().content![1]!.content![1]).not.toHaveProperty('marks')
  })

  it('is not in a span that ends before it', async () => {
    await open(p(text('ab', span('here')), text('cd')))
    editor.commands.setTextSelection(3)
    editor.view.dispatch(insertFootnote(editor.state)!.tr)
    expect(editor.getJSON().content![0]!.content![1]).not.toHaveProperty('marks')
  })

  it('is not on offer where there is no text', async () => {
    await open(p(text('Hello')), { type: 'sceneBreak' })
    editor.commands.setNodeSelection(7)
    await flushPromises()
    expect(canInsertFootnote(editor.state)).toBe(false)
    expect(insertFootnote(editor.state)).toBeNull()
    expect(w.get('[data-testid="luz-toolbar-footnote"]').attributes('disabled')).toBeDefined()
  })
})

describe('FootnotePopover', () => {
  it('opens a note by a click, by Enter on it and by the toolbar button', async () => {
    await open(p(text('one'), note(text('old')), text('two')))
    expect(w.get('.luz-footnote').attributes('title')).toBe('old')
    await marker()
    expect(inner().dom.textContent).toBe('old')
    await key('Escape')
    expect(popover().exists()).toBe(false)
    editor.view.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, 4)))
    editor.view.dom.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await flushPromises()
    expect(popover().exists()).toBe(true)
    expect(editor.state.doc.childCount).toBe(1)
    await click('luz-footnote-done')
    editor.view.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, 4)))
    await click('luz-toolbar-footnote')
    expect(popover().exists()).toBe(true)
    expect(shape()).toEqual(['one', ['old'], 'two'])
  })

  it.each(['Enter', 'Escape', 'click in the text', 'closed tab'])('removes an empty note: %s', async (how) => {
    await open(p(text('one'), note(text('  '), { type: 'hardBreak' }), text('two')))
    await marker()
    if (how === 'closed tab') {
      w.unmount()
      await flushPromises()
      expect(saved.at(-1)!.content![0]!.content!.map((n) => n.text)).toEqual(['onetwo'])
      return
    }
    if (how === 'click in the text') editor.view.focus()
    else await key(how)
    await flushPromises()
    expect(shape()).toEqual(['onetwo'])
    expect(popover().exists()).toBe(false)
    expect(document.activeElement).toBe(editor.view.dom)
    if (how !== 'click in the text') expect(editor.state.selection.from).toBe(4)
  })

  it('keeps a note that has text, or the place of an annotation, when the author goes on', async () => {
    await open(p(text('one'), note({ type: 'annotationAnchor', attrs: { id: 'a1' } })))
    await marker()
    await key('Enter')
    expect(shape()).toEqual(['one', ['annotationAnchor']])
    await marker()
    write('x')
    editor.commands.setTextSelection(2)
    editor.view.focus()
    await flushPromises()
    expect(popover().exists()).toBe(false)
    expect(editor.state.selection.from).toBe(2)
  })

  it('takes marks and line breaks, and no blocks and no other note', async () => {
    await open(p(text('one'), note(text('bold'))))
    await marker()
    const view = inner()
    await key('a', { ctrlKey: true })
    await click('luz-footnote-bold')
    expect(w.get('[data-testid="luz-footnote-bold"]').attributes('aria-pressed')).toBe('true')
    expect(editor.getJSON().content![0]!.content![1]!.content![0]!.marks).toMatchObject([{ type: 'bold' }])
    await click('luz-footnote-bold')
    view.pasteHTML('<h1>Title</h1><ul><li><p>item <em>x</em></p></li></ul><p>end<span data-type="footnote" data-id="01J8ZQ6E2H5XKQ3M4N5P6R7S9A">deep</span></p>', new Event('paste') as ClipboardEvent)
    expect(shape()).toEqual(['one', ['Title item ', 'x', ' enddeep']])
    await key('Enter', { shiftKey: true })
    write('z')
    expect(shape()).toEqual(['one', ['Title item ', 'x', ' enddeep', 'hardBreak', 'z']])
    view.pasteHTML('<p><a href="javascript:alert(1)">bad</a></p>', new Event('paste') as ClipboardEvent)
    expect(JSON.stringify(editor.getJSON())).not.toContain('externalLink')
    expect(() => editor.state.doc.check()).not.toThrow()
  })

  it('makes a link in the note and comes back to it', async () => {
    await open(p(text('one'), note(text('site'))))
    await marker()
    await key('a', { ctrlKey: true })
    await click('luz-footnote-externalLink')
    const field = document.querySelector<HTMLInputElement>('[data-testid="luz-link-url"]')!
    field.value = 'example.com'
    field.dispatchEvent(new Event('input'))
    document.querySelector('[data-testid="luz-link-dialog"]')!.dispatchEvent(new Event('submit'))
    await flushPromises()
    expect(editor.getJSON().content![0]!.content![1]!.content![0]!.marks).toMatchObject([{ type: 'externalLink', attrs: { url: 'https://example.com' } }])
    expect(document.activeElement).toBe(inner().dom)
    expect(w.get('[data-testid="luz-footnote-externalLink"]').attributes('aria-pressed')).toBe('true')
  })

  it('has the history of the chapter, and closes when the note goes away', async () => {
    await open(p(text('one')))
    editor.commands.setTextSelection(4)
    await click('luz-toolbar-footnote')
    write('first')
    await key('z', { ctrlKey: true })
    expect(shape()).not.toContainEqual(['first'])
    await key('z', { ctrlKey: true }).catch(() => {}) // the popover may be gone already
    expect(shape()).toEqual(['one'])
    expect(popover().exists()).toBe(false)
    editor.commands.redo()
    editor.commands.redo()
    expect(shape()).toEqual(['one', ['first']])
  })

  it('follows a change made elsewhere, and removes the note on request', async () => {
    await open(p(text('one'), note(text('aabaa'))))
    await marker()
    editor.view.dispatch(editor.state.tr.insertText('b', 8).insertText('zero ', 1))
    expect(inner().state.doc.textContent).toBe('aabbaa')
    editor.view.dispatch(editor.state.tr.delete(13, 14))
    expect(inner().state.doc.textContent).toBe('aabaa')
    write('!')
    expect(editor.state.doc.textContent).toContain('zero one')
    expect(shape()[1]).toEqual([inner().state.doc.textContent])
    await click('luz-footnote-remove')
    expect(shape()).toEqual(['zero one'])
    expect(popover().exists()).toBe(false)
    expect(document.activeElement).toBe(editor.view.dom)
  })

  it('opening at an anchor in a note selects its marker', async () => {
    requestAnchor(`f${tabs + 1}`, 'deep')
    await open(p(text('one'), note(text('in '), text('here', span('deep')))))
    expect((editor.state.selection as NodeSelection).node.type.name).toBe('footnote')
  })
})
