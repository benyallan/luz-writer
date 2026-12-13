import { Extension, type Attribute } from '@tiptap/core'
import { nullableStringAttribute, pluginDataAttribute, stringAttribute } from './attrs'

/** Node types that carry the core block attrs (02-ast.min.md §BLOCK ATTRS). */
export const BLOCK_ATTR_NODE_TYPES = ['paragraph', 'heading', 'blockquote', 'semanticContainer'] as const

export type TextAlign = 'inherit' | 'left' | 'center' | 'right' | 'justify'
export type TocLevel = 1 | 2 | 3 | 4

/** Core block attrs, keys exactly as in the contract. */
export interface BlockAttrs {
  role: string
  includeInToc: boolean
  tocLevel: TocLevel
  tocTitle: string | null
  anchorId: string | null
  textColor: string | null
  textAlign: TextAlign
  pluginData: Record<string, Record<string, unknown>>
}

/** Contract defaults, in contract order. */
export const BLOCK_ATTR_DEFAULTS: Readonly<Omit<BlockAttrs, 'pluginData'>> = Object.freeze({
  role: 'none',
  includeInToc: false,
  tocLevel: 1,
  tocTitle: null,
  anchorId: null,
  textColor: null,
  textAlign: 'inherit',
})

/**
 * Attribute specs for the core block attrs. Structural attrs (role, TOC,
 * anchorId, pluginData) are not copied to the new block on Enter, so a split
 * never duplicates a chapter role or a \label anchor; textColor and textAlign
 * are kept, like formatting.
 */
export function blockAttributes(): Record<keyof BlockAttrs, Attribute> {
  return {
    role: stringAttribute('data-role', BLOCK_ATTR_DEFAULTS.role, false),
    includeInToc: {
      default: BLOCK_ATTR_DEFAULTS.includeInToc,
      keepOnSplit: false,
      parseHTML: (element) => element.getAttribute('data-include-in-toc') === 'true',
      renderHTML: (attributes) => (attributes.includeInToc === true ? { 'data-include-in-toc': 'true' } : {}),
    },
    tocLevel: {
      default: BLOCK_ATTR_DEFAULTS.tocLevel,
      keepOnSplit: false,
      parseHTML: (element) => {
        const n = Number.parseInt(element.getAttribute('data-toc-level') ?? '', 10)
        return n >= 1 && n <= 4 ? n : BLOCK_ATTR_DEFAULTS.tocLevel
      },
      renderHTML: (attributes) =>
        typeof attributes.tocLevel === 'number' ? { 'data-toc-level': String(attributes.tocLevel) } : {},
    },
    tocTitle: nullableStringAttribute('data-toc-title', false),
    anchorId: nullableStringAttribute('data-anchor-id', false),
    textColor: {
      default: BLOCK_ATTR_DEFAULTS.textColor,
      parseHTML: (element) => element.getAttribute('data-text-color'),
      renderHTML: (attributes) => {
        const c: unknown = attributes.textColor
        return typeof c === 'string' ? { 'data-text-color': c, style: `color: ${c}` } : {}
      },
    },
    textAlign: {
      default: BLOCK_ATTR_DEFAULTS.textAlign,
      parseHTML: (element) => element.getAttribute('data-text-align') ?? BLOCK_ATTR_DEFAULTS.textAlign,
      renderHTML: (attributes) => {
        const a: unknown = attributes.textAlign
        if (typeof a !== 'string' || a === 'inherit') return {}
        return { 'data-text-align': a, style: `text-align: ${a}` }
      },
    },
    pluginData: pluginDataAttribute(true),
  }
}

/**
 * Adds the core block attrs to paragraph, heading and blockquote (from
 * StarterKit). semanticContainer declares the same attrs itself.
 */
export const BlockAttrsExtension = Extension.create({
  name: 'luzBlockAttrs',

  addGlobalAttributes() {
    return [{ types: ['paragraph', 'heading', 'blockquote'], attributes: blockAttributes() }]
  },
})
