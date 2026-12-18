import { Node, mergeAttributes } from '@tiptap/core'
import {
  hasDataAttribute,
  nullableNumberAttribute,
  nullableStringAttribute,
  pluginDataAttribute,
  stringAttribute,
} from './attrs'

/**
 * bookImage{assetPath,caption,widthPercent,anchorId}: a leaf block image.
 * assetPath is relative to the project root, under assets/. The Go validator
 * checks the path, width range and anchor; the schema only carries them.
 *
 * The Go validator rejects an empty assetPath, so an image must not be created without one
 * (LW-194): insert images with the insertBookImage command, which refuses an empty path, and
 * pasted figures without a data-asset-path are skipped. (The schema attr keeps its '' default:
 * TipTap 2's `isRequired` does not reach the ProseMirror schema.)
 */
declare module '@tiptap/core' {
  interface Commands<ReturnType> {
    bookImage: {
      /** Inserts a bookImage at the selection; returns false, inserting nothing, for an empty path. */
      insertBookImage: (attrs: {
        assetPath: string
        caption?: string | null
        widthPercent?: number | null
        anchorId?: string | null
      }) => ReturnType
    }
  }
}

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
    return [{ tag: 'figure[data-type="book-image"]', getAttrs: hasDataAttribute('data-asset-path') }]
  },

  addCommands() {
    return {
      insertBookImage:
        (attrs) =>
        ({ commands }) => {
          const assetPath = attrs.assetPath.trim()
          if (assetPath === '') return false
          return commands.insertContent({ type: this.name, attrs: { ...attrs, assetPath } })
        },
    }
  },

  renderHTML({ HTMLAttributes }) {
    return ['figure', mergeAttributes({ 'data-type': 'book-image' }, HTMLAttributes)]
  },
})
