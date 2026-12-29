// What the Inspector edits: a block around the cursor, or the semanticSpan of the selected text.
import type { Mark, Node as PMNode } from '@tiptap/pm/model'
import { NodeSelection, Selection, type EditorState, type Transaction } from '@tiptap/pm/state'
import { BLOCK_ATTR_NODE_TYPES } from '../../editor/schema'
import { setValue, type Attrs, type Property } from './storage'

export interface BlockTarget {
  pos: number
  node: PMNode
}

/** The blocks with core attrs that hold the start of the selection, from the outside in. */
export function blocksAt({ selection }: EditorState): BlockTarget[] {
  const { $from } = selection
  const out: BlockTarget[] = []
  for (let d = 1; d <= $from.depth; d++) out.push({ pos: $from.before(d), node: $from.node(d) })
  if (selection instanceof NodeSelection) out.push({ pos: selection.from, node: selection.node })
  return out.filter(({ node }) => (BLOCK_ATTR_NODE_TYPES as readonly string[]).includes(node.type.name))
}

/** Changes one property of the block at `pos`. No position moves, so the selection stays. */
export function setBlockValue(state: EditorState, pos: number, p: Property, value: unknown): Transaction {
  const node = state.doc.nodeAt(pos)!
  const next = setValue(node.attrs, p, value)
  const attr = p.namespace === 'core' ? p.key : 'pluginData'
  // What setValue took out goes back to the default of the editor schema.
  const tr = state.tr.setNodeAttribute(pos, attr, next[attr] ?? node.type.spec.attrs?.[attr]?.default ?? null)
  return state.storedMarks ? tr.setStoredMarks(state.storedMarks) : tr
}

interface Piece {
  from: number
  node: PMNode
}

export interface SpanTarget {
  /** The attrs of the first piece that has a semanticSpan. */
  attrs: Attrs
  pieces: Piece[]
}

const spanOf = (marks: readonly Mark[]): Mark | undefined => marks.find((m) => m.type.name === 'semanticSpan')

/** The selected text; with only a cursor, the semanticSpan it is in. Null when there is neither. */
export function spanAt({ doc, schema, selection }: EditorState): SpanTarget | null {
  if (selection instanceof NodeSelection) return null
  const pieces: Piece[] = []
  if (selection.empty) {
    const { $from } = selection
    const mark = spanOf($from.marks())
    if (!mark) return null
    // The nodes in a row with this mark, around the cursor.
    const runs: Piece[][] = []
    let end = -1
    $from.parent.forEach((node, offset) => {
      if (!mark.isInSet(node.marks)) return
      if (end !== offset) runs.push([])
      runs.at(-1)!.push({ from: $from.start() + offset, node })
      end = offset + node.nodeSize
    })
    const run = runs.find((r) => r[0]!.from <= $from.pos && $from.pos <= r.at(-1)!.from + r.at(-1)!.node.nodeSize)
    pieces.push(...(run ?? []))
  } else {
    for (const { $from, $to } of selection.ranges) {
      doc.nodesBetween($from.pos, $to.pos, (node, pos, parent) => {
        if (!node.isInline || !parent?.type.allowsMarkType(schema.marks.semanticSpan!)) return true
        const start = Math.max($from.pos - pos, 0)
        const end = Math.min($to.pos - pos, node.nodeSize)
        if (node.isText) pieces.push({ from: pos + start, node: node.cut(start, end) })
        else if (start > 0 || end < node.nodeSize) return true // the selection is inside a footnote
        else pieces.push({ from: pos, node })
        return false
      })
    }
  }
  if (pieces.length === 0) return null
  return { pieces, attrs: pieces.map(({ node }) => spanOf(node.marks)).find((m) => m)?.attrs ?? {} }
}

/** Changes one property of every piece; a semanticSpan with nothing left in it goes away. */
export function setSpanValue(state: EditorState, { pieces }: SpanTarget, p: Property, value: unknown): Transaction {
  const type = state.schema.marks.semanticSpan!
  const { tr } = state
  for (const { from, node } of pieces) {
    const old = spanOf(node.marks)
    const mark = type.create(setValue(old?.attrs ?? {}, p, value))
    const rest = type.removeFromSet(node.marks)
    // Not addMark: it would also change the text inside a footnote.
    tr.replaceWith(from, from + node.nodeSize, node.mark(mark.eq(type.create()) ? rest : mark.addToSet(rest)))
  }
  // No position moved, but replacing the text around the cursor moved it.
  return tr.setSelection(Selection.fromJSON(tr.doc, state.selection.toJSON()))
}
