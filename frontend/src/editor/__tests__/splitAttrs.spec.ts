import { Editor, type JSONContent } from '@tiptap/core'
import { NodeSelection } from '@tiptap/pm/state'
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

describe('Enter in an empty block inside a wrapper (LW-257)', () => {
  const p = (t: string): JSONContent => ({ type: 'paragraph', content: t ? [text(t)] : [] })

  it.each(['blockquote', 'semanticContainer'])('splits a %s and keeps its attrs in the first half', (type) => {
    const editor = makeEditor({ type, attrs: { ...STRUCTURE, ...STYLE }, content: [p('ab'), p('cd')] })
    enter(editor, 4)
    const nodes = enter(editor, editor.state.selection.from)
    expect(nodes.map(textOf)).toEqual(['ab', 'cd'])
    expect(nodes.map((n) => n.attrs)).toEqual([{ ...STRUCTURE, ...STYLE }, { ...RESET, ...STYLE }])
  })

  it('splits a list at an empty item and keeps its pluginData in the first half', () => {
    const item = (t: string): JSONContent => ({ type: 'listItem', content: [p(t)] })
    const list = { type: 'orderedList', attrs: ITEM, content: [item('a'), item(''), item('b')] }
    // list > item "a" (5 tokens) > item > paragraph
    const nodes = enter(makeEditor(list), 8)
    expect(nodes.map((n) => [n.type, textOf(n)])).toEqual([['orderedList', 'a'], ['paragraph', ''], ['orderedList', 'b']])
    expect([nodes[0]!.attrs!.pluginData, nodes[2]!.attrs!.pluginData]).toEqual([ITEM.pluginData, {}])
  })
})

describe('Enter in the empty last item of a nested list (LW-257)', () => {
  it('moves the item one level up with its attrs', () => {
    const empty = { type: 'listItem', attrs: ITEM, content: [{ ...block('paragraph'), content: [] }] }
    const inner = { type: 'bulletList', content: [{ type: 'listItem', content: [{ type: 'paragraph', content: [text('b')] }] }, empty] }
    const outer = { type: 'bulletList', content: [{ type: 'listItem', content: [{ type: 'paragraph', content: [text('a')] }, inner] }] }
    const editor = makeEditor(outer)
    // list > item > paragraph "a" (3), then list > item "b" (5) > item > paragraph
    const [list] = enter(editor, 13)
    expect(list!.content).toHaveLength(2)
    expect(list!.content![1]!.attrs).toMatchObject(ITEM)
    expect(list!.content![1]!.content![0]!.attrs).toEqual({ ...STRUCTURE, ...STYLE })
    type(editor, 'x')
    expect(textOf(editor.getJSON().content![0]!.content![1]!)).toBe('x')
  })

  const p = (t: string): JSONContent => ({ type: 'paragraph', content: t ? [text(t)] : [] })
  const item = (id: string, ...content: JSONContent[]): JSONContent => ({ type: 'listItem', attrs: { pluginData: { 'org.x': { id } } }, content })
  const list = (...content: JSONContent[]): JSONContent => ({ type: 'bulletList', content })
  const tree = (n: JSONContent): unknown => {
    if (n.type === 'paragraph') return textOf(n)
    const id = (n.attrs?.pluginData as Record<string, { id?: string }> | undefined)?.['org.x']?.id
    return [...(n.type === 'listItem' ? [id ?? '-'] : []), ...(n.content ?? []).map(tree)]
  }

  it('moves only the empty block of an item that has others, and text after the nested list survives', () => {
    const editor = makeEditor(list(item('o', p('a'), list(item('i', p('b')), item('j', p('c'), p('d'), p(''))), p('after'))))
    let at = 0
    editor.state.doc.descendants((node, pos) => {
      if (node.isTextblock && node.content.size === 0) at = pos + 1
    })
    const [after] = enter(editor, at)
    expect(tree(after!)).toEqual([['o', 'a', [['i', 'b'], ['j', 'c', 'd']]], ['-', '', 'after']])
    type(editor, 'x')
    expect(tree(editor.getJSON().content![0]!)).toEqual([['o', 'a', [['i', 'b'], ['j', 'c', 'd']]], ['-', 'x', 'after']])
  })

  it('a nested list left without items goes away', () => {
    const editor = makeEditor(list(item('o', p('a'), list(item('i', p(''))))))
    // Asking whether the command can run changes nothing.
    const before = editor.state.doc
    editor.commands.setTextSelection(8)
    expect(editor.can().chain().splitListItem('listItem').command(({ tr }) => tr.doc.eq(before)).run()).toBe(true)
    expect(tree(enter(editor, 8)[0]!)).toEqual([['o', 'a'], ['i', '']])
  })
})

describe('Enter before a footnote inside a semanticSpan (LW-257)', () => {
  it.each([
    ['anchor only', { anchorId: 's1' }],
    ['anchor and colour', { anchorId: 's1', textColor: '#112233' }],
  ])('%s: the text of the note does not change, and undo is exact', (_name, attrs) => {
    const span = { type: 'semanticSpan', attrs }
    const note = { type: 'footnote', attrs: { id: 'f1' }, marks: [span], content: [text('note')] }
    const editor = makeEditor({ type: 'paragraph', content: [text('abcd', span), note, text('ef', span)] })
    const before = editor.getJSON()
    const [first, second] = enter(editor, 3)
    expect(JSON.stringify(first)).toContain('s1')
    expect(JSON.stringify(second)).not.toContain('s1')
    expect(second!.content!.find((n) => n.type === 'footnote')!.content).toEqual([{ type: 'text', text: 'note' }])
    expect(editor.state.selection.from).toBe(5)
    editor.commands.undo()
    expect(editor.getJSON()).toEqual(before)
  })
})

describe('Enter anywhere in a full document (LW-257)', () => {
  let ids = 0
  const own = (): Record<string, unknown> => ({ anchorId: `a${++ids}` })
  const data = (): Record<string, unknown> => ({ pluginData: { 'org.x': { id: `d${++ids}` } } })
  const p = (t: string): JSONContent => ({ type: 'paragraph', attrs: { ...own(), ...data() }, content: t ? [text(t)] : [] })
  const item = (...content: JSONContent[]): JSONContent => ({ type: 'listItem', attrs: data(), content })
  const list = (...content: JSONContent[]): JSONContent => ({ type: 'bulletList', attrs: data(), content })
  const span = { type: 'semanticSpan', attrs: own() }
  const DOC: JSONContent[] = [
    { type: 'heading', attrs: { level: 1, ...own(), ...data() }, content: [text('He')] },
    { type: 'paragraph', attrs: own(), content: [text('x'), text('yz', span), text('w')] },
    p(''),
    { type: 'blockquote', attrs: { ...own(), ...data() }, content: [p('ab'), p(''), p('cd'), p('')] },
    { type: 'semanticContainer', attrs: own(), content: [p(''), { type: 'blockquote', attrs: own(), content: [p(''), p('ef'), p('')] }, p('gh')] },
    list(item(p('i')), item(p('')), item(p('j'), list(item(p('k')), item(p('')), item(p('l')), item(p('')))), item(p('m'), p(''), p('n')), item(p(''))),
    // Nested last items with several blocks, blocks after a nested list, and an empty heading.
    list(item(p('t'), list(item(p('u')), item(p('v'), p('x'), p(''))), p('after'), p('')), item(p('z'))),
    list(item(p('A'), list(item(p(''))), p('B')), item(p('C'), list(item(p('D')), item(p('E'), { type: 'heading', attrs: { level: 2, ...own() } })))),
    list(item(p('F'), list(item(p('G'), list(item(p('H')), item(p('')))), item(p(''))), p('I'))),
    { type: 'blockquote', attrs: own(), content: [list(item(p('o')), item(p('')), item(p('q')))] },
    { type: 'table', content: [{ type: 'tableRow', content: [{ type: 'tableCell', attrs: data(), content: [p('r'), p(''), p('s')] }] }] },
    p('end'),
  ]

  const collect = (editor: Editor): string[] => JSON.stringify(editor.getJSON()).match(/"[ad]\d+"/g) ?? []
  const allText = (editor: Editor): string => editor.state.doc.textContent

  it('one to four presses never repeat an id nor lose text or an anchor', () => {
    const probe = makeEditor(...structuredClone(DOC))
    const start = collect(probe)
    const wholeText = allText(probe)
    expect(new Set(start).size).toBe(start.length)
    const positions: number[] = []
    probe.state.doc.descendants((node, pos) => {
      if (node.isTextblock) for (let i = 0; i <= node.content.size; i++) positions.push(pos + 1 + i)
    })
    expect(positions.length).toBeGreaterThan(50)
    for (const pos of positions) {
      const editor = makeEditor(...structuredClone(DOC))
      const before = editor.getJSON()
      editor.commands.setTextSelection(pos)
      for (let press = 1; press <= 4; press++) {
        const where = `position ${pos}, press ${press}`
        enter(editor, editor.state.selection.from)
        const now = collect(editor)
        expect(now.filter((id, i) => now.indexOf(id) !== i), where).toEqual([])
        expect(start.filter((id) => id.startsWith('"a') && !now.includes(id)), where).toEqual([])
        expect(allText(editor), where).toBe(wholeText)
        editor.state.doc.check()
      }
      while (editor.can().undo()) editor.commands.undo()
      expect(editor.getJSON(), `undo at ${pos}`).toEqual(before)
    }
  }, 20_000) // an editor for each position: over 5 s on a busy computer
})

describe('a block type that cannot change (LW-270)', () => {
  const para = (t: string): JSONContent => ({ type: 'paragraph', content: [text(t)] })
  const list = (...content: JSONContent[]): JSONContent => ({ type: 'bulletList', content: [{ type: 'listItem', content }] })
  const table: JSONContent = { type: 'table', content: [{ type: 'tableRow', content: [{ type: 'tableCell', content: [para('cell')] }] }] }

  it.each([
    ['a nested list', list(para('deep'))],
    ['a quote', { type: 'blockquote', content: [para('quote')] }],
    ['a table', table],
  ])('Heading in the first paragraph of a list item with %s changes nothing', (_name, inner) => {
    const editor = makeEditor(list(block('paragraph'), inner))
    editor.commands.setTextSelection(4)
    const before = editor.getJSON()
    let updates = 0
    editor.on('update', () => (updates += 1))
    expect(editor.commands.setHeading({ level: 2 })).toBe(false)
    expect(editor.chain().focus().setHeading({ level: 2 }).run()).toBe(false)
    expect(editor.getJSON()).toEqual(before)
    // Nothing to save either.
    expect(updates).toBe(0)
  })

  it('Heading in a list item with nothing else takes it out of the list, with its attrs', () => {
    const editor = makeEditor(list(block('paragraph')))
    editor.commands.setTextSelection(4)
    expect(editor.can().setHeading({ level: 2 })).toBe(false)
    expect(editor.commands.setHeading({ level: 2 })).toBe(true)
    expect(editor.getJSON().content![0]).toMatchObject({ type: 'heading', attrs: { ...STRUCTURE, ...STYLE, level: 2 } })
  })

  it('a selection that also holds blocks that can change keeps every attr', () => {
    const editor = makeEditor(list(block('paragraph'), list(para('deep'))), block('paragraph', { anchorId: 'a2' }))
    editor.commands.selectAll()
    editor.commands.setHeading({ level: 2 })
    const anchors: unknown[] = []
    editor.state.doc.descendants((n) => void (n.attrs.anchorId && anchors.push([n.attrs.anchorId, n.attrs.role, n.attrs.tocTitle])))
    expect(anchors).toEqual([['a1', 'chapter', 'T'], ['a2', 'chapter', 'T']])
  })
})

describe('a change of block type keeps the attrs of each block (LW-273)', () => {
  const ALL = { ...STRUCTURE, ...STYLE }
  const wrap = (type: string, ...content: JSONContent[]): JSONContent => ({ type, attrs: { anchorId: 'box', role: 'epigraph' }, content })
  const empty = (anchorId: string): JSONContent => ({ ...block('paragraph', { anchorId }), content: [] })

  /** Presses Ctrl+Alt+`level` through the real key handlers. */
  function shortcut(editor: Editor, level: number): void {
    const event = new KeyboardEvent('keydown', { key: String(level), ctrlKey: true, altKey: true })
    expect(editor.view.someProp('handleKeyDown', (f) => f(editor.view, event))).toBe(true)
  }

  it('Ctrl+Alt+2 on a block selected inside a container: on and off again', () => {
    const editor = makeEditor(wrap('semanticContainer', block('paragraph')))
    const inner = () => editor.getJSON().content![0]!.content![0]!
    const select = () => editor.view.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, 1)))
    select()
    shortcut(editor, 2)
    expect(inner()).toMatchObject({ type: 'heading', attrs: { ...ALL, level: 2 } })
    select()
    shortcut(editor, 3)
    expect(inner()).toMatchObject({ type: 'heading', attrs: { ...ALL, level: 3 } })
    select()
    shortcut(editor, 3)
    expect(inner()).toMatchObject({ type: 'paragraph', attrs: ALL })
    expect(editor.getJSON().content![0]!.attrs).toMatchObject({ anchorId: 'box', role: 'epigraph' })
  })

  it('Ctrl+Alt+2 with only empty blocks, all selected', () => {
    const editor = makeEditor(wrap('blockquote', empty('a1'), empty('a2')))
    editor.commands.setTextSelection({ from: 2, to: 4 })
    shortcut(editor, 2)
    const quote = editor.getJSON().content![0]!
    expect(quote.type).toBe('blockquote')
    expect(quote.content!.map((n) => [n.type, n.attrs])).toEqual(
      ['a1', 'a2'].map((anchorId) => ['heading', { ...ALL, anchorId, level: 2 }]),
    )
  })

  it('deleting all the text still resets the document', () => {
    const editor = makeEditor(wrap('blockquote', block('paragraph')))
    editor.commands.setTextSelection({ from: 2, to: 7 })
    editor.commands.deleteSelection()
    expect(editor.getJSON().content!.map((n) => n.type)).toEqual(['paragraph'])
  })

  it.each([
    ['paragraph', {}, '#', 1],
    ['paragraph', {}, '######', 6],
    ['heading', { level: 1 }, '###', 3],
  ])('"# " typed in a %s %j: %s', (from, attrs, hashes, level) => {
    const editor = makeEditor(block(from, attrs))
    editor.view.dispatch(editor.state.tr.insertText(hashes, 1))
    const at = 1 + hashes.length
    editor.commands.setTextSelection(at)
    expect(editor.view.someProp('handleTextInput', (f) => f(editor.view, at, at, ' ', () => editor.state.tr))).toBe(true)
    const node = editor.getJSON().content![0]!
    expect([node.type, textOf(node), node.attrs]).toEqual(['heading', 'Title', { ...ALL, level }])
    expect(editor.state.selection.from).toBe(1)
  })

  it('"# " in a list item stays as text', () => {
    const editor = makeEditor({ type: 'bulletList', content: [{ type: 'listItem', content: [{ type: 'paragraph', content: [text('#')] }] }] })
    editor.commands.setTextSelection(4)
    expect(editor.view.someProp('handleTextInput', (f) => f(editor.view, 4, 4, ' ', () => editor.state.tr))).toBeFalsy()
  })
})

describe('a list selected as a whole becomes headings (LW-274)', () => {
  const ALL = { ...STRUCTURE, ...STYLE }
  const ids = ['a1', 'a2', 'a3']
  const list = (): JSONContent => ({
    type: 'bulletList',
    content: ids.map((anchorId) => ({ type: 'listItem', content: [block('paragraph', { anchorId })] })),
  })
  const select = (editor: Editor, pos: number) => editor.view.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, pos)))

  it.each([
    ['a list', () => list()],
    ['a quote that holds a list', () => ({ type: 'blockquote', content: [list()] })],
  ])('%s: every item, with its attrs, and nothing after it', (_name, content) => {
    const editor = makeEditor(content(), block('paragraph', { anchorId: 'after' }))
    const before = editor.getJSON()
    select(editor, 0)
    expect(editor.commands.setHeading({ level: 2 })).toBe(true)
    const nodes = editor.getJSON().content!
    expect(nodes.slice(0, 3).map((n) => [n.type, n.attrs])).toEqual(ids.map((anchorId) => ['heading', { ...ALL, anchorId, level: 2 }]))
    expect(nodes[3]).toEqual(block('paragraph', { anchorId: 'after' }))
    editor.commands.undo()
    expect(editor.getJSON()).toEqual(before)
  })

  it('a quote that stays is still selected', () => {
    const editor = makeEditor({ type: 'blockquote', content: [block('paragraph'), block('paragraph', { anchorId: 'a2' })] })
    select(editor, 0)
    editor.commands.setHeading({ level: 2 })
    expect(editor.getJSON().content![0]!.content!.map((n) => [n.type, n.attrs!.anchorId])).toEqual([['heading', 'a1'], ['heading', 'a2']])
    expect(editor.state.selection).toBeInstanceOf(NodeSelection)
    expect(editor.state.selection.from).toBe(0)
  })
})

describe('a node inside the text is selected (LW-274)', () => {
  it.each([
    ['footnote', { type: 'footnote', attrs: { id: '01ARZ3NDEKTSV4RRFFQ69G5FAV' }, content: [text('note')] }],
    ['annotationAnchor', { type: 'annotationAnchor', attrs: { id: 'n1' } }],
  ])('%s: Heading in a list item does not select the text around it', (_name, inner) => {
    const item = { ...block('paragraph'), content: [text('abc'), inner, text('def')] }
    const editor = makeEditor({ type: 'bulletList', content: [{ type: 'listItem', content: [item] }] })
    editor.view.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, 6)))
    expect(editor.commands.setHeading({ level: 2 })).toBe(true)
    type(editor, 'X')
    const node = editor.getJSON().content![0]!
    expect([node.type, node.attrs]).toEqual(['heading', { ...STRUCTURE, ...STYLE, level: 2 }])
    expect(textOf(node)).toMatch(/^abc.*X.*def$/)
  })
})

describe('a document of only empty blocks, all selected (LW-274)', () => {
  const empty = (anchorId: string): JSONContent => ({ ...block('paragraph', { anchorId }), content: [] })
  const make = (...content: JSONContent[]) => {
    const editor = makeEditor(...content)
    editor.commands.setTextSelection({ from: 0, to: editor.state.doc.content.size })
    return editor
  }
  const shape = (n: JSONContent): unknown => (n.content?.length ? [n.type, ...n.content.map(shape)] : [n.type, n.attrs?.anchorId])

  it('Quote and a colour are applied, and undo and redo bring back what was there', () => {
    const editor = make(empty('a1'), empty('a2'))
    const states = [editor.getJSON()]
    editor.commands.toggleBlockquote()
    expect(editor.getJSON().content!.map(shape)).toEqual([['blockquote', ['paragraph', 'a1'], ['paragraph', 'a2']]])
    states.push(editor.getJSON())
    editor.commands.updateAttributes('paragraph', { textColor: '#445566' })
    expect(editor.getJSON().content![0]!.content!.map((n) => n.attrs!.textColor)).toEqual(['#445566', '#445566'])
    editor.commands.undo()
    expect(states).toContainEqual(editor.getJSON())
    while (editor.can().undo()) editor.commands.undo()
    expect(editor.getJSON()).toEqual(states[0])
    editor.commands.setTextSelection({ from: 0, to: editor.state.doc.content.size })
    editor.commands.redo()
    expect(editor.getJSON().content![0]!.type).toBe('blockquote')
  })

  it('undoing the first text brings back the empty blocks', () => {
    const editor = make({ type: 'blockquote', content: [empty('a1')] })
    const before = editor.getJSON()
    editor.view.dispatch(editor.state.tr.insertText('Text', 2))
    editor.commands.setTextSelection({ from: 0, to: editor.state.doc.content.size })
    editor.commands.undo()
    expect(editor.getJSON()).toEqual(before)
  })

  it.each([
    ['deleting them', (e: Editor) => e.commands.deleteSelection()],
    ['a change of type and a deletion in one chain', (e: Editor) => e.chain().setHeading({ level: 2 }).deleteSelection().run()],
  ])('%s still resets the document', (_name, run) => {
    const editor = make({ type: 'blockquote', content: [empty('a1'), empty('a2')] })
    run(editor)
    expect(editor.getJSON().content!.map(shape)).toEqual([['paragraph', null]])
  })

  it('deleting them resets a list item that must keep a paragraph', () => {
    const heading = { ...block('heading', { anchorId: 'a2', level: 2 }), content: [] }
    const editor = make({ type: 'bulletList', content: [{ type: 'listItem', content: [empty('a1'), heading] }] })
    editor.commands.deleteSelection()
    // TipTap's reset takes one of the two blocks out of the list.
    expect(editor.getJSON().content!.map(shape)).toEqual([['bulletList', ['listItem', ['paragraph', null]]], ['paragraph', null]])
  })

  it('content set by the host is not reset', () => {
    const editor = make({ type: 'blockquote', content: [block('paragraph')] })
    const remote = { type: 'doc', content: [{ type: 'blockquote', content: [empty('a1')] }] }
    editor.commands.setContent(remote, false)
    expect(editor.getJSON().content!.map(shape)).toEqual([['blockquote', ['paragraph', 'a1']]])
  })

  it('a change of type and a deletion of text in one chain resets it too', () => {
    const editor = make({ type: 'blockquote', content: [block('paragraph')] })
    editor.chain().setHeading({ level: 2 }).deleteSelection().run()
    expect(editor.getJSON().content!.map(shape)).toEqual([['paragraph', null]])
  })
})
