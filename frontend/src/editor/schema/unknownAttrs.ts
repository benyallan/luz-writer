import { Extension, getSchema, type AnyExtension, type JSONContent } from '@tiptap/core'

/**
 * Core attrs this version does not know (D-47, LW-194). ProseMirror drops attr keys its schema
 * does not declare, so a document written by a newer version would lose them on the first save.
 *
 * Every node and mark type therefore declares one more attr, `luzUnknownAttrs`, which exists only
 * inside the editor: packUnknownAttrs moves the unknown keys of a stored document into it, and
 * unpackUnknownAttrs puts them back when the content leaves the editor. Attrs of the doc node are
 * not part of the editor content (setContent keeps the old doc node), so the host carries them
 * from the stored document. A text node cannot have attrs in ProseMirror; the contract gives it
 * none.
 *
 * Like pluginData, unknown attrs are not copied to the new block on Enter at the end of one: they may
 * hold ids.
 */
export const UNKNOWN_ATTRS = 'luzUnknownAttrs'

/**
 * Attrs that exist only inside the editor, by node type: the cell spans prosemirror-tables needs. The
 * contract does not have them, so a stored one is an unknown attr like any other.
 */
const EDITOR_ONLY_ATTRS: Readonly<Record<string, readonly string[]>> = {
  tableCell: ['colspan', 'rowspan'],
  tableHeader: ['colspan', 'rowspan'],
}

const DATA_NAME = 'data-unknown-attrs'

type Attrs = Record<string, unknown>

function parse(element: HTMLElement): Attrs | undefined {
  try {
    const value = JSON.parse(element.getAttribute(DATA_NAME) ?? 'null') as unknown
    return typeof value === 'object' && value !== null && !Array.isArray(value) ? (value as Attrs) : undefined
  } catch {
    return undefined
  }
}

/** Declares the catch-all attr on the given node and mark types. */
export const UnknownAttrsExtension = Extension.create<{ types: string[] }>({
  name: 'luzUnknownAttrs',

  addOptions() {
    return { types: [] }
  },

  addGlobalAttributes() {
    return [
      {
        types: this.options.types,
        attributes: {
          [UNKNOWN_ATTRS]: {
            default: undefined,
            keepOnSplit: false,
            parseHTML: parse,
            renderHTML: (attributes) => {
              const value = (attributes as Attrs)[UNKNOWN_ATTRS]
              return value === undefined || value === null ? {} : { [DATA_NAME]: JSON.stringify(value) }
            },
          },
        },
      },
    ]
  },
})

/** Attr keys each node and mark type declares, the catch-all left out. */
export type KnownAttrs = ReadonlyMap<string, ReadonlySet<string>>

export function knownAttrsOf(extensions: AnyExtension[]): KnownAttrs {
  const { nodes, marks } = getSchema(extensions)
  return new Map(
    [...Object.entries(nodes), ...Object.entries(marks)].map(([name, type]) => [
      name,
      new Set(Object.keys(type.spec.attrs ?? {}).filter((key) => key !== UNKNOWN_ATTRS && !EDITOR_ONLY_ATTRS[name]?.includes(key))),
    ]),
  )
}

type Item = { type?: string; attrs?: Attrs }

function packItem<T extends Item>(item: T, known: KnownAttrs): T {
  const keys = known.get(item.type ?? '')
  // An unknown type is left for TipTap to refuse.
  if (!item.attrs || !keys) return item
  const entries = Object.entries(item.attrs)
  const unknown = entries.filter(([key]) => !keys.has(key))
  if (unknown.length === 0) return item
  const attrs = Object.fromEntries(entries.filter(([key]) => keys.has(key)))
  return { ...item, attrs: { ...attrs, [UNKNOWN_ATTRS]: Object.fromEntries(unknown) } }
}

function unpackItem<T extends Item>(item: T): T {
  if (!item.attrs || !(UNKNOWN_ATTRS in item.attrs)) return item
  const { [UNKNOWN_ATTRS]: unknown, ...known } = item.attrs
  for (const key of EDITOR_ONLY_ATTRS[item.type ?? ''] ?? []) delete known[key]
  // A declared attr always wins: pasted HTML must not set one through the catch-all.
  const attrs = { ...(unknown as Attrs | undefined), ...known }
  const out = { ...item, attrs }
  // A mark without attrs, such as bold, is stored without an empty `attrs`.
  if (Object.keys(attrs).length === 0) delete (out as Item).attrs
  return out
}

function mapTree(node: JSONContent, change: <T extends Item>(item: T) => T): JSONContent {
  const out = change(node)
  if (!node.marks && !node.content) return out
  return {
    ...out,
    ...(node.marks ? { marks: node.marks.map((mark) => change(mark)) } : {}),
    ...(node.content ? { content: node.content.map((child) => mapTree(child, change)) } : {}),
  }
}

/** Stored document to editor content. Never mutates `doc`. */
export function packUnknownAttrs(doc: JSONContent, known: KnownAttrs): JSONContent {
  return mapTree(doc, (item) => packItem(item, known))
}

/** Editor content (getJSON) to stored document. Never mutates `doc`. */
export function unpackUnknownAttrs(doc: JSONContent): JSONContent {
  return mapTree(doc, unpackItem)
}
