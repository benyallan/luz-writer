import { describe, expect, it } from 'vitest'
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative, sep } from 'node:path'

const SRC = join(__dirname, '..', '..')
const BRIDGE = join(SRC, 'bridge')

function sources(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const p = join(dir, name)
    if (statSync(p).isDirectory()) return sources(p)
    return /\.(ts|vue)$/.test(name) ? [p] : []
  })
}

describe('bridge boundary', () => {
  it('no file outside src/bridge imports wailsjs/ or touches window.go / window.runtime', () => {
    const offenders = sources(SRC)
      .filter((p) => !p.startsWith(BRIDGE + sep))
      .filter((p) => /wailsjs\/|window\.go\b|window\.runtime\b|window\[['"](go|runtime)['"]\]/.test(readFileSync(p, 'utf8')))
      .map((p) => relative(SRC, p))
    expect(offenders).toEqual([])
  })
})
