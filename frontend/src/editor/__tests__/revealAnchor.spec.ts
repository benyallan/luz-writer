import { afterEach, describe, expect, it, vi } from 'vitest'
import { Editor } from '@tiptap/vue-3'
import { createSchemaExtensions } from '../schema'
import { anchorAtCursor, findAnchor, requestAnchor, revealAnchor, scrollToAnchor, takeAnchor } from '../revealAnchor'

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

  it('knows the anchor the cursor is in (LW-097)', () => {
    const ed = create()
    const at = (pos: number) => {
      ed.commands.setTextSelection(pos)
      return anchorAtCursor(ed.state)
    }
    const span = findAnchor(ed.state.doc, 's1')!
    expect(at(span - 2)).toBe('p2')
    expect(at(span + 2)).toBe('s1')
    expect(at(span + 6)).toBe('p2')
    ed.commands.setTextSelection({ from: span - 2, to: span + 2 })
    expect(anchorAtCursor(ed.state)).toBe('s1') // the end that moves
    revealAnchor(ed, 'fig')
    expect(anchorAtCursor(ed.state)).toBe('fig')
    ed.commands.setContent({ type: 'doc', content: [{ type: 'paragraph', content: [text('No anchor')] }] })
    ed.commands.updateAttributes('paragraph', { anchorId: null })
    expect(at(2)).toBeNull()
  })

  it('scrolls to an anchor and leaves the cursor alone (LW-097)', () => {
    const ed = create()
    const { from } = ed.state.selection
    const scrolled: Element[] = []
    Object.assign(Element.prototype, { scrollIntoView(this: Element) { scrolled.push(this) } })
    try {
      scrollToAnchor(ed, 'p2')
      scrollToAnchor(ed, 'gone')
    } finally {
      Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
    }
    expect(scrolled.map((e) => e.textContent)).toEqual(['Second span end'])
    expect(ed.state.selection.from).toBe(from)
  })

  it('does nothing for an anchor the text does not have', () => {
    const ed = create()
    const { from } = ed.state.selection
    expect(revealAnchor(ed, 'gone')).toBe(false)
    expect(ed.state.selection.from).toBe(from)
  })
})
