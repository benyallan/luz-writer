import { Mark, mergeAttributes } from '@tiptap/core'
import { nullableStringAttribute, pluginDataAttribute } from '../nodes/attrs'

/** The only textColor form the AST accepts (02-ast.min.md, Go validator). */
const HEX_COLOR = /^#[0-9A-Fa-f]{6}$/

/**
 * semanticSpan{textColor?, role?, anchorId?, pluginData?} (02-ast.min.md §INLINE MARKS).
 * textColor is "#RRGGBB" or null, role a span role (plugins only, D-27) or null, anchorId a
 * safe anchor or null. pluginData, when absent, stays absent. The Go validator checks the
 * values; the editor only carries them.
 */
export const SemanticSpan = Mark.create({
  name: 'semanticSpan',

  addAttributes() {
    return {
      textColor: {
        ...nullableStringAttribute('data-text-color'),
        // Show the colour in the editor as well as storing it. Only a #RRGGBB value reaches the
        // style attribute, so a crafted textColor cannot inject CSS into the webview.
        renderHTML: (attributes: Record<string, unknown>) => {
          const value = attributes.textColor
          if (typeof value !== 'string') return {}
          return HEX_COLOR.test(value)
            ? { 'data-text-color': value, style: `color: ${value}` }
            : { 'data-text-color': value }
        },
      },
      role: nullableStringAttribute('data-role'),
      // An anchor id must stay unique: never carry it over when the text is split.
      anchorId: nullableStringAttribute('data-anchor-id', false),
      pluginData: pluginDataAttribute(false),
    }
  },

  parseHTML() {
    return [{ tag: 'span[data-type="semantic-span"]' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['span', mergeAttributes({ 'data-type': 'semantic-span' }, HTMLAttributes), 0]
  },
})
