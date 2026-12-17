import { describe, expect, it } from 'vitest'
import { newUlid } from '../ulid'

describe('newUlid', () => {
  it('produces canonical ULIDs (26 Crockford chars, first <= 7) that sort by time', () => {
    const a = newUlid(1_700_000_000_000)
    const b = newUlid(1_700_000_000_001)
    expect(a).toMatch(/^[0-7][0-9A-HJKMNP-TV-Z]{25}$/)
    expect(a.slice(0, 10) < b.slice(0, 10)).toBe(true)
    expect(newUlid()).not.toBe(newUlid())
  })
})
