// Where the Inspector keeps a value (02-ast.min.md §PropertyDescriptor, STORAGE): `core` in
// attrs[key], a plugin in attrs.pluginData[namespace][key]. A default is not stored.
import type { ast } from '../../bridge'

export type Attrs = Readonly<Record<string, unknown>>
/** What the storage needs to know of a PropertyDescriptor. */
export type Property = Pick<ast.PropertyDescriptor, 'key' | 'namespace' | 'defaultValue'>

export const CORE = 'core'

/** The own entry `key` of `value`, when that is an object: a key may be "constructor". */
function own(value: unknown, key: string): unknown {
  return typeof value === 'object' && value !== null && Object.hasOwn(value, key) ? (value as Attrs)[key] : undefined
}

export function sameValue(a: unknown, b: unknown): boolean {
  return a === b || JSON.stringify(a) === JSON.stringify(b)
}

/** The value of `p` in `attrs`, or its default. */
export function getValue(attrs: Attrs, p: Property): unknown {
  const holder = p.namespace === CORE ? attrs : own(attrs.pluginData, p.namespace)
  return own(holder, p.key) ?? p.defaultValue
}

/** `holder` with `key` set, or without it when `value` is undefined. */
function withEntry(holder: unknown, key: string, value: unknown): Attrs {
  const rest = Object.entries((holder ?? {}) as Attrs).filter(([k]) => k !== key)
  return Object.fromEntries(value === undefined ? rest : [...rest, [key, value]])
}

/** A copy of `attrs` with `p` set to `value`. The default removes the key, and what is empty then. */
export function setValue(attrs: Attrs, p: Property, value: unknown): Attrs {
  const stored = sameValue(value, p.defaultValue) ? undefined : value
  if (p.namespace === CORE) return withEntry(attrs, p.key, stored)
  const orNone = (o: Attrs): Attrs | undefined => (Object.keys(o).length > 0 ? o : undefined)
  const values = orNone(withEntry(own(attrs.pluginData, p.namespace), p.key, stored))
  return withEntry(attrs, 'pluginData', orNone(withEntry(attrs.pluginData, p.namespace, values)))
}
