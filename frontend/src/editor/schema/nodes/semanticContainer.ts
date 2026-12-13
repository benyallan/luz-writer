import { Node, mergeAttributes } from '@tiptap/core'
import { blockAttributes } from './blockAttrs'

/**
 * semanticContainer: a block wrapper (block+) carrying the core block attrs,
 * e.g. an epigraph or verse group, or a plugin role spanning several blocks.
 */
export const SemanticContainer = Node.create({
  name: 'semanticContainer',
  group: 'block',
  content: 'block+',
  defining: true,

  addAttributes() {
    return blockAttributes()
  },

  parseHTML() {
    return [{ tag: 'section[data-type="semantic-container"]' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['section', mergeAttributes({ 'data-type': 'semantic-container' }, HTMLAttributes), 0]
  },
})
