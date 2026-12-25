import { Extension, isNodeEmpty } from '@tiptap/core'
import { isHistoryTransaction } from '@tiptap/pm/history'
import { Plugin, PluginKey } from '@tiptap/pm/state'
import type { Node as PMNode } from '@tiptap/pm/model'

function countTextblocks(doc: PMNode): number {
  let count = 0
  doc.descendants((node) => {
    if (node.isTextblock) count += 1
    return !node.isTextblock
  })
  return count
}

/**
 * When all the text is selected and an edit leaves the document empty, TipTap takes it for a
 * deletion and resets what is left to plain paragraphs, outside any wrapper. With only empty
 * blocks, that also undid every other command, such as Quote or a colour, and lost the anchorId of
 * each block; undo and redo did not bring back the document they should (LW-274).
 *
 * This marks the edits that deleted nothing with the meta that TipTap's plugin checks for. It is a
 * transaction filter only because a filter sees every transaction before that plugin does.
 */
export const ClearDocumentExtension = Extension.create({
  name: 'luzClearDocument',

  addProseMirrorPlugins() {
    return [
      new Plugin({
        key: new PluginKey('luzClearDocument'),
        filterTransaction(tr, { doc }) {
          if (!tr.docChanged || !isNodeEmpty(tr.doc)) return true
          const nothingDeleted = isNodeEmpty(doc) && countTextblocks(tr.doc) >= countTextblocks(doc)
          if (nothingDeleted || isHistoryTransaction(tr)) tr.setMeta('preventClearDocument', true)
          return true
        },
      }),
    ]
  },
})
