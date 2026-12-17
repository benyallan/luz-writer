import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, effectScope, h } from 'vue'
import { mount } from '@vue/test-utils'
import { setTransport, windowId, type Transport } from '../transport'
import { useLuzEvent, type EventTopic } from '../useLuzEvent'

class FakeTransport implements Transport {
  readonly subs = new Map<string, Set<(p: unknown) => void>>()
  call<T>(): Promise<T> {
    return Promise.reject(new Error('not used'))
  }
  on(topic: string, cb: (p: unknown) => void): () => void {
    const set = this.subs.get(topic) ?? new Set()
    this.subs.set(topic, set)
    set.add(cb)
    return () => set.delete(cb)
  }
  emit(topic: string, envelope: unknown): void {
    for (const cb of [...(this.subs.get(topic) ?? [])]) cb(envelope)
  }
  count(topic: string): number {
    return this.subs.get(topic)?.size ?? 0
  }
}

function mountListener(topic: EventTopic, cb: (p: unknown) => void) {
  return mount(
    defineComponent({
      setup() {
        useLuzEvent(topic, cb)
        return () => h('div')
      },
    }),
  )
}

afterEach(() => setTransport(null))

describe('useLuzEvent', () => {
  it('is the main window in tests', () => {
    expect(windowId).toBe('main')
  })

  it('delivers the payload and drops this window\'s own echo', () => {
    const t = new FakeTransport()
    setTransport(t)
    const cb = vi.fn()
    const w = mountListener('document:updated', cb)

    t.emit('document:updated', { topic: 'document:updated', originWindowId: 'main', seq: 1, payload: { nodeId: 'own' } })
    t.emit('document:updated', { topic: 'document:updated', originWindowId: 'w2', seq: 2, payload: { nodeId: 'other' } })
    t.emit('document:updated', { topic: 'document:updated', seq: 3, payload: { nodeId: 'backend' } })

    expect(cb.mock.calls).toEqual([[{ nodeId: 'other' }], [{ nodeId: 'backend' }]])
    w.unmount()
  })

  it('unsubscribes on unmount', () => {
    const t = new FakeTransport()
    setTransport(t)
    const cb = vi.fn()
    const w = mountListener('export:progress', cb)
    expect(t.count('export:progress')).toBe(1)
    w.unmount()
    expect(t.count('export:progress')).toBe(0)
    t.emit('export:progress', { topic: 'export:progress', seq: 1, payload: {} })
    expect(cb).not.toHaveBeenCalled()
  })

  it('drops stale or repeated seq, malformed envelopes and other topics', () => {
    const t = new FakeTransport()
    setTransport(t)
    const cb = vi.fn()
    const w = mountListener('project:manifest-updated', cb)
    const env = (seq: number) => ({ topic: 'project:manifest-updated', seq, payload: seq })

    t.emit('project:manifest-updated', env(5))
    t.emit('project:manifest-updated', env(5))
    t.emit('project:manifest-updated', env(4))
    t.emit('project:manifest-updated', { payload: 'no seq' })
    t.emit('project:manifest-updated', 'string')
    t.emit('project:manifest-updated', { topic: 'document:updated', seq: 9, payload: 'wrong topic' })
    t.emit('project:manifest-updated', { topic: 'project:manifest-updated', seq: 6, originWindowId: 7, payload: 'bad origin' })
    t.emit('project:manifest-updated', env(6))

    expect(cb.mock.calls).toEqual([[5], [6]])
    w.unmount()
  })

  it('works in an effect scope (Pinia setup stores) and stops with it', () => {
    const t = new FakeTransport()
    setTransport(t)
    const scope = effectScope()
    scope.run(() => useLuzEvent('export:failed', () => {}))
    expect(t.count('export:failed')).toBe(1)
    scope.stop()
    expect(t.count('export:failed')).toBe(0)
  })

  it('throws outside a component or scope instead of leaking a listener', () => {
    const t = new FakeTransport()
    setTransport(t)
    expect(() => useLuzEvent('export:started', () => {})).toThrow(/effect scope/)
    expect(t.count('export:started')).toBe(0)
  })
})
