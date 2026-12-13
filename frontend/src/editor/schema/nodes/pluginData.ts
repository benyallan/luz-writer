import { Extension } from '@tiptap/core'
import { pluginDataAttribute } from './attrs'

/**
 * StarterKit block nodes without core block attrs. Like every other block
 * node of the schema they carry attrs.pluginData with the contract default
 * `{}`. doc, text and hardBreak carry no pluginData: the document's own
 * pluginData lives on NodeDocument, outside doc.
 */
export const PLUGIN_DATA_LIST_NODE_TYPES = ['bulletList', 'orderedList', 'listItem'] as const

/** Adds attrs.pluginData to the StarterKit list nodes. */
export const PluginDataExtension = Extension.create({
  name: 'luzPluginData',

  addGlobalAttributes() {
    return [
      {
        types: [...PLUGIN_DATA_LIST_NODE_TYPES],
        attributes: { pluginData: pluginDataAttribute(true) },
      },
    ]
  },
})
