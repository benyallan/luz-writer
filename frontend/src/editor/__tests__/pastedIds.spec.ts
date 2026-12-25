import { Editor, type JSONContent } from '@tiptap/core'
import { NodeSelection, TextSelection } from '@tiptap/pm/state'
import { afterEach, describe, expect, it } from 'vitest'
import { createSchemaExtensions } from '../schema'

// LW-258: content pasted from another chapter brings no anchor and no annotation anchor.

const A = '01HZZZZZZZZZZZZZZZZZZZZZZA'
const B = '01HZZZZZZZZZZZZZZZZZZZZZZB'
const FN = '01HZZZZZZZZZZZZZZZZZZZZZZ1'

const text = (t: string, ...marks: JSONContent[]): JSONContent => ({ type: 'text', text: t, ...(marks.length ? { marks } : {}) }) as JSONContent
const span = (attrs: object): JSONContent => ({ type: 'semanticSpan', attrs })
const para = (t: string, attrs = {}): JSONContent => ({ type: 'paragraph', attrs, content: [text(t)] })

/** One paragraph with every kind of id. */
const RICH: JSONContent = {
  type: 'paragraph',
  attrs: { anchorId: 'p1', role: 'epigraph' },
  content: [
    text('plain '),
    text('only', span({ anchorId: 's1' })),
    text(' and '),
    text('coloured', span({ anchorId: 's2', textColor: '#112233' }), { type: 'bold' }),
    { type: 'annotationAnchor', attrs: { id: 'k1' } },
    { type: 'footnote', attrs: { id: FN }, content: [text('note', span({ anchorId: 's3' }))] },
  ],
}

const editors: Editor[] = []
afterEach(() => {
  while (editors.length > 0) editors.pop()?.destroy()
})

function makeEditor(documentId: string | undefined, ...content: JSONContent[]): Editor {
  const editor = new Editor({ extensions: createSchemaExtensions(documentId ? { documentId } : {}), content: { type: 'doc', content } })
  editors.push(editor)
  return editor
}

/** The clipboard HTML of from..to, as the copy, cut and drag handlers of the editor make it. */
const copied = (editor: Editor, from = 0, to = editor.state.doc.content.size): string =>
  editor.view.serializeForClipboard(editor.state.doc.slice(from, to)).dom.innerHTML

function pasteAtEnd(editor: Editor, html: string): void {
  editor.view.dispatch(editor.state.tr.setSelection(TextSelection.atEnd(editor.state.doc)))
  editor.view.pasteHTML(html, new Event('paste') as ClipboardEvent) // jsdom has no ClipboardEvent
}

const json = (editor: Editor): string => JSON.stringify(editor.getJSON())
const ANCHORS = /"anchorId":"[^"]+"|annotationAnchor/g

describe('content pasted from another chapter (LW-258)', () => {
  it('loses its anchors at every level and its annotation anchors, and nothing else', () => {
    const from = makeEditor(A, RICH, { type: 'blockquote', attrs: { anchorId: 'q1' }, content: [para('quoted', { anchorId: 'q2' })] })
    const to = makeEditor(B, para('mine', { anchorId: 'mine' }), { type: 'paragraph' })
    pasteAtEnd(to, copied(from))
    expect(json(to).match(ANCHORS)).toEqual(['"anchorId":"mine"'])

    const [, rich, quote] = to.getJSON().content!
    expect(rich!.attrs).toMatchObject({ role: 'epigraph', anchorId: null })
    expect(rich!.content!.map((n) => n.text ?? n.type)).toEqual(['plain only and ', 'coloured', 'footnote'])
    expect(rich!.content![1]!.marks!.map((m) => m.type).sort()).toEqual(['bold', 'semanticSpan'])
    expect(rich!.content![1]!.marks!.find((m) => m.type === 'semanticSpan')!.attrs).toMatchObject({ textColor: '#112233', anchorId: null })
    expect(rich!.content![2]!.content![0]!.text).toBe('note')
    expect(quote!.type).toBe('blockquote')
  })

  it('part of a paragraph loses its anchors too', () => {
    const from = makeEditor(A, RICH)
    const to = makeEditor(B, para('mine'))
    pasteAtEnd(to, copied(from, 7, 21))
    expect(to.getText()).toBe('mineonly and colou')
    expect(json(to).match(ANCHORS)).toBeNull()
  })

  it('HTML with no source, such as an older copy, loses them', () => {
    const from = makeEditor(undefined, RICH)
    const html = copied(from)
    expect(html).not.toContain('data-luz-source')
    const to = makeEditor(B, { type: 'paragraph' })
    pasteAtEnd(to, html)
    expect(to.getText()).toContain('coloured')
    expect(json(to).match(ANCHORS)).toBeNull()
  })

  it('a paste from another chapter does not affect the next one from this chapter', () => {
    const from = makeEditor(A, RICH)
    const to = makeEditor(B, para('mine', { anchorId: 'mine' }), { type: 'paragraph' })
    const mine = copied(to, 0, 6)
    pasteAtEnd(to, copied(from))
    to.view.dispatch(to.state.tr.delete(0, 6))
    pasteAtEnd(to, mine)
    expect(json(to).match(ANCHORS)).toEqual(['"anchorId":"mine"'])
  })
})

describe('content pasted in its own chapter', () => {
  it('a block dragged inside the editor keeps its ids, even after a paste from another chapter', () => {
    const editor = makeEditor(B, RICH, { type: 'paragraph' })
    pasteAtEnd(editor, copied(makeEditor(A, para('theirs'))))
    // A drop from the same view passes its slice here with no HTML.
    const slice = editor.state.doc.slice(0, 10)
    expect(editor.view.someProp('transformPasted', (f) => f(slice, editor.view, false))).toBe(slice)
  })

  it('a block dragged inside the editor keeps its ids after a paste that failed (LW-262)', () => {
    const editor = makeEditor(B, RICH, { type: 'paragraph' })
    // An item that starts with a list cannot be closed: ProseMirror throws after reading the HTML.
    const broken = '<li data-luz-source="A" data-pm-slice="4 0 []"><ul><li><p>deep</p></li></ul></li>'
    expect(() => pasteAtEnd(editor, broken)).toThrow('invalid content')
    editor.view.dom.dispatchEvent(new Event('dragstart', { bubbles: true, cancelable: true }))
    const slice = editor.state.doc.slice(0, 10)
    expect(editor.view.someProp('transformPasted', (f) => f(slice, editor.view, false))).toBe(slice)
  })

  it('cut and paste keeps every id, in the same editor and in a new one', () => {
    const editor = makeEditor(A, RICH, para('last'))
    const size = editor.state.doc.firstChild!.nodeSize
    const html = copied(editor, 0, size)
    const before = editor.getJSON().content![0]
    editor.view.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, 0)).deleteSelection())
    expect(json(editor).match(ANCHORS)).toBeNull()

    for (const target of [editor, makeEditor(A, para('reopened'))]) {
      target.view.dispatch(target.state.tr.insert(target.state.doc.content.size, target.schema.nodes.paragraph!.create()))
      pasteAtEnd(target, html)
      expect(target.getJSON().content!.at(-1)).toEqual(before)
    }
  })

  it('a copy loses only the ids that the original keeps', () => {
    const editor = makeEditor(A, RICH, { type: 'paragraph' })
    pasteAtEnd(editor, copied(editor, 0, editor.state.doc.firstChild!.nodeSize))
    expect(editor.state.doc.childCount).toBe(2)
    expect(json(editor).match(ANCHORS)).toEqual(['"anchorId":"p1"', '"anchorId":"s1"', '"anchorId":"s2"', 'annotationAnchor', '"anchorId":"s3"'])
  })
})
