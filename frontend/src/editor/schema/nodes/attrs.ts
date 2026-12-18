import type { Attribute } from '@tiptap/core'

/**
 * Shared TipTap attribute specs for the closed AST schema
 * (references/02-ast.min.md §BLOCK ATTRS, §FOOTNOTE, §OTHER NODES).
 *
 * In JSON (setContent / getJSON) attribute values pass through ProseMirror
 * unchanged, so `pluginData` keeps every namespace and nested value it was
 * given, by reference. The HTML mapping below only matters for paste and
 * clipboard round trips.
 */

/** attrs.pluginData: `{ "<reverse-dns-id>": { ... } }`. */
export type PluginDataMap = Record<string, Record<string, unknown>>

/**
 * Shared, frozen default for pluginData. ProseMirror hands the same default
 * object to every node that omits the attr; freezing it makes an in-place
 * mutation fail loudly instead of leaking into other nodes.
 */
export const EMPTY_PLUGIN_DATA: Readonly<PluginDataMap> = Object.freeze({})

function parseJSONAttr(element: HTMLElement, name: string, fallback: unknown): unknown {
  const raw = element.getAttribute(name)
  if (raw === null) return fallback
  try {
    return JSON.parse(raw) as unknown
  } catch {
    return fallback
  }
}

/**
 * pluginData attribute.
 * - `withDefault: true` (every block node and footnote): absent => `{}`, as the contract states.
 * - `withDefault: false` (annotationAnchor): absent stays absent (undefined is
 *   dropped by JSON and by deep-equality), present is kept untouched.
 * pluginData is never copied to the new block on Enter: namespaces may hold ids.
 */
export function pluginDataAttribute(withDefault: boolean): Attribute {
  const fallback = withDefault ? EMPTY_PLUGIN_DATA : undefined
  return {
    default: fallback,
    keepOnSplit: false,
    parseHTML: (element) => parseJSONAttr(element, 'data-plugin-data', fallback),
    renderHTML: (attributes) => {
      const value: unknown = attributes.pluginData
      if (value === undefined || value === null) return {}
      if (typeof value === 'object' && Object.keys(value).length === 0) return {}
      return { 'data-plugin-data': JSON.stringify(value) }
    },
  }
}

/** A nullable string attribute mapped to a `data-*` HTML attribute. */
export function nullableStringAttribute(dataName: string, keepOnSplit = true): Attribute {
  return {
    default: null,
    keepOnSplit,
    parseHTML: (element) => element.getAttribute(dataName),
    renderHTML: (attributes) => {
      const value: unknown = attributes[attributeKey(dataName)]
      return typeof value === 'string' ? { [dataName]: value } : {}
    },
  }
}

/** A string attribute with a default, mapped to a `data-*` HTML attribute. */
export function stringAttribute(dataName: string, fallback: string, keepOnSplit = true): Attribute {
  return {
    default: fallback,
    keepOnSplit,
    parseHTML: (element) => element.getAttribute(dataName) ?? fallback,
    renderHTML: (attributes) => {
      const value: unknown = attributes[attributeKey(dataName)]
      return typeof value === 'string' ? { [dataName]: value } : {}
    },
  }
}

/** Parse-rule guard: match only elements that carry a non-empty `dataName`. */
export function hasDataAttribute(dataName: string): (node: HTMLElement | string) => false | null {
  return (node) => (typeof node !== 'string' && node.getAttribute(dataName) ? null : false)
}

/** A nullable number attribute mapped to a `data-*` HTML attribute. */
export function nullableNumberAttribute(dataName: string): Attribute {
  return {
    default: null,
    parseHTML: (element) => {
      const raw = element.getAttribute(dataName)
      if (raw === null || raw === '') return null
      const n = Number(raw)
      return Number.isFinite(n) ? n : null
    },
    renderHTML: (attributes) => {
      const value: unknown = attributes[attributeKey(dataName)]
      return typeof value === 'number' ? { [dataName]: String(value) } : {}
    },
  }
}

/** `data-asset-path` => `assetPath`. */
function attributeKey(dataName: string): string {
  return dataName.replace(/^data-/, '').replace(/-([a-z])/g, (_, c: string) => c.toUpperCase())
}
