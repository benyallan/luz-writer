import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { Editor, JSONContent } from '@tiptap/core'
import { NodeSelection } from '@tiptap/pm/state'
import type { EditorView } from '@tiptap/pm/view'
import { setTransport } from '../../bridge'
import FootnotePopover from '../../components/editor/FootnotePopover.vue'
import NodeEditorTab from '../../components/editor/NodeEditorTab.vue'
import { useDocumentsStore } from '../../stores/documents'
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
    expect(document.activeElement).toBe(editor.view.dom)
    expect(editor.state.selection.from).toBe(4)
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

  it('a note that goes away elsewhere does not take the focus', async () => {
    await open(p(text('one'), note(text('x'))))
    await marker()
    const field = document.body.appendChild(document.createElement('input'))
    field.focus()
    editor.view.dispatch(editor.state.tr.delete(4, 7))
    await flushPromises()
    expect(popover().exists()).toBe(false)
    expect(document.activeElement).toBe(field)
    field.remove()
  })

  it('an empty note goes away only after the click that leaves it, so the click still counts', async () => {
    const B = '01J8ZQ6E2H5XKQ3M4N5P6R7S9B'
    await open(p(text('one'), note(), text('two'), { type: 'footnote', attrs: { id: B, pluginData: {} }, content: [text('b')] }))
    await marker()
    // Not in the middle of what gives the chapter the focus, either.
    editor.view.focus()
    expect(shape()).toEqual(['one', [], 'two', ['b']])
    inner().focus()
    await flushPromises()
    expect(popover().exists()).toBe(true)

    const press = async (id: string) => {
      const target = w.get(`[data-id="${id}"]`).element
      target.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }))
      editor.view.focus()
      await flushPromises()
      expect(shape()).toEqual(['one', [], 'two', ['b']])
      target.dispatchEvent(new MouseEvent('mouseup', { bubbles: true }))
      target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
      await new Promise((r) => setTimeout(r, 5))
      await flushPromises()
    }
    await press(ID) // its own marker: the author goes on with it
    expect(document.activeElement).toBe(inner().dom)
    await press(B)
    expect(shape()).toEqual(['onetwo', ['b']])
    expect(inner().dom.textContent).toBe('b')
    expect(document.activeElement).toBe(inner().dom)
  })

  it('an empty note goes away after a click in the text', async () => {
    await open(p(text('one'), note(), text('two')))
    await marker()
    editor.view.dom.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true }))
    editor.view.focus()
    await flushPromises()
    expect(shape()).toEqual(['one', [], 'two'])
    editor.view.dom.dispatchEvent(new MouseEvent('mouseup', { bubbles: true }))
    await vi.waitFor(() => expect(shape()).toEqual(['onetwo']))
    expect(popover().exists()).toBe(false)
  })

  it('moves with the width of the text', async () => {
    const seen: { move: () => void; of: Element }[] = []
    vi.stubGlobal('ResizeObserver', class {
      constructor(readonly move: () => void) {}
      observe(of: Element) { seen.push({ move: this.move, of }) }
      disconnect() { seen.length = 0 }
    })
    await open(p(text('one'), note(text('x'))))
    await marker()
    const mine = seen.filter((s) => s.of === editor.view.dom.parentElement)
    expect(mine).toHaveLength(1)
    vi.spyOn(w.get('[data-id]').element, 'getBoundingClientRect').mockReturnValue(new DOMRect(100, 50, 10, 10))
    vi.spyOn(popover().element as HTMLElement, 'offsetParent', 'get').mockReturnValue(document.body)
    vi.spyOn(editor.view.dom.parentElement!, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 800, 600))
    mine[0]!.move()
    await flushPromises()
    expect((popover().element as HTMLElement).style.left).toBe('76px')
    await key('Escape')
    expect(seen).toHaveLength(0)
    vi.unstubAllGlobals()
  })

  it('keeps the cursor of another pane at its place in the text, never inside a note', async () => {
    await open(p(text('one'), note(text('x')), text('two')))
    const documents = useDocumentsStore()
    const from = async (at: number, ...now: JSONContent[]) => {
      editor.commands.setTextSelection(at)
      documents.update('n1', { type: 'doc', content: now } as never, 'another pane')
      await flushPromises()
      return editor.state.selection.from
    }
    // Just after the note (4..7), which gets longer, then shorter.
    expect(await from(7, p(text('one'), note(text('x and more')), text('two')))).toBe(16)
    expect(await from(16, p(text('one'), note(text('x')), text('two')))).toBe(7)
    expect(await from(8, p(text('zero one'), note(text('x')), text('two')))).toBe(13)
    expect(await from(2, p(text('zero one'), note(text('x')), text('two!')))).toBe(2)
    // Text that comes in right at the cursor goes after it.
    expect(await from(2, p(text('z...ero one'), note(text('x')), text('two!')))).toBe(2)
    // A cursor in text that is deleted goes to where it was, also among equal letters.
    await from(1, p(text('aaaa end')))
    expect(await from(4, p(text('aa end')))).toBe(3)
    await from(1, p(text('zero one'), note(text('x')), text('two!')))
    // The place is gone: a note is there now.
    expect(await from(6, p(text('zer'), note(text('long text'))))).toBe(15)
  })

  it('opening at an anchor in a note selects its marker', async () => {
    requestAnchor(`f${tabs + 1}`, 'deep')
    await open(p(text('one'), note(text('in '), text('here', span('deep')))))
    expect((editor.state.selection as NodeSelection).node.type.name).toBe('footnote')
  })
})
