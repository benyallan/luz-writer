import { Extension } from '@tiptap/core'
import { Plugin, PluginKey } from '@tiptap/pm/state'
import { Slice } from '@tiptap/pm/model'

/**
 * Drops the wrappers of a copied slice that paste cannot close (LW-262). A selection that starts
 * inside a nested list and runs to the end of the outer item has an item that starts with a list,
 * not with its paragraph, and ProseMirror throws when it closes such a node on paste. What the
 * wrapper holds is copied without it: the nested list keeps its items.
 */
export function copiableSlice(slice: Slice): Slice {
  let out = slice
  let node = slice.content.childCount === 1 ? slice.content.firstChild : null
  // Only the nodes open at the start and closed at the end can fail: follow the single children.
  for (let depth = 0; node && depth < slice.openStart; depth++) {
    if (depth >= slice.openEnd && !node.type.contentMatch.matchFragment(node.content)) {
      out = new Slice(node.content, slice.openStart - depth - 1, 0)
    }
    node = node.childCount === 1 ? node.firstChild : null
  }
  return out
}

export const CopiedSliceExtension = Extension.create({
  name: 'luzCopiedSlice',

  addProseMirrorPlugins() {
    return [new Plugin({ key: new PluginKey('luzCopiedSlice'), props: { transformCopied: copiableSlice } })]
  },
})
