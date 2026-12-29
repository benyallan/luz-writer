// Reading and changing the externalLink and crossRef marks (LW-095).
import type { Mark, Node as PMNode } from '@tiptap/pm/model'
import { Plugin, PluginKey, type EditorState, type Transaction } from '@tiptap/pm/state'
import { Decoration, DecorationSet } from '@tiptap/pm/view'

export type LinkName = 'externalLink' | 'crossRef'

interface Range {
  from: number
  to: number
}

export interface LinkTarget {
  /** The attrs of the link around the cursor or the selected text; null for a new one. */
  attrs: Record<string, unknown> | null
  /** The text to link; empty when there is only a cursor, and the link needs a text of its own. */
  ranges: Range[]
}

const markOf = (node: PMNode | null | undefined, name: LinkName): Mark | undefined =>
  node?.isText ? node.marks.find((m) => m.type.name === name) : undefined

/** The text in a row with `mark` in the paragraph of `pos`, around `pos`. */
function runAt(doc: PMNode, pos: number, mark: Mark): Range[] {
  const $pos = doc.resolve(pos)
  let run: Range[] = []
  let found: Range[] = []
  $pos.parent.forEach((node, offset) => {
    const from = $pos.start() + offset
    if (!node.isText || !mark.isInSet(node.marks)) return
    if (run.at(-1)?.to !== from) run = []
    run.push({ from, to: from + node.nodeSize })
    if (run[0]!.from <= pos && pos <= from + node.nodeSize) found = run
  })
  return found
}

/** The link of this kind at the selection, or the text for a new one; null where there can be none. */
export function linkAt({ doc, schema, selection }: EditorState, name: LinkName): LinkTarget | null {
  const type = schema.marks[name]!
  const { $from } = selection
  if (selection.empty) {
    if (!$from.parent.inlineContent || !$from.parent.type.allowsMarkType(type)) return null
    const mark = markOf($from.nodeAfter, name) ?? markOf($from.nodeBefore, name)
    return mark ? { attrs: mark.attrs, ranges: runAt(doc, $from.pos, mark) } : { attrs: null, ranges: [] }
  }
  const ranges: Range[] = []
  const marks: (Mark | undefined)[] = []
  for (const { $from: start, $to: end } of selection.ranges) {
    doc.nodesBetween(start.pos, end.pos, (node, pos, parent) => {
      // A footnote that is selected whole keeps its own text, and a link does not go around it.
      if (node.isInline && !node.isText) return pos < start.pos || pos + node.nodeSize > end.pos
      if (!node.isText || !parent?.type.allowsMarkType(type)) return true
      ranges.push({ from: Math.max(pos, start.pos), to: Math.min(pos + node.nodeSize, end.pos) })
      marks.push(markOf(node, name))
      return false
    })
  }
  if (ranges.length === 0) return null
  const mark = marks[0]
  if (mark) {
    const run = runAt(doc, ranges[0]!.from, mark)
    if (run.at(-1)!.to >= ranges.at(-1)!.to) return { attrs: mark.attrs, ranges: run }
  }
  return { attrs: null, ranges }
}

/** Makes or changes the link at the selection. `text` is for a link where no text is selected. */
export function setLink(state: EditorState, name: LinkName, attrs: Record<string, unknown>, text: string): Transaction {
  const { tr, schema } = state
  const target = linkAt(state, name)
  if (!target) return tr
  const mark = schema.marks[name]!.create({ ...target.attrs, ...attrs })
  // A text leads to one place.
  const other = schema.marks[name === 'crossRef' ? 'externalLink' : 'crossRef']!
  if (target.ranges.length === 0) {
    const { $from, from } = state.selection
    const node = schema.text(text, mark.addToSet(other.removeFromSet(state.storedMarks ?? $from.marks())))
    return tr.insert(from, node) // the cursor goes after it
  }
  for (const { from, to } of target.ranges) tr.removeMark(from, to, other).addMark(from, to, mark)
  return tr
}

/** Takes the link at the selection away; its text stays. */
export function removeLink(state: EditorState, name: LinkName): Transaction {
  const { tr } = state
  for (const { from, to } of linkAt(state, name)?.ranges ?? []) tr.removeMark(from, to, state.schema.marks[name]!)
  return tr
}

const LETTER_SCHEME = /^[A-Za-z][A-Za-z0-9+.-]*:/

/** What the author meant: a site or mail address may come without its https:// or mailto:. */
export function completeUrl(text: string): string {
  const t = text.trim()
  if (t === '' || /\s/.test(t)) return t
  // "example.com:8080" also reads as a scheme.
  if (/^[^/.:@]+(\.[^/.:@]+)+(:\d+)?(\/|$|[?#])/.test(t)) return `https://${t}`
  if (LETTER_SCHEME.test(t)) return t
  return /^[^/@]+@[^/@]+\.[^/@]+$/.test(t) ? `mailto:${t}` : t
}

const brokenKey = new PluginKey<DecorationSet>('brokenCrossRefs')

/** Flags each crossRef whose target `isBroken`; the document keeps it as it is. */
export function brokenRefsPlugin(isBroken: (nodeId: unknown, anchorId: unknown) => boolean): Plugin {
  const flags = (doc: PMNode): DecorationSet => {
    const out: Decoration[] = []
    doc.descendants((node, pos) => {
      const mark = markOf(node, 'crossRef')
      if (!mark || !isBroken(mark.attrs.targetNodeId, mark.attrs.targetAnchorId)) return
      out.push(Decoration.inline(pos, pos + node.nodeSize, { class: 'luz-broken-ref', title: 'The target of this reference no longer exists' }))
    })
    return DecorationSet.create(doc, out)
  }
  return new Plugin<DecorationSet>({
    key: brokenKey,
    state: {
      init: (_, { doc }) => flags(doc),
      apply: (tr, old) => (tr.docChanged || tr.getMeta(brokenKey) ? flags(tr.doc) : old),
    },
    props: { decorations: (state) => brokenKey.getState(state) },
  })
}

/** Makes the flags anew, after the list of anchors changed. */
export const checkRefs = (state: EditorState): Transaction => state.tr.setMeta(brokenKey, true)
