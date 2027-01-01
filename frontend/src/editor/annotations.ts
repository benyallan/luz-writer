// Where the annotations of a chapter are in its text (LW-096), and the highlight of one of them. The
// highlight is a decoration: it never changes the document.
import { Plugin, PluginKey, type EditorState, type Transaction } from '@tiptap/pm/state'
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
