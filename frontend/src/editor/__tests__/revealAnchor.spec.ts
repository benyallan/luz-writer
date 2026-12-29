import { afterEach, describe, expect, it, vi } from 'vitest'
import { Editor } from '@tiptap/vue-3'
import { createSchemaExtensions } from '../schema'
import { findAnchor, placeOfCursor, requestAnchor, revealAnchor, scrollToAnchor, scrollToPos, takeAnchor } from '../revealAnchor'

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

  it('knows where the cursor is (LW-097)', () => {
    const ed = create()
    const at = (pos: number) => {
      ed.commands.setTextSelection(pos)
      return placeOfCursor(ed.state)
    }
    const [p2, s1, fig] = ['p2', 's1', 'fig'].map((id) => findAnchor(ed.state.doc, id)!) as [number, number, number]
    expect(at(2)).toEqual({ anchorId: null, pos: 0 })
    expect(at(s1 - 2)).toEqual({ anchorId: 'p2', pos: p2 })
    expect(at(s1 + 2)).toEqual({ anchorId: 's1', pos: s1 })
    expect(at(s1 + 6)).toEqual({ anchorId: 'p2', pos: p2 })
    ed.commands.setTextSelection({ from: s1 - 2, to: s1 + 2 })
    expect(placeOfCursor(ed.state)?.anchorId).toBe('s1') // the end that moves
    revealAnchor(ed, 'fig')
    expect(placeOfCursor(ed.state)).toEqual({ anchorId: 'fig', pos: fig })
    ed.commands.selectAll()
    expect(placeOfCursor(ed.state)).toBeNull()

    ed.commands.setContent({ type: 'doc', content: [{ type: 'blockquote', attrs: { anchorId: 'q' }, content: [
      { type: 'paragraph', content: [text('One')] }, { type: 'paragraph', content: [text('Two')] },
      { type: 'paragraph', attrs: { anchorId: 'inner' }, content: [text('Three')] },
    ] }] })
    expect(at(8)).toEqual({ anchorId: 'q', pos: 6 })
    expect(at(13)).toEqual({ anchorId: 'inner', pos: 11 })
  })

  it('scrolls to a place and leaves the cursor alone (LW-097)', () => {
    const ed = create()
    const { from } = ed.state.selection
    const scrolled: Element[] = []
    Object.assign(Element.prototype, { scrollIntoView(this: Element) { scrolled.push(this) } })
    try {
      scrollToAnchor(ed, 'p2')
      scrollToAnchor(ed, 'gone')
      scrollToPos(ed, 0)
      scrollToPos(ed, 10_000)
    } finally {
      Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
    }
    expect(scrolled.map((e) => e.textContent)).toEqual(['Second span end', 'First'])
    expect(ed.state.selection.from).toBe(from)
  })

  it('does nothing for an anchor the text does not have', () => {
    const ed = create()
    const { from } = ed.state.selection
    expect(revealAnchor(ed, 'gone')).toBe(false)
    expect(ed.state.selection.from).toBe(from)
  })
})
