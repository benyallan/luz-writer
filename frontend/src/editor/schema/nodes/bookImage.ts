import { Node, mergeAttributes } from '@tiptap/core'
import { nullableNumberAttribute, nullableStringAttribute, pluginDataAttribute, stringAttribute } from './attrs'

/**
 * bookImage{assetPath,caption,widthPercent,anchorId}: a leaf block image.
 * assetPath is relative to the project root, under assets/. The Go validator
 * checks the path, width range and anchor; the schema only carries them.
 */
export const BookImage = Node.create({
  name: 'bookImage',
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,

  addAttributes() {
    return {
      assetPath: stringAttribute('data-asset-path', ''),
      caption: nullableStringAttribute('data-caption'),
      widthPercent: nullableNumberAttribute('data-width-percent'),
      anchorId: nullableStringAttribute('data-anchor-id', false),
      pluginData: pluginDataAttribute(true),
    }
  },

  parseHTML() {
    return [{ tag: 'figure[data-type="book-image"]' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['figure', mergeAttributes({ 'data-type': 'book-image' }, HTMLAttributes)]
  },
})
