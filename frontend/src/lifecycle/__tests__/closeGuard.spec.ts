import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  BEFORE_CLOSE_EVENT,
  CLOSE_GUARD_QUERY_EVENT,
  CLOSE_GUARD_READY_EVENT,
  CLOSE_HELD_EVENT,
  CLOSE_READY_EVENT,
  installCloseGuard,
  type UnsavedText,
} from '../closeGuard'

const LEFT: UnsavedText = { nodeId: 'n1', title: 'Chapter One', reason: 'disk full' }

function harness(flush: () => Promise<void>) {
  const handlers = new Map<string, () => void>()
  const off = vi.fn()
  const order: string[] = []
  const state = { left: [] as UnsavedText[] }
  const guard = installCloseGuard({
    on: (name, cb) => {
      order.push(`on:${name}`)
      handlers.set(name, cb)
      return off
    },
    emit: (name) => order.push(name),
    flush,
    unsaved: () => state.left,
    timeoutMs: 1000,
  })
  /** The answers to Go. */
  const answers = () => order.filter((n) => n === CLOSE_READY_EVENT || n === CLOSE_HELD_EVENT)
  return { fire: () => handlers.get(BEFORE_CLOSE_EVENT)?.(), query: () => handlers.get(CLOSE_GUARD_QUERY_EVENT)?.(), off, guard, order, answers, state }
}

const settle = () => vi.advanceTimersByTimeAsync(0)

beforeEach(() => vi.useFakeTimers())
afterEach(() => vi.useRealTimers())

describe('installCloseGuard', () => {
  it('lets the app quit only after the pending saves are flushed', async () => {
    let done!: () => void
    const flush = vi.fn(() => new Promise<void>((r) => { done = r }))
    const h = harness(flush)
    expect(h.guard.closing.value).toBe(false)
    h.fire()
    h.fire()
    expect(flush).toHaveBeenCalledTimes(1)
    expect(h.guard.closing.value).toBe(true)
    await vi.advanceTimersByTimeAsync(10)
    expect(h.answers()).toEqual([])
    done()
    await settle()
    expect(h.answers()).toEqual([CLOSE_READY_EVENT])
    expect(h.guard.asking.value).toEqual([])
  })

  it('a flush that hangs is given up after the timeout: the text it leaves is asked about', async () => {
    const h = harness(() => new Promise<void>(() => {}))
    h.state.left = [LEFT]
    h.fire()
    await vi.advanceTimersByTimeAsync(999)
    expect(h.answers()).toEqual([])
    await vi.advanceTimersByTimeAsync(1)
    expect(h.answers()).toEqual([CLOSE_HELD_EVENT])
    expect(h.guard.asking.value).toEqual([LEFT])
  })

  it('a flush that throws with nothing left unsaved still quits', async () => {
    const h = harness(() => Promise.reject(new Error('boom')))
    h.fire()
    await settle()
    expect(h.answers()).toEqual([CLOSE_READY_EVENT])
  })

  it('Stay keeps the app open; the next close saves and decides again (LW-278)', async () => {
    const flush = vi.fn(() => Promise.resolve())
    const h = harness(flush)
    h.state.left = [LEFT]
    h.fire()
    await settle()
    h.guard.stay()
    expect(h.guard.asking.value).toEqual([])
    expect(h.guard.closing.value).toBe(false)
    expect(h.answers()).toEqual([CLOSE_HELD_EVENT])

    h.state.left = []
    h.fire()
    await settle()
    expect(flush).toHaveBeenCalledTimes(2)
    expect(h.answers()).toEqual([CLOSE_HELD_EVENT, CLOSE_READY_EVENT])
  })

  it('Quit without saving quits (LW-278)', async () => {
    const h = harness(() => Promise.resolve())
    h.state.left = [LEFT]
    h.fire()
    await settle()
    h.guard.quitAnyway()
    expect(h.answers()).toEqual([CLOSE_HELD_EVENT, CLOSE_READY_EVENT])
    expect(h.guard.closing.value).toBe(true)
  })

  it('Stay while a second close request is saving: Go is told to wait, and it does not quit (LW-278)', async () => {
    let done: () => void = () => {}
    const h = harness(() => new Promise<void>((r) => { done = r }))
    h.state.left = [LEFT]
    h.fire()
    done()
    await settle()
    h.fire()
    expect(h.guard.asking.value).toEqual([LEFT])
    h.guard.stay()
    expect(h.answers()).toEqual([CLOSE_HELD_EVENT, CLOSE_HELD_EVENT])
    h.state.left = []
    done()
    await settle()
    expect(h.answers()).toEqual([CLOSE_HELD_EVENT, CLOSE_HELD_EVENT])
    expect(h.guard.closing.value).toBe(false)
  })

  it('tells Go it is ready once it listens for the close event (LW-214)', () => {
    const h = harness(() => Promise.resolve())
    expect(h.order).toEqual([`on:${BEFORE_CLOSE_EVENT}`, `on:${CLOSE_GUARD_QUERY_EVENT}`, CLOSE_GUARD_READY_EVENT])
  })

  it('tells Go again when it asks, as Go may have started to listen late (LW-225)', () => {
    const h = harness(() => Promise.resolve())
    h.query()
    expect(h.order.filter((n) => n === CLOSE_GUARD_READY_EVENT)).toHaveLength(2)
    expect(h.guard.closing.value).toBe(false)
  })

  it('uninstall unsubscribes', () => {
    const h = harness(() => Promise.resolve())
    h.guard.uninstall()
    expect(h.off).toHaveBeenCalledTimes(2)
  })
})
