import { Editor, type JSONContent } from '@tiptap/core'
import { afterEach, describe, expect, it } from 'vitest'
import { schemaExtensions } from '../schema'

// LW-257: Enter never leaves two blocks with one anchorId, wherever the cursor is.

const STRUCTURE = { anchorId: 'a1', role: 'chapter', includeInToc: true, tocLevel: 2, tocTitle: 'T', pluginData: { 'org.x': { id: 1 } } }
const RESET = { anchorId: null, role: 'none', includeInToc: false, tocLevel: 1, tocTitle: null, pluginData: {} }
const STYLE = { textColor: '#112233', textAlign: 'center' }
const ITEM = { pluginData: { 'org.x': { item: 1 } } }

const text = (t: string, ...marks: JSONContent[]): JSONContent => ({ type: 'text', text: t, ...(marks.length ? { marks } : {}) }) as JSONContent
const block = (type: string, attrs = {}): JSONContent => ({ type, attrs: { ...STRUCTURE, ...STYLE, ...attrs }, content: [text('Title')] })

const editors: Editor[] = []
afterEach(() => {
  while (editors.length > 0) editors.pop()?.destroy()
})

function makeEditor(...content: JSONContent[]): Editor {
  const editor = new Editor({ extensions: schemaExtensions, content: { type: 'doc', content } })
  editors.push(editor)
  return editor
}

/** Presses Enter through the real key handlers. */
function enter(editor: Editor, from: number, to = from): JSONContent[] {
  editor.commands.setTextSelection({ from, to })
  const event = new KeyboardEvent('keydown', { key: 'Enter' })
  expect(editor.view.someProp('handleKeyDown', (f) => f(editor.view, event))).toBe(true)
  return editor.getJSON().content!
}

const textOf = (n: JSONContent): string => n.text ?? (n.content ?? []).map(textOf).join('')

/** Types a character the way the editor does: with the stored marks, else the marks at the cursor. */
function type(editor: Editor, char: string): void {
  editor.view.dispatch(editor.state.tr.insertText(char))
}

describe('Enter and structural attrs (LW-257)', () => {
  it.each([
    ['middle', 3, 3, 'Ti', 'tle'],
    ['end', 6, 6, 'Title', ''],
    ['selection in the middle', 2, 4, 'T', 'le'],
    ['selection up to the end', 4, 6, 'Tit', ''],
  ])('%s of a paragraph: the first half keeps them', (_name, from, to, a, b) => {
    const [first, second] = enter(makeEditor(block('paragraph')), from, to)
    expect([textOf(first!), textOf(second!)]).toEqual([a, b])
    expect(first!.attrs).toEqual({ ...STRUCTURE, ...STYLE })
    expect(second!.attrs).toEqual({ ...RESET, ...STYLE })
  })

  it.each([
    ['cursor', 1, 1, 'Title'],
    ['selection', 1, 3, 'tle'],
  ])('%s at the start of a paragraph: they follow the text', (_name, from, to, b) => {
    const [first, second] = enter(makeEditor(block('paragraph')), from, to)
    expect([textOf(first!), textOf(second!)]).toEqual(['', b])
    expect(first!.attrs).toEqual({ ...RESET, ...STYLE })
    expect(second!.attrs).toEqual({ ...STRUCTURE, ...STYLE })
  })

  it.each([
    ['an empty block', [], 1, 1],
    ['a block whose whole text is selected', [text('Title')], 1, 6],
  ])('%s keeps its anchor in the first half', (_name, content, from, to) => {
    const p = { ...block('paragraph'), content }
    const nodes = enter(makeEditor(p, { type: 'paragraph', content: [text('Next')] }), from, to)
    expect(nodes.map((n) => [textOf(n), n.attrs!.anchorId])).toEqual([['', 'a1'], ['', null], ['Next', null]])
  })

  it('a heading keeps its level in both halves, and its anchor in one', () => {
    const [first, second] = enter(makeEditor(block('heading', { level: 3 })), 3)
    expect(first).toMatchObject({ type: 'heading', attrs: { level: 3, anchorId: 'a1' } })
    expect(second).toMatchObject({ type: 'heading', attrs: { level: 3, anchorId: null, role: 'none' } })
    const atStart = enter(makeEditor(block('heading', { level: 3 })), 1)
    expect(atStart[0]!.attrs!.anchorId).toBeNull()
    expect(atStart[1]).toMatchObject({ type: 'heading', attrs: { level: 3, anchorId: 'a1' } })
  })

  it('a block inside a blockquote, which itself is not touched', () => {
    const [quote] = enter(makeEditor({ type: 'blockquote', attrs: { anchorId: 'q' }, content: [block('paragraph')] }), 4)
    expect(quote!.attrs!.anchorId).toBe('q')
    expect(quote!.content!.map((p) => p.attrs!.anchorId)).toEqual(['a1', null])
  })

  it.each([
    ['middle', 5, [ITEM.pluginData, {}], ['a1', null]],
    ['start', 3, [{}, ITEM.pluginData], [null, 'a1']],
    ['end', 8, [ITEM.pluginData, {}], ['a1', null]],
  ])('%s of a list item: the item and its paragraph', (_name, pos, items, anchors) => {
    const [list] = enter(makeEditor({ type: 'bulletList', content: [{ type: 'listItem', attrs: ITEM, content: [block('paragraph')] }] }), pos)
    expect(list!.content!.map((i) => i.attrs!.pluginData)).toEqual(items)
    expect(list!.content!.map((i) => i.content![0]!.attrs!.anchorId)).toEqual(anchors)
  })

  it('the start of a later paragraph of a list item: the item keeps its own attrs', () => {
    const item = { type: 'listItem', attrs: ITEM, content: [{ type: 'paragraph', content: [text('One')] }, block('paragraph')] }
    const [list] = enter(makeEditor({ type: 'bulletList', content: [item] }), 8)
    expect(list!.content!.map((i) => i.attrs!.pluginData)).toEqual([ITEM.pluginData, {}])
    expect(list!.content!.map((i) => i.content!.at(-1)!.attrs!.anchorId)).toEqual([null, 'a1'])
  })

  it('leaves the cursor in the new block, and one undo restores the text', () => {
    const editor = makeEditor(block('paragraph'))
    const before = editor.getJSON()
    enter(editor, 3)
    expect(editor.state.selection.from).toBe(5)
    editor.commands.undo()
    expect(editor.getJSON()).toEqual(before)
  })

  it('can() reports without changing anything', () => {
    const editor = makeEditor(block('paragraph'))
    const before = editor.getJSON()
    expect(editor.can().splitBlock()).toBe(true)
    expect(editor.getJSON()).toEqual(before)
  })
})

describe('Enter inside a semanticSpan (LW-257)', () => {
  const span = (attrs = {}): JSONContent => ({ type: 'semanticSpan', attrs: { anchorId: 's1', ...attrs } })
  const bold = { type: 'bold' }
  const anchors = (nodes: JSONContent[]): unknown[] =>
    nodes.map((p) => (p.content ?? []).map((n) => [n.text, n.marks?.find((m) => m.type === 'semanticSpan')?.attrs?.anchorId]))

  it('keeps the anchor in the first half and the colour in both', () => {
    const p = { type: 'paragraph', content: [text('Ti', span({ textColor: '#112233' })), text('tle', span({ textColor: '#112233' }), bold), text(' end')] }
    const editor = makeEditor(p)
    const nodes = enter(editor, 2)
    expect(anchors(nodes)).toEqual([[['T', 's1']], [['i', null], ['tle', null], [' end', undefined]]])
    expect(nodes[1]!.content![1]!.marks!.map((m) => m.type).sort()).toEqual(['bold', 'semanticSpan'])
    expect(nodes[1]!.content![0]!.marks![0]!.attrs!.textColor).toBe('#112233')
  })

  it('drops the span from the second half when only its anchor was set', () => {
    const nodes = enter(makeEditor({ type: 'paragraph', content: [text('Title', span())] }), 3)
    expect(anchors(nodes)).toEqual([[['Ti', 's1']], [['tle', undefined]]])
  })

  it('text typed after Enter does not get the anchor, but stays bold', () => {
    for (const pos of [3, 6]) {
      const editor = makeEditor({ type: 'paragraph', content: [text('Title', span(), bold)] })
      enter(editor, pos)
      type(editor, '!')
      const second = editor.getJSON().content![1]!
      expect(textOf(second).startsWith('!')).toBe(true)
      expect(second.content!.flatMap((n) => n.marks!.map((m) => m.type))).toEqual(['bold'])
    }
  })

  it('leaves alone a span that starts after the cut', () => {
    const nodes = enter(makeEditor({ type: 'paragraph', content: [text('Ti'), text('tle', span())] }), 3)
    expect(anchors(nodes)).toEqual([[['Ti', undefined]], [['tle', 's1']]])
  })
})
