import { Node, mergeAttributes } from '@tiptap/core'
import { nullableStringAttribute, pluginDataAttribute } from './attrs'

/**
 * annotationAnchor{id}: an invisible inline leaf that anchors annotations[]
 * and plugin proposals. It emits nothing in the output.
 */
export const AnnotationAnchor = Node.create({
  name: 'annotationAnchor',
  group: 'inline',
  inline: true,
  atom: true,
  selectable: false,

  addAttributes() {
    return {
      id: nullableStringAttribute('data-id', false),
      pluginData: pluginDataAttribute(false),
    }
  },

  parseHTML() {
    return [{ tag: 'span[data-type="annotation-anchor"]' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['span', mergeAttributes({ 'data-type': 'annotation-anchor' }, HTMLAttributes)]
  },
})
