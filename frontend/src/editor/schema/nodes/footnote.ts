import { Node, mergeAttributes } from '@tiptap/core'
import type { Node as PMNode } from '@tiptap/pm/model'
import { nullableStringAttribute, pluginDataAttribute } from './attrs'

/**
 * footnote{id,pluginData}: an inline node holding inline content with marks
 * (02-ast.min.md §FOOTNOTE). The content expression lists the inline nodes
 * explicitly so a footnote can never hold another footnote. In the text it is only a marker, which CSS
 * numbers; FootnotePopover edits what it holds (LW-093).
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

  addNodeView() {
    return ({ node }) => {
      const dom = document.createElement('sup')
      dom.className = 'luz-footnote'
      dom.dataset.type = 'footnote'
      const show = (note: PMNode): void => {
        const text = note.textContent.trim()
        dom.dataset.id = String(note.attrs.id)
        dom.title = text || 'Empty footnote'
        dom.setAttribute('aria-label', `Footnote: ${text || 'empty'}`)
        dom.classList.toggle('luz-footnote--empty', text === '')
      }
      show(node)
      return {
        dom,
        update: (next) => {
          if (next.type !== node.type) return false
          show(next)
          return true
        },
      }
    }
  },
})
