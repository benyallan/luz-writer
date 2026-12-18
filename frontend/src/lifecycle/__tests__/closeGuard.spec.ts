import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { BEFORE_CLOSE_EVENT, CLOSE_GUARD_READY_EVENT, installCloseGuard } from '../closeGuard'

function harness(flush: () => Promise<void>) {
  const handlers = new Map<string, () => void>()
  const quit = vi.fn()
  const off = vi.fn()
  const order: string[] = []
  const emit = vi.fn((name: string) => order.push(`emit:${name}`))
  const uninstall = installCloseGuard({
    on: (name, cb) => {
      order.push(`on:${name}`)
      handlers.set(name, cb)
      return off
    },
    flush,
    quit,
    emit,
    timeoutMs: 1000,
  })
  return { fire: () => handlers.get(BEFORE_CLOSE_EVENT)?.(), quit, off, uninstall, emit, order }
}

beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

describe('installCloseGuard', () => {
  it('quits only after the pending saves are flushed', async () => {
    let done!: () => void
    const flush = vi.fn(() => new Promise<void>((r) => { done = r }))
    const h = harness(flush)
    h.fire()
    expect(flush).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(10)
    expect(h.quit).not.toHaveBeenCalled()
    done()
    await vi.advanceTimersByTimeAsync(0)
    expect(h.quit).toHaveBeenCalledTimes(1)
  })

  it('quits after the timeout when the flush hangs', async () => {
    const h = harness(() => new Promise<void>(() => {}))
    h.fire()
    await vi.advanceTimersByTimeAsync(999)
    expect(h.quit).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    expect(h.quit).toHaveBeenCalledTimes(1)
  })

  it('quits when the flush fails, and handles one close request at a time', async () => {
    const flush = vi.fn(() => Promise.reject(new Error('disk full')))
    const h = harness(flush)
    h.fire()
    h.fire()
    await vi.advanceTimersByTimeAsync(0)
    expect(flush).toHaveBeenCalledTimes(1)
    expect(h.quit).toHaveBeenCalledTimes(1)
  })

  it('tells Go it is ready once it listens for the close event (LW-214)', () => {
    const h = harness(() => Promise.resolve())
    expect(h.order).toEqual([`on:${BEFORE_CLOSE_EVENT}`, `emit:${CLOSE_GUARD_READY_EVENT}`])
    expect(h.emit).toHaveBeenCalledTimes(1)
  })

  it('returns the unsubscribe function', () => {
    const h = harness(() => Promise.resolve())
    h.uninstall()
    expect(h.off).toHaveBeenCalledTimes(1)
  })
})
