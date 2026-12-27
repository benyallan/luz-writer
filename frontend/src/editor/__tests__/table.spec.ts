import { Editor, type JSONContent } from '@tiptap/core'
import { NodeSelection, TextSelection } from '@tiptap/pm/state'
import { CellSelection } from '@tiptap/pm/tables'
import type { Node as PMNode } from '@tiptap/pm/model'
import { afterEach, describe, expect, it } from 'vitest'
import { fromEditorContent, schemaExtensions, toEditorContent } from '../schema'

// LW-255: table editing. LW-259: tables stay rectangular.

const p = (text = '', attrs: Record<string, unknown> = {}): JSONContent => ({
  type: 'paragraph',
  attrs,
  ...(text ? { content: [{ type: 'text', text }] } : {}),
})
const cell = (text: string, type = 'tableCell'): JSONContent => ({ type, content: [p(text)] })
const table = (...rows: JSONContent[][]): JSONContent => ({
  type: 'table',
  content: rows.map((content) => ({ type: 'tableRow', content })),
})
const grid = (): JSONContent =>
  table(
    ['A1', 'B1', 'C1'].map((t) => cell(t, 'tableHeader')),
    ['A2', 'B2', 'C2'].map((t) => cell(t)),
    ['A3', 'B3', 'C3'].map((t) => cell(t)),
  )

const editors: Editor[] = []
afterEach(() => {
  while (editors.length > 0) editors.pop()?.destroy()
})

function makeEditor(...content: JSONContent[]): Editor {
  const editor = new Editor({ extensions: schemaExtensions, content: toEditorContent({ type: 'doc', content }) })
  editors.push(editor)
  return editor
}

/** The position before the first node that `match` accepts. */
function find(editor: Editor, match: (node: PMNode) => boolean): number {
  let at = -1
  editor.state.doc.descendants((node, pos) => {
    if (at < 0 && match(node)) at = pos
    return at < 0
  })
  expect(at).toBeGreaterThanOrEqual(0)
  return at
}

const cursorIn = (editor: Editor, text: string): void => void editor.commands.setTextSelection(find(editor, (n) => n.text === text) + 1)
const cellAt = (editor: Editor, text: string): number => find(editor, (n) => n.type.spec.tableRole?.includes('cell') === true && n.textContent === text)

function selectCells(editor: Editor, anchor: string, head: string): void {
  const { doc, tr } = editor.state
  editor.view.dispatch(tr.setSelection(CellSelection.create(doc, cellAt(editor, anchor), cellAt(editor, head))))
}

function press(editor: Editor, key: string, init: KeyboardEventInit = {}): boolean {
  const event = new KeyboardEvent('keydown', { key, ...init })
  return editor.view.someProp('handleKeyDown', (f) => f(editor.view, event)) === true
}

/** The tables of the document as rows of cell texts; a header cell is marked with #. */
function tables(editor: Editor): string[][][] {
  const out: string[][][] = []
  editor.state.doc.descendants((node) => {
    if (node.type.name !== 'table') return true
    out.push(node.children.map((row) => row.children.map((c) => (c.type.name === 'tableHeader' ? '#' : '') + c.textContent)))
    return false
  })
  return out
}

const stored = (editor: Editor): JSONContent => fromEditorContent(editor.getJSON())

function eachNode(node: JSONContent, visit: (n: JSONContent) => void): void {
  visit(node)
  node.content?.forEach((child) => eachNode(child, visit))
}

const HEADER = ['#A1', '#B1', '#C1']

describe('inserting a table', () => {
  it('stores rows and cells with no attr outside the contract', () => {
    const editor = makeEditor(p('text'))
    cursorIn(editor, 'text')
    expect(editor.commands.insertTable()).toBe(true)
    expect(tables(editor)).toEqual([[['#', '#', '#'], ['', '', ''], ['', '', '']]])
    const seen = new Set<string>()
    eachNode(stored(editor), (n) => {
      if (n.type?.startsWith('table')) Object.keys(n.attrs ?? {}).forEach((k) => seen.add(k))
    })
    expect([...seen]).toEqual(['pluginData'])
    // The cursor is in the first cell, ready to type.
    editor.view.dispatch(editor.state.tr.insertText('x'))
    expect(tables(editor)[0]![0]).toEqual(['#x', '#', '#'])
  })

  it('goes after the block of the cursor, which is not cut, and leaves a line below', () => {
    const editor = makeEditor(p('chapter', { role: 'chapter', anchorId: 'c1' }))
    cursorIn(editor, 'chapter')
    editor.commands.insertTable()
    expect(stored(editor).content!.map((n) => n.type)).toEqual(['paragraph', 'table', 'paragraph'])
    expect(stored(editor).content![0]).toMatchObject({ attrs: { role: 'chapter', anchorId: 'c1' }, content: [{ text: 'chapter' }] })
  })

  it('takes the place of an empty paragraph, but not of one with an anchor or a role', () => {
    const plain = makeEditor(p(), p('next'))
    plain.commands.setTextSelection(1)
    plain.commands.insertTable()
    expect(stored(plain).content!.map((n) => n.type)).toEqual(['table', 'paragraph'])

    for (const attrs of [{ anchorId: 'a1' }, { role: 'chapter' }]) {
      const marked = makeEditor(p('', attrs), p('next'))
      marked.commands.setTextSelection(1)
      marked.commands.insertTable()
      expect(stored(marked).content!.map((n) => n.type)).toEqual(['paragraph', 'table', 'paragraph'])
    }
  })

  it('works in a list item and next to a selected scene break', () => {
    const list = makeEditor({ type: 'bulletList', content: [{ type: 'listItem', content: [p()] }] })
    list.commands.setTextSelection(3)
    expect(list.commands.insertTable()).toBe(true)
    list.state.doc.check()
    expect(tables(list)).toHaveLength(1)

    const editor = makeEditor({ type: 'sceneBreak', attrs: { ornament: 'line' } }, p('next'))
    editor.view.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, 0)))
    editor.commands.insertTable()
    expect(stored(editor).content!.map((n) => n.type)).toEqual(['sceneBreak', 'table', 'paragraph'])
  })

  it.each<[string, JSONContent]>([
    ['quote', { type: 'blockquote', content: [p(), p()] }],
    ['container', { type: 'semanticContainer', content: [p(), p()] }],
    ['list', { type: 'bulletList', content: [{ type: 'listItem', content: [p()] }, { type: 'listItem', content: [p()] }] }],
  ])('stays in a %s whose empty blocks are all selected (LW-276)', (_name, wrapper) => {
    for (const reversed of [false, true]) {
      const editor = makeEditor(wrapper)
      const before = editor.getJSON()
      const { doc } = editor.state
      const ends = [TextSelection.atStart(doc).$from, TextSelection.atEnd(doc).$to] as const
      const [from, to] = reversed ? [ends[1], ends[0]] : ends
      editor.view.dispatch(editor.state.tr.setSelection(new TextSelection(from, to)))
      expect(editor.commands.insertTable()).toBe(true)
      editor.state.doc.check()
      expect(tables(editor)).toHaveLength(1)
      const found = editor.state.doc.resolve(find(editor, (n) => n.type.name === 'table'))
      expect(found.node(1).type.name).toBe(wrapper.type)
      expect(editor.state.doc.children.filter((n) => n.type.name === wrapper.type)).toHaveLength(1)
      editor.commands.undo()
      expect(editor.getJSON()).toEqual(before)
    }
  })

  it('a deletion of all the text after it still resets the document', () => {
    const editor = makeEditor({ type: 'blockquote', content: [p(), p()] })
    editor.commands.selectAll()
    editor.commands.insertTable()
    editor.view.dispatch(editor.state.tr.insertText('x'))
    editor.commands.selectAll()
    editor.commands.deleteSelection()
    expect(stored(editor).content!.map((n) => n.type)).toEqual(['paragraph'])
  })

  it('is refused in a cell and in a footnote', () => {
    const editor = makeEditor(grid(), {
      type: 'paragraph',
      content: [{ type: 'footnote', attrs: { id: 'f1' }, content: [{ type: 'text', text: 'note' }] }],
    })
    for (const text of ['B2', 'note']) {
      cursorIn(editor, text)
      expect(editor.can().insertTable()).toBe(false)
      expect(editor.commands.insertTable()).toBe(false)
    }
  })
})

describe('changing a table', () => {
  it.each<[string, (e: Editor) => boolean, string[][]]>([
    ['row above', (e) => e.commands.addRowBefore(), [HEADER, ['', '', ''], ['A2', 'B2', 'C2'], ['A3', 'B3', 'C3']]],
    ['row below', (e) => e.commands.addRowAfter(), [HEADER, ['A2', 'B2', 'C2'], ['', '', ''], ['A3', 'B3', 'C3']]],
    ['column left', (e) => e.commands.addColumnBefore(), [['#A1', '#', '#B1', '#C1'], ['A2', '', 'B2', 'C2'], ['A3', '', 'B3', 'C3']]],
    ['column right', (e) => e.commands.addColumnAfter(), [['#A1', '#B1', '#', '#C1'], ['A2', 'B2', '', 'C2'], ['A3', 'B3', '', 'C3']]],
    ['delete row', (e) => e.commands.deleteRow(), [HEADER, ['A3', 'B3', 'C3']]],
    ['delete column', (e) => e.commands.deleteColumn(), [['#A1', '#C1'], ['A2', 'C2'], ['A3', 'C3']]],
    ['header row off', (e) => e.commands.toggleHeaderRow(), [['A1', 'B1', 'C1'], ['A2', 'B2', 'C2'], ['A3', 'B3', 'C3']]],
  ])('%s, and undo', (_name, run, want) => {
    const editor = makeEditor(grid())
    const before = stored(editor)
    cursorIn(editor, 'B2')
    expect(run(editor)).toBe(true)
    expect(tables(editor)).toEqual([want])
    editor.commands.undo()
    expect(stored(editor)).toEqual(before)
  })

  it('the header row goes on and off in a table of one row too', () => {
    const editor = makeEditor(table([cell('a'), cell('b')]))
    cursorIn(editor, 'b')
    editor.commands.toggleHeaderRow()
    expect(tables(editor)).toEqual([[['#a', '#b']]])
    editor.commands.toggleHeaderRow()
    expect(tables(editor)).toEqual([[['a', 'b']]])
  })

  it('deleting the table, all its rows or all its columns leaves the text around it', () => {
    for (const run of [
      (e: Editor) => (cursorIn(e, 'B2'), e.commands.deleteTable()),
      (e: Editor) => (selectCells(e, 'A1', 'A3'), e.commands.deleteRow()),
      (e: Editor) => (selectCells(e, 'A1', 'C1'), e.commands.deleteColumn()),
      (e: Editor) => (selectCells(e, 'A1', 'C3'), press(e, 'Delete')),
    ]) {
      const editor = makeEditor(p('above'), grid(), p('below'))
      expect(run(editor)).toBe(true)
      expect(stored(editor).content!.map((n) => n.content?.[0]?.text)).toEqual(['above', 'below'])
    }
  })

  it('new cells do not copy the pluginData of their neighbours', () => {
    const content = grid()
    content.content![1]!.attrs = { pluginData: { 'org.x': { row: 1 } } }
    content.content![1]!.content![1]!.attrs = { pluginData: { 'org.x': { cell: 1 } } }
    const editor = makeEditor(content)
    cursorIn(editor, 'B2')
    editor.commands.addRowAfter()
    editor.commands.addColumnAfter()
    expect(JSON.stringify(stored(editor)).match(/org\.x/g)).toHaveLength(2)
  })

  it('a heading over several cells keeps the attrs of every block', () => {
    const editor = makeEditor(table([{ type: 'tableCell', content: [p('a', { anchorId: 'x1' })] }, { type: 'tableCell', content: [p('b', { anchorId: 'x2' })] }]))
    selectCells(editor, 'a', 'b')
    editor.commands.setHeading({ level: 2 })
    const cells = stored(editor).content![0]!.content![0]!.content!
    expect(cells.map((c) => [c.content![0]!.type, c.content![0]!.attrs!.anchorId])).toEqual([['heading', 'x1'], ['heading', 'x2']])
  })

  it('a heading over one whole cell keeps the attrs of its block, not those of the cell', () => {
    const own = { anchorId: 'x1', role: 'epigraph', includeInToc: true, tocTitle: 'T', pluginData: { 'org.x': { block: 1 } } }
    const cellAttrs = { pluginData: { 'org.x': { cell: 1 } }, future: 'cell' }
    const editor = makeEditor(table([{ type: 'tableCell', attrs: cellAttrs, content: [p('a', own)] }, cell('b')]))
    selectCells(editor, 'a', 'a')
    editor.commands.setHeading({ level: 2 })
    const changed = stored(editor).content![0]!.content![0]!.content![0]!
    expect(changed.attrs).toMatchObject(cellAttrs)
    expect(changed.content![0]).toMatchObject({ type: 'heading', attrs: { ...own, level: 2 } })
    expect(changed.content![0]!.attrs).not.toHaveProperty('future')
    editor.commands.setParagraph()
    expect(stored(editor).content![0]!.content![0]!.content![0]!.content![0]).toMatchObject({ type: 'paragraph', attrs: own })
  })

  it('a stored table with uneven rows can be edited from any cell', () => {
    const uneven = (): JSONContent => table([cell('A1'), cell('B1'), cell('C1')], [cell('A2')])
    const commands = ['addRowBefore', 'addRowAfter', 'addColumnBefore', 'addColumnAfter', 'deleteRow', 'deleteColumn'] as const
    for (const name of commands) {
      for (const at of ['A1', 'C1', 'A2']) {
        const editor = makeEditor(uneven())
        cursorIn(editor, at)
        expect(editor.commands[name](), `${name} at ${at}`).toBe(true)
        const rows = tables(editor)[0]!
        const [height, width] = [name.startsWith('addRow') ? 3 : name === 'deleteRow' ? 1 : 2, name.startsWith('addColumn') ? 4 : name === 'deleteColumn' ? 2 : 3]
        expect(rows.map((r) => r.length), `${name} at ${at}`).toEqual(Array(height).fill(width))
        editor.commands.undo()
        expect(tables(editor)).toEqual([[['A1', 'B1', 'C1'], ['A2', '', '']]])
      }
    }
    const stays = uneven()
    const tab = makeEditor(stays, table([cell('x', 'tableHeader')], [cell('y'), cell('z')]))
    expect(stays).toEqual(uneven())
    expect(tables(tab)[1]).toEqual([['#x', '#'], ['y', 'z']])
    cursorIn(tab, 'A2')
    press(tab, 'Tab')
    tab.view.dispatch(tab.state.tr.insertText('B2'))
    expect(tables(tab)[0]).toEqual([['A1', 'B1', 'C1'], ['A2', 'B2', '']])
  })
})

describe('keys in a table', () => {
  it('Tab and Shift-Tab move between cells; Tab in the last one adds a row', () => {
    const editor = makeEditor(grid())
    const at = (): string => editor.state.selection.$from.parent.textContent
    cursorIn(editor, 'C1')
    expect(press(editor, 'Tab')).toBe(true)
    expect(at()).toBe('A2')
    expect(press(editor, 'Tab', { shiftKey: true })).toBe(true)
    expect(at()).toBe('C1')
    cursorIn(editor, 'C3')
    expect(press(editor, 'Tab')).toBe(true)
    expect(tables(editor)[0]).toHaveLength(4)
    editor.view.dispatch(editor.state.tr.insertText('new'))
    expect(tables(editor)[0]![3]).toEqual(['new', '', ''])
  })

  it('Enter in a cell makes a new paragraph in it', () => {
    const editor = makeEditor(grid())
    cursorIn(editor, 'B2')
    press(editor, 'Enter')
    expect(tables(editor)[0]![1]).toEqual(['A2', 'B2', 'C2'])
    expect(editor.state.doc.nodeAt(cellAt(editor, 'B2'))!.childCount).toBe(2)
  })

  it('Enter with whole cells selected changes nothing; Delete empties them', () => {
    const editor = makeEditor(grid())
    selectCells(editor, 'B2', 'C3')
    const before = stored(editor)
    expect(press(editor, 'Enter')).toBe(true)
    expect(stored(editor)).toEqual(before)
    expect(press(editor, 'Delete')).toBe(true)
    expect(tables(editor)).toEqual([[HEADER, ['A2', '', ''], ['A3', '', '']]])
  })
})

describe('tables stay rectangular (LW-259)', () => {
  const edits: [string, (e: Editor) => void][] = [
    ['Enter', (e) => void press(e, 'Enter')],
    ['Backspace', (e) => void (press(e, 'Backspace') || e.commands.deleteSelection())],
    ['typing', (e) => e.view.dispatch(e.state.tr.insertText('X'))],
  ]

  it.each(edits)('%s over any selection keeps the text outside it', (_name, edit) => {
    const editor = makeEditor(p('above'), grid(), p('below'))
    const start = editor.state
    const { doc } = start
    const spots: number[] = []
    for (let pos = 0; pos <= doc.content.size; pos++) if (doc.resolve(pos).parent.inlineContent) spots.push(pos)
    const problems: string[] = []
    for (const from of spots) {
      for (const to of spots.filter((pos) => pos > from)) {
        editor.view.updateState(start)
        editor.view.dispatch(start.tr.setSelection(TextSelection.create(doc, from, to)))
        const { selection } = editor.state
        const outside = doc.textBetween(0, selection.from) + doc.textBetween(selection.to, doc.content.size)
        edit(editor)
        editor.state.doc.check()
        const uneven = tables(editor).some((rows) => new Set(rows.map((r) => r.length)).size !== 1)
        const kept = editor.state.doc.textContent.replace('X', '')
        if (uneven || (selection instanceof TextSelection && kept !== outside)) problems.push(`${from}-${to}: ${kept}`)
      }
    }
    expect(spots.length).toBeGreaterThan(30)
    expect(problems).toEqual([])
  }, 20_000)

  it('a pasted table with merged or missing cells gets plain, even rows', () => {
    const editor = makeEditor(p('x'))
    editor.commands.setTextSelection(2)
    editor.view.pasteHTML('<table><tr><td colspan="2">a</td><td>b</td></tr><tr><td rowspan="2">c</td></tr><tr><td>d</td></tr></table>', new Event('paste') as ClipboardEvent)
    expect(tables(editor).map((rows) => rows.map((r) => r.length))).toEqual([[2, 2, 2]])
    expect(JSON.stringify(stored(editor))).not.toMatch(/colspan|rowspan|colwidth/)
  })

  it('a stored table with uneven rows is not changed by opening it or by editing elsewhere', () => {
    const uneven = table([cell('a'), cell('b')], [cell('c')])
    const editor = makeEditor(uneven, p('text'))
    const before = stored(editor).content![0]
    cursorIn(editor, 'text')
    editor.view.dispatch(editor.state.tr.insertText('x'))
    expect(stored(editor).content![0]).toEqual(before)
  })
})

it('spans written by a newer version are kept as unknown attrs, and do not merge cells here (D-47)', () => {
  const content = grid()
  content.content![1]!.content![0]!.attrs = { colspan: 2, rowspan: 3, pluginData: {} }
  const editor = makeEditor(content)
  cursorIn(editor, 'B3')
  editor.commands.addRowAfter()
  expect(tables(editor)[0]!.map((r) => r.length)).toEqual([3, 3, 3, 3])
  expect(stored(editor).content![0]!.content![1]!.content![0]!.attrs).toMatchObject({ colspan: 2, rowspan: 3 })
})
