import type { Mark as PMMark } from '@tiptap/pm/model'
import type { EditorView } from '@tiptap/pm/view'

/** Where the button went down last, by editor. A plugin that uses markAtModClick records it. */
const pressed = new WeakMap<EditorView, { x: number; y: number }>()

export function recordPress(view: EditorView, { clientX: x, clientY: y }: MouseEvent): false {
  pressed.set(view, { x, y })
  return false
}

/** How far the mouse may move in a click, in pixels. */
const SLACK = 4

/** Whether the button went down somewhere else: the end of a drag. */
function dragged(view: EditorView, { clientX, clientY }: MouseEvent): boolean {
  const from = pressed.get(view)
  return from !== undefined && Math.hypot(clientX - from.x, clientY - from.y) > SLACK
}

/**
 * The mark named `name` that a Ctrl+Click (Cmd+Click on macOS) landed on; `selector` finds its element.
 * For the DOM's own click event: ProseMirror (1.44) calls its handleClick only where a click may start
 * a drag, so never for a plain click in a text. The end of a drag is no click.
 */
export function markAtModClick(view: EditorView, event: MouseEvent, name: string, selector: string): PMMark | undefined {
  if (!(event.ctrlKey || event.metaKey) || dragged(view, event)) return undefined
  const element = event.target instanceof Element ? event.target.closest(selector) : null
  if (!element || !view.dom.contains(element)) return undefined
  const { nodeAfter } = view.state.doc.resolve(view.posAtDOM(element, 0))
  return nodeAfter?.marks.find((m) => m.type.name === name)
}
