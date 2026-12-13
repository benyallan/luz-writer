import { Node, mergeAttributes } from '@tiptap/core'
import { nullableStringAttribute, pluginDataAttribute } from './attrs'

/**
 * footnote{id,pluginData}: an inline node holding inline content with marks
 * (02-ast.min.md §FOOTNOTE). The content expression lists the inline nodes
 * explicitly so a footnote can never hold another footnote.
 */
export const Footnote = Node.create({
  name: 'footnote',
  group: 'inline',
  inline: true,
  atom: true,
  selectable: true,
  content: '(text | hardBreak | annotationAnchor)*',

  addAttributes() {
    return {
      id: nullableStringAttribute('data-id', false),
      pluginData: pluginDataAttribute(true),
    }
  },

  parseHTML() {
    return [{ tag: 'span[data-type="footnote"]' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['span', mergeAttributes({ 'data-type': 'footnote' }, HTMLAttributes), 0]
  },
})
