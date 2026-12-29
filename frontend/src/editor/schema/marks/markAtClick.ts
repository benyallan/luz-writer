import type { Mark as PMMark } from '@tiptap/pm/model'
import type { EditorView } from '@tiptap/pm/view'

/**
 * The mark named `name` that a Ctrl+Click (Cmd+Click on macOS) landed on; `selector` finds its element.
 * For the DOM's own click event: ProseMirror (1.44) calls its handleClick only where a click may start
 * a drag, so never for a plain click in a text. The end of a drag that selected text is no click.
 */
export function markAtModClick(view: EditorView, event: MouseEvent, name: string, selector: string): PMMark | undefined {
  if (!(event.ctrlKey || event.metaKey) || !view.state.selection.empty) return undefined
  const element = event.target instanceof Element ? event.target.closest(selector) : null
  if (!element || !view.dom.contains(element)) return undefined
  const { nodeAfter } = view.state.doc.resolve(view.posAtDOM(element, 0))
  return nodeAfter?.marks.find((m) => m.type.name === name)
}
