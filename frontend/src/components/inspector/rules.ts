// Which choices and values a property may have. Go refuses to save a chapter with any other, so the
// Inspector never writes one.
import type { ast } from '../../bridge'
import { isAllowedLinkUrl } from '../../editor/schema'
import { CORE } from './storage'

/** As isSafeAnchor in Go (internal/compiler/ast/validate.go). */
const ANCHOR = /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/
const COLOR = /^#[0-9A-Fa-f]{6}$/
const SECTIONING: readonly unknown[] = ['chapter', 'section', 'subsection']
const CONTAINERS = ['blockquote', 'semanticContainer']

export const isAnchorProperty = (d: ast.PropertyDescriptor): boolean =>
  d.control === 'anchor-picker' || (d.namespace === CORE && d.key === 'anchorId')

/** Why `value` cannot be stored for `d`, in words for the author; null when it can. */
export function problemOf(d: ast.PropertyDescriptor, value: unknown): string | null {
  if (value === null || value === '') return null
  if (isAnchorProperty(d) && !ANCHOR.test(String(value))) {
    return 'Use up to 128 letters (A–Z, no accents), digits and . _ : - and start with a letter or digit.'
  }
  if (d.control === 'color' && !COLOR.test(String(value))) return 'Write a color as #RRGGBB, such as #8B0000.'
  if (d.control === 'url' && !isAllowedLinkUrl(String(value))) return 'Write an address that starts with https://, http:// or mailto:.'
  if (d.control === 'number') {
    if (typeof value !== 'number' || !Number.isFinite(value)) return 'Write a number.'
    if (Math.abs(value) > Number.MAX_SAFE_INTEGER) return 'This number is too large.'
  }
  return null
}

/** Sectioning roles are for paragraphs and headings only (D-32). */
const roleNotFor = (d: ast.PropertyDescriptor, value: unknown, nodeType: string): boolean =>
  d.namespace === CORE && d.key === 'role' && d.target === 'block' && CONTAINERS.includes(nodeType) && SECTIONING.includes(value)

/** The choices of a select on a node of type `nodeType`. */
export function optionsFor(d: ast.PropertyDescriptor, nodeType: string): ast.PropertyOption[] {
  return (d.options ?? []).filter((o) => !roleNotFor(d, o.value, nodeType))
}

/** What is wrong with a value that is already in the document; null when nothing is. */
export function storedProblem(d: ast.PropertyDescriptor, value: unknown, nodeType: string): string | null {
  if (roleNotFor(d, value, nodeType)) return 'Only a paragraph or a heading can be a chapter, section or subsection. The export fails until you choose another role.'
  return problemOf(d, value)
}
