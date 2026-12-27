import { Extension } from '@tiptap/core'
import { Plugin, PluginKey, Selection, type EditorState, type Transaction } from '@tiptap/pm/state'
import type { Mark, Node as PMNode } from '@tiptap/pm/model'
import { Mapping, ReplaceStep } from '@tiptap/pm/transform'
import { newUlid } from '../../utils/ulid'

/*
 * No edit leaves two places with one id (LW-257). Go refuses to save a document that repeats an
 * anchorId, a footnote id or an annotationAnchor id, and many edits copy them: pasting a copied
 * block, lifting a block out of the middle of a quote, or applying a span with an anchor over two
 * blocks or over a footnote, whose own text then gets the mark too.
 *
 * After every edit, the place that had the id keeps it (the first one when the id is new). Any
 * other place is a copy:
 * - a block, image or span loses the anchorId and keeps everything else;
 * - a footnote gets an id of its own;
 * - an annotationAnchor, which is invisible and belongs to one annotation, is removed.
 *
 * Content set by the host with setContent(content, false) is not an edit and is left alone.
 */

type Kind = 'anchor' | 'footnote' | 'annotation'

interface Place {
  from: number
  to: number
  /** The inline nodes of a span; a node's own id has none. */
  span: number[] | null
}

const SPAN = 'semanticSpan'

const spanOf = (node: PMNode): Mark | undefined => node.marks.find((m) => m.type.name === SPAN)

function ownId(node: PMNode): [Kind, string] | undefined {
  const name = node.type.name
  const kind: Kind = name === 'footnote' ? 'footnote' : name === 'annotationAnchor' ? 'annotation' : 'anchor'
  const id: unknown = kind === 'anchor' ? node.attrs.anchorId : node.attrs.id
  return typeof id === 'string' && id !== '' ? [kind, id] : undefined
}

function spanAnchorOf(node: PMNode | null): string | undefined {
  const id: unknown = node ? spanOf(node)?.attrs.anchorId : undefined
  return typeof id === 'string' && id !== '' ? id : undefined
}

/**
 * Whether these edits can have left an id in two places. Scanning a long book takes milliseconds,
 * too much for every key (LW-269), so plain typing and deleting is told apart here: it brings no
 * id and does not cut a span with an anchor in two. Any other edit may repeat one.
 */
export function mayRepeatIds(transactions: readonly Transaction[]): boolean {
  return transactions.some((tr) =>
    tr.steps.some((step, i) => {
      if (!(step instanceof ReplaceStep)) return true
      let brings = false
      step.slice.content.descendants((node) => {
        brings ||= ownId(node) !== undefined || spanAnchorOf(node) !== undefined
        return !brings
      })
      if (brings) return true
      const doc = tr.docs[i]!
      const left = spanAnchorOf(doc.resolve(step.from).nodeBefore)
      return left !== undefined && left === spanAnchorOf(doc.resolve(step.to).nodeAfter)
    }),
  )
}

/** Every place that holds an id, by kind and id, in document order. */
function placesOf(doc: PMNode): Map<string, Place[]> {
  const places = new Map<string, Place[]>()
  const add = (kind: Kind, id: string, place: Place): void => {
    const key = `${kind}:${id}`
    const list = places.get(key)
    if (list) list.push(place)
    else places.set(key, [place])
  }
  // A span cut by other marks is several siblings in a row with one anchor: one place, as in Go.
  // Kept per parent, since the content of a footnote comes between it and its next sibling.
  const runs = new Map<PMNode, { id: string; place: Place }>()
  doc.descendants((node, pos, parent) => {
    const own = ownId(node)
    if (own) add(own[0], own[1], { from: pos, to: pos + node.nodeSize, span: null })
    if (!node.isInline || !parent) return
    const id = spanAnchorOf(node)
    if (id === undefined) return
    const run = runs.get(parent)
    if (run && run.id === id && run.place.to === pos) {
      run.place.to = pos + node.nodeSize
      run.place.span!.push(pos)
      return
    }
    const place: Place = { from: pos, to: pos + node.nodeSize, span: [pos] }
    runs.set(parent, { id, place })
    add('anchor', id, place)
  })
  return places
}

/** The place of `list` that had the id before the edit; the first one when none did. */
function originalOf(list: Place[], before: Place[] | undefined, mapping: Mapping): Place {
  for (const old of before ?? []) {
    const start = mapping.map(old.from)
    const same = list.find((p) => (p.span ? p.from <= start && start < p.to : p.from === start))
    if (same) return same
  }
  return list[0]!
}

/** `marks` with no anchorId on its semanticSpan, which goes too when nothing else is left in it. */
export function withoutSpanAnchor(marks: readonly Mark[]): readonly Mark[] {
  const mark = marks.find((m) => m.type.name === SPAN)
  if (!mark?.attrs.anchorId) return marks
  const clean = mark.type.create({ ...mark.attrs, anchorId: null })
  const rest = mark.removeFromSet(marks)
  return clean.eq(mark.type.create()) ? rest : clean.addToSet(rest)
}

function dropSpanAnchor(tr: Transaction, pos: number): void {
  const node = tr.doc.nodeAt(pos)!
  // Not removeMark and addMark: they would also change the text inside a footnote.
  tr.replaceWith(pos, pos + node.nodeSize, node.mark(withoutSpanAnchor(node.marks)))
}

/** The transaction that makes the ids of `state` unique again, or null when they are. */
export function uniqueIdsTransaction(transactions: readonly Transaction[], old: EditorState, state: EditorState): Transaction | null {
  const repeated = [...placesOf(state.doc)].filter(([, list]) => list.length > 1)
  if (repeated.length === 0) return null

  const before = placesOf(old.doc)
  const mapping = new Mapping()
  for (const tr of transactions) mapping.appendMapping(tr.mapping)

  const tr = state.tr
  const removed: number[] = []
  for (const [key, list] of repeated) {
    const original = originalOf(list, before.get(key), mapping)
    for (const place of list) {
      if (place === original) continue
      // None of these changes moves a position.
      if (place.span) place.span.forEach((pos) => dropSpanAnchor(tr, pos))
      else if (key.startsWith('footnote:')) tr.setNodeAttribute(place.from, 'id', newUlid())
      else if (key.startsWith('annotation:')) removed.push(place.from)
      else tr.setNodeAttribute(place.from, 'anchorId', null)
    }
  }
  // Replacing the text around the cursor would have moved it.
  tr.setSelection(Selection.fromJSON(tr.doc, state.selection.toJSON()))
  removed.sort((a, b) => b - a).forEach((pos) => tr.delete(pos, pos + 1))
  // The steps above cleared the marks the next typed character gets.
  if (state.storedMarks) tr.setStoredMarks(state.storedMarks)
  return tr
}

export const UniqueIdsExtension = Extension.create({
  name: 'luzUniqueIds',

  addProseMirrorPlugins() {
    return [
      new Plugin({
        key: new PluginKey('luzUniqueIds'),
        appendTransaction: (transactions, old, state) => {
          if (!transactions.some((tr) => tr.docChanged) || transactions.some((tr) => tr.getMeta('preventUpdate') === true)) return null
          if (!mayRepeatIds(transactions)) return null
          return uniqueIdsTransaction(transactions, old, state)
        },
      }),
    ]
  },
})
