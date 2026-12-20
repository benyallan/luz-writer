import { afterEach, describe, expect, it, vi } from 'vitest'
import { Editor } from '@tiptap/vue-3'
import { createSchemaExtensions } from '../schema'
import { findAnchor, requestAnchor, revealAnchor, takeAnchor } from '../revealAnchor'

const text = (t: string, anchorId?: string) => ({
  type: 'text', text: t, ...(anchorId ? { marks: [{ type: 'semanticSpan', attrs: { anchorId, role: 'term' } }] } : {}),
})
const CONTENT = {
  type: 'doc',
  content: [
    { type: 'paragraph', content: [text('First')] },
    { type: 'paragraph', attrs: { anchorId: 'p2' }, content: [text('Second '), text('span', 's1'), text(' end')] },
    { type: 'bookImage', attrs: { anchorId: 'fig', assetPath: 'assets/a.png' } },
  ],
}

let editor: Editor | null = null
function create(): Editor {
  editor = new Editor({ extensions: createSchemaExtensions(), content: CONTENT })
  return editor
}

afterEach(() => {
  editor?.destroy()
  editor = null
  vi.restoreAllMocks()
})

describe('revealAnchor', () => {
  it('a request is taken once, by its own tab', () => {
    requestAnchor('t1', 'a')
    expect(takeAnchor('t2')).toBeUndefined()
    expect(takeAnchor('t1')).toBe('a')
    expect(takeAnchor('t1')).toBeUndefined()
  })

  it('puts the cursor at a block, a span and an image, and leaves the text alone', () => {
    const ed = create()
    const before = ed.getJSON()
    const updated = vi.fn()
    ed.on('update', updated)
    expect(revealAnchor(ed, 'p2')).toBe(true)
    expect(ed.state.selection.$from.parent.textContent).toBe('Second span end')
    expect(ed.state.selection.$from.parentOffset).toBe(0)
    expect(revealAnchor(ed, 's1')).toBe(true)
    expect(ed.state.selection.$from.parentOffset).toBe('Second '.length)
    expect(revealAnchor(ed, 'fig')).toBe(true)
    expect(ed.state.selection.from).toBe(findAnchor(ed.state.doc, 'fig'))
    expect(ed.getJSON()).toEqual(before)
    expect(updated).not.toHaveBeenCalled()
  })

  it('does nothing for an anchor the text does not have', () => {
    const ed = create()
    const { from } = ed.state.selection
    expect(revealAnchor(ed, 'gone')).toBe(false)
    expect(ed.state.selection.from).toBe(from)
  })
})
