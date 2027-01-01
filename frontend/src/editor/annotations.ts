// Where the annotations of a chapter are in its text (LW-096), the highlight of one of them, and the
// marks of the open comments (LW-344). Highlight and marks are decorations: they never change the
// document.
import { closeHistory } from '@tiptap/pm/history'
import { Plugin, PluginKey, Selection, type EditorState, type Transaction } from '@tiptap/pm/state'
import type { Node as PMNode } from '@tiptap/pm/model'
import { Decoration, DecorationSet } from '@tiptap/pm/view'

/** The positions of the annotation anchors of a text, by id. */
export function anchorPositions(doc: PMNode): Map<string, number> {
  const found = new Map<string, number>()
  doc.descendants((node, pos) => {
    const id = node.type.name === 'annotationAnchor' ? (node.attrs.id as string | null) : null
    if (id && !found.has(id)) found.set(id, pos)
  })
  return found
}

export interface Place {
  from: number
  to: number
  /** The range is a node (a block, or the marker of a footnote), not a piece of text. */
  node: boolean
}

/**
 * What the annotation at the anchor `pos` is about: `original` when it still follows the anchor
 * (D-31: in the same block, up to the next node that is not text), otherwise the block. The text of a
 * footnote is not in the page, so there it is the marker.
 */
export function placeOf(doc: PMNode, pos: number, original = ''): Place {
  const $pos = doc.resolve(pos)
  const { parent } = $pos
  if (original !== '' && parent.type.name !== 'footnote') {
    let text = ''
    for (let i = $pos.index() + 1; i < parent.childCount && parent.child(i).isText; i++) text += parent.child(i).text ?? ''
    if (text.startsWith(original)) return { from: pos + 1, to: pos + 1 + original.length, node: false }
  }
  return { from: $pos.before(), to: $pos.after(), node: true }
}

const key = new PluginKey<DecorationSet>('luzAnnotationHighlight')

export function highlightPlugin(): Plugin<DecorationSet> {
  return new Plugin({
    key,
    state: {
      init: () => DecorationSet.empty,
      apply(tr, shown) {
        const place = tr.getMeta(key) as Place | null | undefined
        if (place === undefined) return shown.map(tr.mapping, tr.doc)
        if (place === null) return DecorationSet.empty
        const attrs = { class: 'luz-annotated' }
        return DecorationSet.create(tr.doc, [
          place.node ? Decoration.node(place.from, place.to, attrs) : Decoration.inline(place.from, place.to, attrs),
        ])
      },
    },
    props: { decorations: (state) => key.getState(state) },
  })
}

/** Highlights `place`, or nothing. */
export function highlight(state: EditorState, place: Place | null): Transaction {
  return state.tr.setMeta(key, place)
}

function canAnchor({ doc, schema }: EditorState, pos: number): boolean {
  const $pos = doc.resolve(pos)
  return $pos.parent.inlineContent && $pos.parent.canReplaceWith($pos.index(), $pos.index(), schema.nodes.annotationAnchor!)
}

/** Where a comment about the selection goes: where it starts; null where there can be none. */
export function commentPlace(state: EditorState): number | null {
  const { from } = state.selection
  return canAnchor(state, from) ? from : null
}

/**
 * Puts the anchor `id` at `pos`, or in the nearest text when the text that was there is gone; null
 * when there is no text. An Undo step of its own.
 */
export function insertAnchor(state: EditorState, pos: number, id: string): Transaction | null {
  const { doc, schema } = state
  let at = Math.min(pos, doc.content.size)
  if (!canAnchor(state, at)) {
    const $near = doc.resolve(at)
    at = (Selection.findFrom($near, 1, true) ?? Selection.findFrom($near, -1, true))?.from ?? at
  }
  if (!canAnchor(state, at)) return null
  const $at = doc.resolve(at)
  // In the middle of a span or a link it belongs to it, or it would cut it in two.
  const after = $at.nodeAfter?.marks ?? []
  const marks = $at.nodeBefore?.marks.filter((m) => m.isInSet(after)) ?? []
  return closeHistory(state.tr).insert(at, schema.nodes.annotationAnchor!.create({ id }, null, marks))
}

/** Takes the anchor `id` out of the text, as an Undo step of its own. */
export function deleteAnchor(state: EditorState, id: string): Transaction | null {
  const pos = anchorPositions(state.doc).get(id)
  return pos === undefined ? null : closeHistory(state.tr).delete(pos, pos + 1)
}

const marksKey = new PluginKey<DecorationSet>('luzCommentMarks')

/** Marks the anchors with an open comment; a click on one calls `open`. */
export function commentMarksPlugin(hasComment: (anchorId: string) => boolean, open: (anchorId: string) => void): Plugin<DecorationSet> {
  const marks = (doc: PMNode): DecorationSet =>
    DecorationSet.create(doc, [...anchorPositions(doc)]
      .filter(([id]) => hasComment(id))
      .map(([id, pos]) => Decoration.node(pos, pos + 1, { class: 'luz-comment-mark', title: 'Comment', 'data-comment-at': id })))
  return new Plugin({
    key: marksKey,
    state: {
      init: (_, { doc }) => marks(doc),
      apply: (tr, old) => (tr.docChanged || tr.getMeta(marksKey) ? marks(tr.doc) : old),
    },
    props: {
      decorations: (state) => marksKey.getState(state),
      handleDOMEvents: {
        click(_view, event) {
          const id = event.target instanceof Element ? event.target.closest<HTMLElement>('.luz-comment-mark')?.dataset.commentAt : undefined
          if (id) open(id)
          return false
        },
      },
    },
  })
}

/** Makes the marks anew, after the comments changed. */
export const checkComments = (state: EditorState): Transaction => state.tr.setMeta(marksKey, true)
