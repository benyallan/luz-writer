import { Node, mergeAttributes } from '@tiptap/core'
import {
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
 * The Go validator rejects a document with an empty or unsafe assetPath, so an image must not be
 * created with one (LW-194, LW-235): insert images with the insertBookImage command, which refuses
 * such a path, and pasted figures with one are skipped. (The schema attr keeps its '' default:
 * TipTap 2's `isRequired` does not reach the ProseMirror schema.)
 */
declare module '@tiptap/core' {
  interface Commands<ReturnType> {
    bookImage: {
      /** Inserts a bookImage at the selection; returns false, inserting nothing, for a path that Go refuses. */
      insertBookImage: (attrs: {
        assetPath: string
        caption?: string | null
        widthPercent?: number | null
        anchorId?: string | null
      }) => ReturnType
    }
  }
}

/** The path of an image without the spaces around it, or null when Go would refuse it:
 *  assetPathProblem in internal/compiler/ast/validate.go. */
function usablePath(raw: string | null): string | null {
  const path = (raw ?? '').trim()
  if (/[\\{}%#~^$&"\p{Cc}\p{Cf}\p{Cs}]/u.test(path)) return null
  const [root, ...rest] = path.split('/')
  return root === 'assets' && rest.length > 0 && rest.every((s) => !['', '.', '..'].includes(s)) ? path : null
}

const PATH_ATTRIBUTE = 'data-asset-path'

export const BookImage = Node.create({
  name: 'bookImage',
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,

  addAttributes() {
    return {
      assetPath: {
        ...stringAttribute(PATH_ATTRIBUTE, ''),
        parseHTML: (element: HTMLElement) => usablePath(element.getAttribute(PATH_ATTRIBUTE)) ?? '',
      },
      caption: nullableStringAttribute('data-caption'),
      widthPercent: nullableNumberAttribute('data-width-percent'),
      anchorId: nullableStringAttribute('data-anchor-id', false),
      pluginData: pluginDataAttribute(true),
    }
  },

  parseHTML() {
    return [{ tag: 'figure[data-type="book-image"]', getAttrs: (e) => (usablePath(e.getAttribute(PATH_ATTRIBUTE)) === null ? false : null) }]
  },

  addCommands() {
    return {
      insertBookImage:
        (attrs) =>
        ({ commands }) => {
          const assetPath = usablePath(attrs.assetPath)
          if (assetPath === null) return false
          return commands.insertContent({ type: this.name, attrs: { ...attrs, assetPath } })
        },
    }
  },

  renderHTML({ HTMLAttributes }) {
    return ['figure', mergeAttributes({ 'data-type': 'book-image' }, HTMLAttributes)]
  },
})
