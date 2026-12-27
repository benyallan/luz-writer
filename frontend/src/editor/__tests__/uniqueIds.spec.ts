import { Editor, type JSONContent } from '@tiptap/core'
import { closeHistory } from '@tiptap/pm/history'
import { TextSelection } from '@tiptap/pm/state'
import { Node as PMNode, type Slice } from '@tiptap/pm/model'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { schemaExtensions } from '../schema'

// LW-257: no edit leaves two places with one id, which Go refuses to save.

const FN = '01HZZZZZZZZZZZZZZZZZZZZZZ1'
const ULID = /^[0-9A-HJKMNP-TV-Z]{26}$/

const text = (t: string, ...marks: JSONContent[]): JSONContent => ({ type: 'text', text: t, ...(marks.length ? { marks } : {}) }) as JSONContent
const span = (attrs: object): JSONContent => ({ type: 'semanticSpan', attrs })
const para = (t: string, attrs = {}): JSONContent => ({ type: 'paragraph', attrs, content: [text(t)] })
const note = (t: string, id = FN): JSONContent => ({ type: 'footnote', attrs: { id }, content: [text(t)] })

const editors: Editor[] = []
afterEach(() => {
  while (editors.length > 0) editors.pop()?.destroy()
})

function makeEditor(...content: JSONContent[]): Editor {
  const editor = new Editor({ extensions: schemaExtensions, content: { type: 'doc', content } })
  editors.push(editor)
  return editor
}

/** Every id as Go counts it: a span anchor repeated on adjacent siblings counts once. */
function ids(editor: Editor): string[] {
  const out: string[] = []
  const visit = (n: JSONContent): void => {
    const own = (n.attrs?.anchorId ?? n.attrs?.id) as string | null | undefined
    if (own) out.push(own)
    let previous: unknown
    for (const c of n.content ?? []) {
      const anchor = c.marks?.find((m) => m.type === 'semanticSpan')?.attrs?.anchorId as string | null | undefined
      if (anchor && anchor !== previous) out.push(anchor)
      previous = anchor
      visit(c)
    }
  }
  visit(editor.getJSON())
  return out
}

const copy = (editor: Editor, from: number, to: number): Slice => editor.state.doc.slice(from, to)
function paste(editor: Editor, at: number, slice: Slice): void {
  editor.view.dispatch(editor.state.tr.replace(at, at, slice))
}

describe('ids stay unique (LW-257)', () => {
  it('a span with an anchor over a footnote: the note text does not repeat it', () => {
    const editor = makeEditor({ type: 'paragraph', content: [text('ab'), note('note'), text('cd')] })
    editor.chain().setTextSelection({ from: 1, to: 11 }).setMark('semanticSpan', { anchorId: 's1', textColor: '#112233' }).run()
    expect(ids(editor)).toEqual(['s1', FN])
    const [a, fn, b] = editor.getJSON().content![0]!.content!
    for (const n of [a, fn, b]) expect(n!.marks![0]!.attrs).toMatchObject({ anchorId: 's1', textColor: '#112233' })
    expect(fn!.content![0]!.marks![0]!.attrs).toMatchObject({ anchorId: null, textColor: '#112233' })
  })

  it('a span that held only the anchor leaves no empty mark in the note', () => {
    const editor = makeEditor({ type: 'paragraph', content: [text('ab'), note('note'), text('cd')] })
    editor.chain().setTextSelection({ from: 1, to: 11 }).setMark('semanticSpan', { anchorId: 's1' }).run()
    expect(editor.getJSON().content![0]!.content![1]!.content![0]!.marks).toBeUndefined()
  })

  it('a span over two blocks keeps the anchor in the first', () => {
    const editor = makeEditor(para('one'), para('two'))
    editor.chain().selectAll().setMark('semanticSpan', { anchorId: 's1' }).run()
    expect(ids(editor)).toEqual(['s1'])
    expect(editor.getJSON().content![0]!.content![0]!.marks).toHaveLength(1)
  })

  it('a span split by other marks is one span and stays whole', () => {
    const editor = makeEditor({ type: 'paragraph', content: [text('abcdef', span({ anchorId: 's1' }))] })
    editor.chain().setTextSelection({ from: 3, to: 5 }).toggleBold().run()
    const nodes = editor.getJSON().content![0]!.content!
    expect(nodes).toHaveLength(3)
    for (const n of nodes) expect(n.marks!.find((m) => m.type === 'semanticSpan')!.attrs!.anchorId).toBe('s1')
  })

  it.each([
    ['after', 5, ['one', 'one'], ['a1', null]],
    ['before', 0, ['one', 'one'], [null, 'a1']],
  ])('a copy pasted %s the original: the original keeps the anchor, the copy the rest', (_n, at, texts, anchors) => {
    const editor = makeEditor(para('one', { anchorId: 'a1', role: 'chapter', pluginData: { 'org.x': { id: 1 } } }))
    paste(editor, at, copy(editor, 0, 5))
    const blocks = editor.getJSON().content!
    expect(blocks.map((b) => b.content![0]!.text)).toEqual(texts)
    expect(blocks.map((b) => b.attrs!.anchorId)).toEqual(anchors)
    for (const b of blocks) expect(b.attrs).toMatchObject({ role: 'chapter', pluginData: { 'org.x': { id: 1 } } })
  })

  it('cut and paste, and moving a block in one step, keep the anchor', () => {
    const editor = makeEditor(para('one', { anchorId: 'a1' }), para('two'))
    const slice = copy(editor, 0, 5)
    editor.view.dispatch(editor.state.tr.delete(0, 5))
    paste(editor, 5, slice)
    expect(editor.getJSON().content!.map((b) => b.attrs!.anchorId)).toEqual([null, 'a1'])
    const tr = editor.state.tr.delete(5, 10)
    editor.view.dispatch(tr.replace(0, 0, slice))
    expect(editor.getJSON().content!.map((b) => b.attrs!.anchorId)).toEqual(['a1', null])
  })

  it('a pasted copy of a block with everything in it gets its own ids', () => {
    const editor = makeEditor(
      { type: 'bookImage', attrs: { anchorId: 'fig', assetPath: 'assets/a.png' } },
      {
        type: 'semanticContainer',
        attrs: { anchorId: 'box' },
        content: [{ type: 'paragraph', attrs: { anchorId: 'p' }, content: [text('x', span({ anchorId: 's', role: 'term' })), { type: 'annotationAnchor', attrs: { id: 'n1' } }, note('note')] }],
      },
    )
    const before = editor.getJSON().content!
    const size = editor.state.doc.content.size
    paste(editor, size, copy(editor, 0, size))
    const all = ids(editor)
    expect(all.slice(0, 6)).toEqual(['fig', 'box', 'p', 's', 'n1', FN].sort((a, b) => all.indexOf(a) - all.indexOf(b)))
    expect(all).toHaveLength(7)
    expect(all[6]).toMatch(ULID)
    expect(new Set(all).size).toBe(7)
    const after = editor.getJSON().content!
    expect(after.slice(0, 2)).toEqual(before)
    // The invisible annotation mark stays with the original only.
    expect(after[3]!.content![0]!.content!.map((n) => n.type)).toEqual(['text', 'footnote'])
    expect(after[3]!.content![0]!.content![0]!.marks![0]!.attrs).toMatchObject({ anchorId: null, role: 'term' })
  })

  it('lifting the middle block out of a quote keeps its anchor in the first half', () => {
    const editor = makeEditor({ type: 'blockquote', attrs: { anchorId: 'q' }, content: [para('a'), para('b'), para('c')] })
    editor.chain().setTextSelection(6).toggleBlockquote().run()
    expect(editor.getJSON().content!.map((n) => [n.type, n.attrs!.anchorId])).toEqual([['blockquote', 'q'], ['paragraph', null], ['blockquote', null]])
  })

  it('one undo takes back the paste, and redo repeats it', () => {
    const editor = makeEditor(para('one', { anchorId: 'a1' }))
    const before = editor.getJSON()
    editor.view.dispatch(closeHistory(editor.state.tr))
    paste(editor, 0, copy(editor, 0, 5))
    const after = editor.getJSON()
    editor.commands.undo()
    expect(editor.getJSON()).toEqual(before)
    editor.commands.redo()
    expect(editor.getJSON()).toEqual(after)
  })

  it('the cursor and the stored marks stay where the edit left them', () => {
    const editor = makeEditor({ type: 'paragraph', content: [text('abcd', span({ anchorId: 's1' }))] })
    const tr = editor.state.tr.insert(0, editor.state.doc.child(0))
    tr.setSelection(TextSelection.create(tr.doc, 3)).setStoredMarks([editor.schema.mark('bold')])
    editor.view.dispatch(tr)
    expect(ids(editor)).toEqual(['s1'])
    expect(editor.getJSON().content![1]!.content![0]!.marks![0]!.attrs!.anchorId).toBe('s1')
    expect(editor.state.selection.from).toBe(3)
    expect(editor.state.storedMarks?.map((m) => m.type.name)).toEqual(['bold'])
  })

  it('plain text put in the middle of a span leaves the anchor in the first half', () => {
    const editor = makeEditor({ type: 'paragraph', content: [text('abcd', span({ anchorId: 's1', role: 'term' }))] })
    editor.view.dispatch(editor.state.tr.insert(3, editor.schema.text('X')))
    expect(ids(editor)).toEqual(['s1'])
    const [a, x, b] = editor.getJSON().content![0]!.content!
    expect([a!.text, x!.text, b!.text]).toEqual(['ab', 'X', 'cd'])
    expect(a!.marks![0]!.attrs!.anchorId).toBe('s1')
    expect(b!.marks![0]!.attrs).toMatchObject({ anchorId: null, role: 'term' })
  })

  // LW-269: a scan of the whole book on every key is too slow.
  it('typing and deleting do not scan the document', () => {
    const editor = makeEditor(para('one', { anchorId: 'a1' }), { type: 'paragraph', content: [text('two', span({ anchorId: 's1' })), text(' three'), note('note')] })
    const scan = vi.spyOn(PMNode.prototype, 'descendants')
    try {
      const { view } = editor
      view.dispatch(view.state.tr.insertText('X', 2)) // in a block with an anchor
      view.dispatch(view.state.tr.insertText('Y', 12)) // after the span
      view.dispatch(view.state.tr.delete(2, 3))
      view.dispatch(view.state.tr.delete(4, 6)) // joins the two blocks
      expect(scan.mock.contexts.filter((n) => (n as PMNode).type.name === 'doc')).toHaveLength(0)
      view.dispatch(view.state.tr.replace(0, 0, copy(editor, 0, 4)))
      expect(scan.mock.contexts.some((n) => (n as PMNode).type.name === 'doc')).toBe(true)
    } finally {
      scan.mockRestore()
    }
  })

  it('content set by the host is left as it is', () => {
    const editor = makeEditor(para('x'))
    const doc = { type: 'doc', content: [para('one', { anchorId: 'a1' }), para('two', { anchorId: 'a1' })] }
    editor.commands.setContent(doc, false)
    expect(ids(editor)).toEqual(['a1', 'a1'])
  })
})

describe('block type over several blocks (LW-257)', () => {
  const ATTRS = { anchorId: 'a1', role: 'section', textAlign: 'center', pluginData: { 'org.x': { id: 1 } }, luzUnknownAttrs: { future: 1 } }

  it('each block keeps its own attrs', () => {
    const editor = makeEditor(para('one', ATTRS), para('two', { ...ATTRS, anchorId: 'a2' }), para('three'))
    editor.chain().setTextSelection({ from: 2, to: 8 }).setHeading({ level: 2 }).run()
    const [a, b, c] = editor.getJSON().content!
    expect(a).toMatchObject({ type: 'heading', attrs: { ...ATTRS, level: 2 } })
    expect(b).toMatchObject({ type: 'heading', attrs: { ...ATTRS, anchorId: 'a2', level: 2 } })
    expect(c!.type).toBe('paragraph')
    editor.chain().setParagraph().run()
    expect(editor.getJSON().content!.map((n) => [n.type, n.attrs!.anchorId, n.attrs!.role])).toEqual([
      ['paragraph', 'a1', 'section'], ['paragraph', 'a2', 'section'], ['paragraph', null, 'none'],
    ])
    editor.commands.undo()
  })

  it('also when the blocks have to leave a list first', () => {
    const item = (t: string, anchorId: string): JSONContent => ({ type: 'listItem', content: [para(t, { ...ATTRS, anchorId })] })
    const editor = makeEditor({ type: 'bulletList', content: [item('one', 'a1'), item('two', 'a2')] })
    editor.chain().selectAll().setHeading({ level: 1 }).run()
    expect(editor.getJSON().content!.map((n) => [n.type, n.attrs!.anchorId, n.attrs!.level])).toEqual([['heading', 'a1', 1], ['heading', 'a2', 1]])
  })

  it('checking whether it can run changes nothing', () => {
    const editor = makeEditor(para('one', ATTRS), para('two'))
    const before = editor.getJSON()
    editor.commands.selectAll()
    expect(editor.can().setHeading({ level: 2 })).toBe(true)
    expect(editor.getJSON()).toEqual(before)
  })
})

describe('Enter over a selection of several blocks (LW-257)', () => {
  const textOf = (n: JSONContent): string => n.text ?? (n.content ?? []).map(textOf).join('')

  function enter(editor: Editor, from: number, to: number): JSONContent[] {
    editor.commands.setTextSelection({ from, to })
    const event = new KeyboardEvent('keydown', { key: 'Enter' })
    expect(editor.view.someProp('handleKeyDown', (f) => f(editor.view, event))).toBe(true)
    editor.state.doc.check()
    return editor.getJSON().content!
  }

  it('each of the two blocks keeps its attrs and what is left of its text', () => {
    const editor = makeEditor(para('one', { anchorId: 'a1' }), para('mid', { anchorId: 'a2' }), para('two', { anchorId: 'a3', role: 'section' }))
    expect(enter(editor, 2, 13).map((n) => [textOf(n), n.attrs!.anchorId, n.attrs!.role])).toEqual([['o', 'a1', 'none'], ['o', 'a3', 'section']])
    expect(editor.state.selection.from).toBe(4)
    editor.commands.undo()
    expect(editor.getJSON().content!.map(textOf)).toEqual(['one', 'mid', 'two'])
  })

  it('two list items stay two items', () => {
    const item = (t: string, ...more: JSONContent[]): JSONContent => ({ type: 'listItem', content: [para(t), ...more] })
    const editor = makeEditor({ type: 'bulletList', content: [item('one', para('x')), item('mid'), item('two', para('y'))] })
    const [list] = enter(editor, 4, 21)
    expect(list!.content!.map((li) => li.content!.map(textOf))).toEqual([['o'], ['wo', 'y']])
  })

  it('a selection that ends inside the text of a footnote changes nothing', () => {
    const editor = makeEditor({ type: 'paragraph', content: [text('ab'), note('note')] })
    const before = editor.getJSON().content
    expect(enter(editor, 2, 6)).toEqual(before)
  })

  it('works for every selection in quotes, containers and lists, and loses no other text', () => {
    const p = { type: 'paragraph' }
    const inner: JSONContent[] = [
      para('ab'), p, { type: 'heading', attrs: { level: 1 }, content: [text('ab')] },
      { type: 'blockquote', content: [para('ab'), p] },
      { type: 'bulletList', content: [{ type: 'listItem', content: [para('ab')] }, { type: 'listItem', content: [p, para('cd')] }] },
    ]
    let tried = 0
    const editor = makeEditor(p)
    for (const type of ['blockquote', 'semanticContainer', 'bulletList']) {
      for (const [a, b] of inner.flatMap((x) => inner.map((y) => [x, y]))) {
        if (type === 'bulletList' && a!.type !== 'paragraph') continue
        const content = type === 'bulletList' ? [{ type: 'listItem', content: [a!, b!] }] : [a!, b!]
        const json = { type: 'doc', content: [{ type, content }, para('z')] }
        const doc = editor.schema.nodeFromJSON(json)
        for (let from = 1; from < doc.content.size; from++) {
          for (let to = from + 1; to <= doc.content.size; to++) {
            if (!doc.resolve(from).parent.isTextblock || !doc.resolve(to).parent.isTextblock) continue
            editor.commands.setContent(json)
            enter(editor, from, to)
            const { selection, doc: after } = editor.state
            const where = `${from}-${to} of ${doc.toString()}`
            expect(after.textContent, where).toBe(doc.textBetween(0, from) + doc.textBetween(to, doc.content.size))
            expect(after.textBetween(0, selection.from), where).toBe(doc.textBetween(0, from))
            expect(selection.empty && selection.$from.parent.isTextblock, where).toBe(true)
            tried++
          }
        }
      }
    }
    expect(tried).toBeGreaterThan(1000)
  }, 30_000)
})
