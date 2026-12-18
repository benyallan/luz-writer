// The shared 02-ast example document (internal/compiler/ast/testdata/spec02_example.ast.json),
// the same file the Go AST tests use, for the editor schema and mark specs (LW-197).
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import type { JSONContent } from '@tiptap/core'

const PATH = resolve(import.meta.dirname, '../../../../internal/compiler/ast/testdata/spec02_example.ast.json')

/**
 * Keys left out of the editor fixture, with the reason (known gap LW-194):
 * - `futureCoreKey`: a core attr from a newer schema version. Go keeps unknown core attrs; the
 *   TipTap schema drops attrs it does not declare, so it cannot round-trip yet.
 * - `bigInt`: 9007199254740993 is beyond Number.MAX_SAFE_INTEGER; JSON.parse already rounds it,
 *   so no JS round trip can keep it exact.
 */
export const SPEC02_EXCLUDED_KEYS = ['futureCoreKey', 'bigInt'] as const

function strip(v: unknown): unknown {
  if (Array.isArray(v)) return v.map(strip)
  if (v !== null && typeof v === 'object') {
    const out: Record<string, unknown> = {}
    for (const [k, x] of Object.entries(v)) {
      if (!(SPEC02_EXCLUDED_KEYS as readonly string[]).includes(k)) out[k] = strip(x)
    }
    return out
  }
  return v
}

/** NodeDocument.doc of the spec02 example, without the excluded keys. */
export function spec02Doc(): JSONContent {
  const file = JSON.parse(readFileSync(PATH, 'utf8')) as { doc: unknown }
  return strip(file.doc) as JSONContent
}

/**
 * Asserts every value of `expected` is in `actual` at the same path (arrays: same length and
 * order). getJSON also emits the declared defaults the file omits, so equality is too strict.
 */
export function missingFrom(actual: unknown, expected: unknown, path = '$'): string[] {
  if (Array.isArray(expected)) {
    if (!Array.isArray(actual) || actual.length !== expected.length) return [`${path}: expected an array of ${expected.length}`]
    return expected.flatMap((e, i) => missingFrom(actual[i], e, `${path}[${i}]`))
  }
  if (expected !== null && typeof expected === 'object') {
    if (actual === null || typeof actual !== 'object') return [`${path}: expected an object`]
    return Object.entries(expected).flatMap(([k, e]) => missingFrom((actual as Record<string, unknown>)[k], e, `${path}.${k}`))
  }
  return Object.is(actual, expected) ? [] : [`${path}: expected ${JSON.stringify(expected)}, got ${JSON.stringify(actual)}`]
}
