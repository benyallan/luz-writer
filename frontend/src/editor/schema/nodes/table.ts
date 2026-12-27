import { Node, mergeAttributes, type Attributes, type CommandProps, type JSONContent } from '@tiptap/core'
import { Table as TiptapTable } from '@tiptap/extension-table'
import type { Node as PMNode, Schema } from '@tiptap/pm/model'
import { TextSelection, type EditorState } from '@tiptap/pm/state'
import { CellSelection, isInTable, selectedRect } from '@tiptap/pm/tables'
import { pluginDataAttribute } from './attrs'

/*
 * Tables (LW-255). The table node is TipTap's, for its commands, its keys and the prosemirror-tables
 * plugin, which selects cells and keeps every row with the same number of cells. The row and the
 * cells are our own: TipTap's add colspan, rowspan and colwidth, and the contract gives a cell no
 * such attrs. A table never has merged cells.
 */

/**
 * prosemirror-tables computes with the spans of every cell, so the editor declares them, always 1.
 * They never leave it: unpackUnknownAttrs drops them (EDITOR_ONLY_ATTRS), and HTML that is pasted
 * or copied does not carry them.
 */
const SPAN_ATTRS: Attributes = {
  colspan: { default: 1, parseHTML: () => 1, rendered: false },
  rowspan: { default: 1, parseHTML: () => 1, rendered: false },
}

/**
 * Gives the short rows of stored tables empty cells at the end, where the PDF has them too. The
 * plugin evens rows only after a first edit, and until then its commands on a short row throw or
 * hit the wrong cell. Never mutates `node`.
 */
export function evenTables(node: JSONContent): JSONContent {
  if (!node.content) return node
  const content = node.content.map(evenTables)
  if (node.type !== 'table') return { ...node, content }
  const width = Math.max(...content.map((row) => row.content?.length ?? 0))
  return {
    ...node,
    content: content.map((row) => {
      const cells = row.content ?? []
      if (row.type !== 'tableRow' || cells.length === width) return row
      const type = cells[0]?.type ?? 'tableCell'
      const added = Array.from({ length: width - cells.length }, () => ({ type, content: [{ type: 'paragraph' }] }))
      return { ...row, content: [...cells, ...added] }
    }),
  }
}

function newTable(schema: Schema, rows: number, cols: number, withHeaderRow: boolean): PMNode {
  const { table, tableRow, tableCell, tableHeader } = schema.nodes
  const row = (header: boolean): PMNode =>
    tableRow!.createChecked(null, Array.from({ length: cols }, () => (header ? tableHeader! : tableCell!).createAndFill()!))
  return table!.createChecked(null, Array.from({ length: rows }, (_, i) => row(withHeaderRow && i === 0)))
}

/**
 * Where a new table goes: after the block of the cursor, so that no block is cut in two (both
 * halves would keep its role), or in place of an empty paragraph with no anchor and no role. Null
 * where a table cannot go: in a cell of another table or in a footnote.
 */
function placeForTable(state: EditorState): { from: number; to: number } | null {
  if (isInTable(state)) return null
  const { $to } = state.selection
  const { table } = state.schema.nodes
  const block = $to.parent
  if (!block.isTextblock) {
    return block.canReplaceWith($to.index(), $to.index(), table!) ? { from: $to.pos, to: $to.pos } : null
  }
  const outer = $to.node(-1)
  const index = $to.index(-1)
  const plain = block.type.name === 'paragraph' && block.content.size === 0 && !block.attrs.anchorId && (block.attrs.role ?? 'none') === 'none'
  if (plain && outer.canReplaceWith(index, index + 1, table!)) return { from: $to.before(), to: $to.after() }
  return outer.canReplaceWith(index + 1, index + 1, table!) ? { from: $to.after(), to: $to.after() } : null
}

/** Whether the selected cells take the whole height or width of their table. */
function spansTable(state: EditorState, axis: 'rows' | 'columns'): boolean {
  if (!isInTable(state)) return false
  const { map, top, bottom, left, right } = selectedRect(state)
  return axis === 'rows' ? top === 0 && bottom === map.height : left === 0 && right === map.width
}

export const Table = TiptapTable.extend({
  addAttributes() {
    return { pluginData: pluginDataAttribute(true) }
  },

  renderHTML({ HTMLAttributes }) {
    return ['table', mergeAttributes(HTMLAttributes), ['tbody', 0]]
  },

  addCommands() {
    const parent = this.parent!()
    return {
      ...parent,

      insertTable:
        ({ rows = 3, cols = 3, withHeaderRow = true } = {}) =>
        ({ state, tr, dispatch }: CommandProps) => {
          const place = placeForTable(state)
          if (!place) return false
          if (!dispatch) return true
          const table = newTable(state.schema, rows, cols, withHeaderRow)
          tr.replaceWith(place.from, place.to, table)
          const end = place.from + table.nodeSize
          // The author needs a line to go on writing below the table.
          if (!tr.doc.resolve(end).nodeAfter) tr.insert(end, state.schema.nodes.paragraph!.create())
          tr.setSelection(TextSelection.near(tr.doc.resolve(place.from + 1))).scrollIntoView()
          // Over empty blocks that are all selected, TipTap would take this for a deletion of all the text and
          // pull the table out of its quote or list (LW-276; see ClearDocumentExtension).
          tr.setMeta('preventClearDocument', true)
          return true
        },

      // TipTap's skips the first cell when every row starts with a header cell, as in a table of one row.
      toggleHeaderRow:
        () =>
        ({ state, tr, dispatch }: CommandProps) => {
          if (!isInTable(state)) return false
          if (!dispatch) return true
          const { table, tableStart } = selectedRect(state)
          const { tableCell, tableHeader } = state.schema.nodes
          const first = table.firstChild!
          let all = true
          first.forEach((cell) => (all = all && cell.type === tableHeader))
          first.forEach((cell, offset) => tr.setNodeMarkup(tableStart + 1 + offset, all ? tableCell : tableHeader, cell.attrs))
          return true
        },

      // Deleting every row or every column is deleting the table; TipTap's commands do nothing then.
      deleteRow: () => (props: CommandProps) => (spansTable(props.state, 'rows') ? parent.deleteTable!() : parent.deleteRow!())(props),
      deleteColumn: () => (props: CommandProps) => (spansTable(props.state, 'columns') ? parent.deleteTable!() : parent.deleteColumn!())(props),
    }
  },

  addKeyboardShortcuts() {
    return {
      ...this.parent?.(),
      // With whole cells selected, Enter would put a new block in the first one.
      Enter: ({ editor }) => editor.state.selection instanceof CellSelection,
    }
  },
})

export const TableRow = Node.create({
  name: 'tableRow',
  tableRole: 'row',
  content: '(tableCell | tableHeader)+',

  addAttributes() {
    return { pluginData: pluginDataAttribute(true) }
  },

  parseHTML() {
    return [{ tag: 'tr' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['tr', mergeAttributes(HTMLAttributes), 0]
  },
})

export const TableCell = Node.create({
  name: 'tableCell',
  tableRole: 'cell',
  content: 'block+',
  isolating: true,

  addAttributes() {
    return { ...SPAN_ATTRS, pluginData: pluginDataAttribute(true) }
  },

  parseHTML() {
    return [{ tag: 'td' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['td', mergeAttributes(HTMLAttributes), 0]
  },
})

export const TableHeader = Node.create({
  name: 'tableHeader',
  tableRole: 'header_cell',
  content: 'block+',
  isolating: true,

  addAttributes() {
    return { ...SPAN_ATTRS, pluginData: pluginDataAttribute(true) }
  },

  parseHTML() {
    return [{ tag: 'th' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['th', mergeAttributes(HTMLAttributes), 0]
  },
})
