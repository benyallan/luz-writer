// Opening a chapter at an exact place (LW-210): whoever opens a node-editor tab may ask for an
// anchor first; the tab takes the request once its editor exists. Requests are not part of the
// tab (the saved session must not jump there again), so they live here, by tab id.
import { shallowReactive } from 'vue'
import { NodeSelection, TextSelection, type EditorState } from '@tiptap/pm/state'
import type { Node as PMNode } from '@tiptap/pm/model'
import type { Editor } from '@tiptap/vue-3'

const pending = shallowReactive(new Map<string, string>())

/** Asks the tab `tabId`, open or about to be opened, to show `anchorId`. */
export function requestAnchor(tabId: string, anchorId: string): void {
  pending.set(tabId, anchorId)
}

export function hasAnchorRequest(tabId: string): boolean {
  return pending.has(tabId)
}

/** The anchor requested for `tabId`, once. */
export function takeAnchor(tabId: string): string | undefined {
  const anchorId = pending.get(tabId)
  pending.delete(tabId)
  return anchorId
}

/** Position of the first block or semantic span with `anchorId`, or null. Annotation anchors
 *  are not places to link to (D-31). */
export function findAnchor(doc: PMNode, anchorId: string): number | null {
  let found: number | null = null
  doc.descendants((node, pos) => {
    if (found !== null) return false
    if ((node.type.name !== 'annotationAnchor' && node.attrs.anchorId === anchorId)
      || node.marks.some((m) => m.type.name === 'semanticSpan' && m.attrs.anchorId === anchorId)) found = pos
    return found === null
  })
  return found
}

/** Where the text shows `pos`: the text of a footnote is not there, only its marker. */
function shownAt(doc: PMNode, pos: number): number {
  const $pos = doc.resolve(pos)
  return $pos.parent.type.name === 'footnote' ? $pos.before() : pos
}

/** A place in a text: its anchor, if it has one, and its position in the document. */
export interface TextPlace {
  anchorId: string | null
  pos: number
}

/** Where the cursor is: in the selected node, a semantic span with an anchor, or the innermost block.
 *  A block without an anchor has that of the block around it. */
export function placeOfCursor({ doc, selection }: EditorState): TextPlace | null {
  const { $head } = selection
  const node = selection instanceof NodeSelection && !selection.node.isInline ? selection.node : null
  if (!node) {
    const span = $head.marks().find((m) => m.type.name === 'semanticSpan' && m.attrs.anchorId)
    const anchorId = span?.attrs.anchorId as string | undefined
    const pos = anchorId ? findAnchor(doc, anchorId) : null
    if (anchorId && pos !== null) return { anchorId, pos }
  }
  if (!node && $head.depth === 0) return null
  let anchorId = (node?.attrs.anchorId ?? null) as string | null
  for (let depth = $head.depth; depth > 0 && !anchorId; depth--) {
    anchorId = ($head.node(depth).attrs.anchorId ?? null) as string | null
  }
  return { anchorId, pos: node ? selection.from : $head.before() }
}

/** Scrolls to `anchorId`; the cursor stays where it is. Does nothing when the text has no such anchor. */
export function scrollToAnchor(editor: Editor, anchorId: string): void {
  const pos = findAnchor(editor.state.doc, anchorId)
  if (pos !== null) scrollToPos(editor, shownAt(editor.state.doc, pos))
}

/** Scrolls to what is at `pos`; the cursor stays where it is. */
export function scrollToPos({ view }: Editor, pos: number): void {
  const dom = view.nodeDOM(pos)
  const element = dom instanceof HTMLElement ? dom : dom?.parentElement
  element?.scrollIntoView?.({ block: 'center' })
}

/**
 * Puts the cursor at `anchorId` and scrolls it into view; false when the text has no such anchor.
 * With `focus` false the keyboard focus stays where it is.
 */
export function revealAnchor(editor: Editor, anchorId: string, focus = true): boolean {
  const { state, view } = editor
  const place = findAnchor(state.doc, anchorId)
  if (place === null) return false
  const pos = shownAt(state.doc, place)
  const node = state.doc.nodeAt(pos)
  const selection = node && !node.isText && node.isAtom && NodeSelection.isSelectable(node)
    ? NodeSelection.create(state.doc, pos)
    : TextSelection.near(state.doc.resolve(pos))
  view.dispatch(state.tr.setSelection(selection))
  if (focus) view.focus()
  scrollToPos(editor, pos)
  return true
}
