import type { Mark as PMMark } from '@tiptap/pm/model'
import type { EditorView } from '@tiptap/pm/view'

/**
 * Returns the mark named `name` on the text at document position `pos`, as
 * ProseMirror's handleClick reports it: the text node after `pos` first, then
 * the one before it (a click on the right half of the last character of a run;
 * crossRef and externalLink are not inclusive, so ResolvedPos.marks() would
 * leave them out there).
 */
export function markAtClick(view: EditorView, pos: number, name: string): PMMark | undefined {
  const { doc } = view.state
  if (pos < 0 || pos > doc.content.size) return undefined
  const $pos = doc.resolve(pos)
  for (const node of [$pos.nodeAfter, $pos.nodeBefore]) {
    const found = node?.marks.find((m) => m.type.name === name)
    if (found) return found
  }
  return undefined
}

/** Ctrl+Click on Windows/Linux, Cmd+Click on macOS. */
export function isModClick(event: MouseEvent): boolean {
  return event.ctrlKey || event.metaKey
}
