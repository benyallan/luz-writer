import { Extension, isNodeEmpty } from '@tiptap/core'
import { isHistoryTransaction } from '@tiptap/pm/history'
import { Plugin, PluginKey } from '@tiptap/pm/state'

/**
 * When all the text is selected and an edit leaves the document empty, TipTap takes it for a
 * deletion and resets what is left to plain paragraphs, outside any wrapper. With only empty
 * blocks, that also undid every other command, such as Quote or a colour, and lost the anchorId of
 * each block; undo and redo did not bring back the document they should (LW-274).
 *
 * This sets the meta that TipTap's plugin checks for on undo, on redo, on content set by the host
 * (a remote reload) and on edits that deleted nothing. A deletion leaves a cursor; a command that
 * changes empty blocks leaves them selected. It is a transaction filter only because a filter sees
 * every transaction before that plugin does.
 */
export const ClearDocumentExtension = Extension.create({
  name: 'luzClearDocument',

  addProseMirrorPlugins() {
    return [
      new Plugin({
        key: new PluginKey('luzClearDocument'),
        filterTransaction(tr) {
          if (!tr.docChanged || !isNodeEmpty(tr.doc)) return true
          const nothingDeleted = !tr.selection.empty
          // setContent(content, false) sets preventUpdate.
          const setByHost = tr.getMeta('preventUpdate') === true
          if (nothingDeleted || setByHost || isHistoryTransaction(tr)) tr.setMeta('preventClearDocument', true)
          return true
        },
      }),
    ]
  },
})
