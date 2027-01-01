import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport, type Transport } from '../../bridge'
import { RELOAD_WAIT_MS, SAVE_DELAY_MS, docOf, useDocumentsStore, type DocJSON } from '../documents'
import type { ProjectManifest } from '../../types/manifest'
import { REOPEN_WAIT_MS, useWorkspaceStore } from '../workspace'

function para(text: string): DocJSON {
  return { type: 'doc', content: [{ type: 'paragraph', content: [{ type: 'text', text }] }] }
}

/** A LoadNodeDocument result. */
function nodeDoc(nodeId: string, text: string, revision: number) {
  return { document: { schemaVersion: '1.0.0', nodeId, doc: para(text), annotations: [], pluginData: {} }, revision }
}

type Handler = (args: unknown[]) => unknown

class FakeTransport implements Transport {
  calls: [string, unknown[]][] = []
  handlers: Record<string, Handler> = {}
  private subs = new Map<string, Set<(p: unknown) => void>>()
  private seq = 0
  call<T>(method: string, args: unknown[]): Promise<T> {
    this.calls.push([method, args])
    const h = this.handlers[method]
    if (!h) return Promise.resolve(undefined as T)
    try {
      return Promise.resolve(h(args) as T)
    } catch (e) {
      return Promise.reject(e)
    }
  }
  on(topic: string, cb: (p: unknown) => void): () => void {
    const set = this.subs.get(topic) ?? new Set()
    this.subs.set(topic, set)
    set.add(cb)
    return () => set.delete(cb)
  }
  emit(topic: string, payload: unknown, originWindowId?: string): void {
    const env = { topic, seq: ++this.seq, payload, ...(originWindowId ? { originWindowId } : {}) }
    for (const cb of [...(this.subs.get(topic) ?? [])]) cb(env)
  }
  saves(): unknown[][] {
    return this.calls.filter(([m]) => m === 'DocumentBridge.SaveNodeDocument').map(([, a]) => a)
  }
  loads(): number {
    return this.calls.filter(([m]) => m === 'DocumentBridge.LoadNodeDocument').length
  }
}

let t: FakeTransport

async function settle(): Promise<void> {
  for (let i = 0; i < 5; i++) await Promise.resolve()
}

async function ready(store: ReturnType<typeof useDocumentsStore>, nodeId = 'n1') {
  const entry = store.acquire(nodeId)
  await vi.waitFor(() => expect(entry.status).toBe('ready'))
  return entry
}

beforeEach(() => {
  t = new FakeTransport()
  t.handlers['DocumentBridge.LoadNodeDocument'] = ([id]) => nodeDoc(String(id), `remote ${t.loads()}`, t.loads())
  t.handlers['DocumentBridge.SaveNodeDocument'] = ([, base]) => (base === -1 ? 100 : Number(base) + 1)
  setTransport(t)
  setActivePinia(createPinia())
})

afterEach(() => {
  vi.useRealTimers()
  setTransport(null)
})

describe('useDocumentsStore: load and share', () => {
  it('loads on first acquire and shares one entry between panes', async () => {
    const s = useDocumentsStore()
    const a = s.acquire('n1')
    const b = s.acquire('n1')
    expect(a).toBe(b)
    expect(a.status).toBe('loading')
    await vi.waitFor(() => expect(a.status).toBe('ready'))
    expect(t.loads()).toBe(1)
    expect(docOf(a.document!)).toEqual(para('remote 1'))
  })

  it('marks a failed load as error and surfaces the code', async () => {
    t.handlers['DocumentBridge.LoadNodeDocument'] = () => {
      throw { code: 'ERR_VALIDATION_FAILED', message: 'unknown node' }
    }
    const s = useDocumentsStore()
    const e = s.acquire('gone')
    await vi.waitFor(() => expect(e.status).toBe('error'))
    expect(e.error?.code).toBe('ERR_VALIDATION_FAILED')
    expect(useWorkspaceStore().lastError?.code).toBe('ERR_VALIDATION_FAILED')
  })
})

describe('useDocumentsStore: debounced save', () => {
  it('saves once per 400 ms burst with (doc, baseRevision, windowId)', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    vi.useFakeTimers()
    s.update('n1', para('a'), 'pane-1')
    vi.advanceTimersByTime(SAVE_DELAY_MS - 1)
    s.update('n1', para('ab'), 'pane-1')
    vi.advanceTimersByTime(SAVE_DELAY_MS - 1)
    s.update('n1', para('abc'), 'pane-1')
    expect(t.saves()).toEqual([])
    expect(e.dirty).toBe(true)
    vi.advanceTimersByTime(SAVE_DELAY_MS)
    await settle()
    expect(t.saves()).toHaveLength(1)
    const [doc, base, origin] = t.saves()[0]!
    expect(base).toBe(1)
    expect(origin).toBe('main')
    expect((doc as { doc: DocJSON; nodeId: string }).doc).toEqual(para('abc'))
    expect((doc as { nodeId: string }).nodeId).toBe('n1')
    expect(e.dirty).toBe(false)

    s.update('n1', para('second burst'), 'pane-1')
    vi.advanceTimersByTime(SAVE_DELAY_MS)
    await settle()
    expect(t.saves()).toHaveLength(2)
    // The second save starts from the revision the first one returned.
    expect(t.saves()[1]![1]).toBe(2)
  })

  it('saves pending edits when the last pane releases (tab close) and drops the entry', async () => {
    const s = useDocumentsStore()
    await ready(s)
    s.acquire('n1')
    vi.useFakeTimers()
    s.update('n1', para('typed'), 'pane-1')
    await s.release('n1')
    expect(t.saves()).toHaveLength(0) // another pane still uses it
    await s.release('n1')
    expect(t.saves()).toHaveLength(1)
    expect(s.get('n1')).toBeUndefined()
    vi.advanceTimersByTime(SAVE_DELAY_MS * 2)
    await settle()
    expect(t.saves()).toHaveLength(1)
  })

  it('never overlaps saves; edits during a save are saved right after it', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    let release: () => void = () => {}
    t.handlers['DocumentBridge.SaveNodeDocument'] = () => new Promise<void>((r) => (release = r))
    s.update('n1', para('one'), 'p')
    const first = s.flush('n1')
    await settle()
    expect(e.saving).toBe(true)
    s.update('n1', para('two'), 'p')
    const second = s.flush('n1')
    await settle()
    expect(t.saves()).toHaveLength(1)
    release()
    await settle()
    expect(t.saves()).toHaveLength(2)
    release()
    await first
    await second
    expect(t.saves()).toHaveLength(2)
    expect((t.saves()[1]![0] as { doc: DocJSON }).doc).toEqual(para('two'))
    expect(e.dirty).toBe(false)
  })

  it('keeps the entry dirty and surfaces the error when a save fails', async () => {
    t.handlers['DocumentBridge.SaveNodeDocument'] = () => {
      throw { code: 'ERR_VALIDATION_FAILED', message: 'bad block' }
    }
    const s = useDocumentsStore()
    const e = await ready(s)
    s.update('n1', para('x'), 'p')
    await s.flush('n1')
    expect(e.dirty).toBe(true)
    expect(e.error?.code).toBe('ERR_VALIDATION_FAILED')
    expect(useWorkspaceStore().lastError?.code).toBe('ERR_VALIDATION_FAILED')
  })
})

describe('useDocumentsStore: document:updated', () => {
  it('ignores this window\'s own echo', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'main', revision: 2 }, 'main')
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'main', revision: 3 })
    await settle()
    expect(t.loads()).toBe(1)
    expect(e.conflict).toBe(false)
  })

  it('replaces a clean document with the remote one', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    const rev = e.rev
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await vi.waitFor(() => expect(t.loads()).toBe(2))
    await vi.waitFor(() => expect(docOf(e.document!)).toEqual(para('remote 2')))
    expect(e.rev).toBeGreaterThan(rev)
    expect(e.source).toBe('')
  })

  it('ignores updates for nodes nobody has open', async () => {
    useDocumentsStore()
    t.emit('document:updated', { nodeId: 'other', originWindowId: 'w2', revision: 1 }, 'w2')
    await settle()
    expect(t.loads()).toBe(0)
  })

  it('marks a dirty document as in conflict, stops autosave, and resolves either way', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    vi.useFakeTimers()
    s.update('n1', para('mine'), 'p')
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    expect(e.conflict).toBe(true)
    s.update('n1', para('mine 2'), 'p')
    vi.advanceTimersByTime(SAVE_DELAY_MS * 3)
    await settle()
    expect(t.saves()).toEqual([])
    expect(t.loads()).toBe(1)

    await s.keepMine('n1')
    expect(e.conflict).toBe(false)
    expect(t.saves()).toHaveLength(1)
    expect((t.saves()[0]![0] as { doc: DocJSON }).doc).toEqual(para('mine 2'))

    s.update('n1', para('mine 3'), 'p')
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 101 }, 'w2')
    expect(e.conflict).toBe(true)
    vi.useRealTimers()
    await s.loadTheirs('n1')
    expect(e.conflict).toBe(false)
    expect(e.dirty).toBe(false)
    expect(docOf(e.document!)).toEqual(para('remote 2'))
  })
})

describe('useDocumentsStore: revision conflicts (LW-195)', () => {
  const conflict = (currentRevision: number) => () => {
    throw { code: 'ERR_REVISION_CONFLICT', message: 'changed', details: { currentRevision } }
  }

  it('a refused save raises the conflict, and Keep mine overwrites', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    const save = t.handlers['DocumentBridge.SaveNodeDocument']!
    t.handlers['DocumentBridge.SaveNodeDocument'] = conflict(5)
    s.update('n1', para('mine'), 'p')
    await s.flush('n1')
    expect(e.conflict).toBe(true)
    expect(e.dirty).toBe(true)
    // The notice asks; it is not shown as an error too.
    expect(e.error).toBeNull()
    expect(useWorkspaceStore().lastError).toBeNull()

    t.handlers['DocumentBridge.SaveNodeDocument'] = save
    const keeping = s.keepMine('n1')
    // The event of the write that caused the conflict arrives late: nothing new to ask.
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 5 }, 'w2')
    await keeping
    expect(t.saves().map((a) => a[1])).toEqual([1, 5])
    expect(e.conflict).toBe(false)
    expect(e.dirty).toBe(false)

    // Later saves start from the revision the overwrite returned.
    s.update('n1', para('mine 2'), 'p')
    await s.flush('n1')
    expect(t.saves()[2]![1]).toBe(6)
  })

  it('Load theirs takes the other version and its revision', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    const save = t.handlers['DocumentBridge.SaveNodeDocument']!
    t.handlers['DocumentBridge.SaveNodeDocument'] = conflict(2)
    s.update('n1', para('mine'), 'p')
    await s.flush('n1')
    await s.loadTheirs('n1')
    expect(e.conflict).toBe(false)
    // The second load was the look at what is in the file (LW-343).
    expect(docOf(e.document!)).toEqual(para('remote 3'))
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 3 }, 'w2')
    await settle()
    expect(t.loads()).toBe(3)

    t.handlers['DocumentBridge.SaveNodeDocument'] = save
    s.update('n1', para('on top'), 'p')
    await s.flush('n1')
    expect(t.saves()[1]![1]).toBe(3)
  })

  it('a save refused while the last pane closes keeps the edits and tells the author', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    t.handlers['DocumentBridge.SaveNodeDocument'] = conflict(2)
    s.update('n1', para('mine'), 'p')
    await s.release('n1')
    expect(s.get('n1')).toBe(e)
    expect(e.conflict).toBe(true)
    expect(useWorkspaceStore().lastError?.code).toBe('ERR_REVISION_CONFLICT')
  })
})

describe('useDocumentsStore: conflict edges (LW-203)', () => {
  it('a conflict raised during our save keeps the entry dirty, so Keep mine saves again', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    let release: () => void = () => {}
    t.handlers['DocumentBridge.SaveNodeDocument'] = () => new Promise<void>((r) => (release = r))
    s.update('n1', para('mine'), 'p')
    const saving = s.flush('n1')
    await settle()
    expect(e.saving).toBe(true)
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    expect(e.conflict).toBe(true)
    release()
    await saving
    expect(e.dirty).toBe(true)

    t.handlers['DocumentBridge.SaveNodeDocument'] = () => undefined
    await s.keepMine('n1')
    expect(t.saves()).toHaveLength(2)
    expect((t.saves()[1]![0] as { doc: DocJSON }).doc).toEqual(para('mine'))
    expect(e.dirty).toBe(false)
  })

  it('edits typed while a remote reload runs raise a conflict instead of being replaced', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    let resolveLoad: (d: unknown) => void = () => {}
    t.handlers['DocumentBridge.LoadNodeDocument'] = () => new Promise((r) => (resolveLoad = r))
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await settle()
    expect(t.loads()).toBe(2)
    s.update('n1', para('typed during reload'), 'p')
    resolveLoad(nodeDoc('n1', 'remote 2', 2))
    await settle()
    expect(e.conflict).toBe(true)
    expect(e.dirty).toBe(true)
    expect(docOf(e.document!)).toEqual(para('typed during reload'))
  })

  it('closing the last pane while a remote reload runs waits for it, then keeps the edits as a conflict (LW-217)', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    let resolveLoad: (d: unknown) => void = () => {}
    t.handlers['DocumentBridge.LoadNodeDocument'] = () => new Promise((r) => (resolveLoad = r))
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await settle()
    s.update('n1', para('typed during reload'), 'p')
    const released = s.release('n1')
    await settle()
    expect(t.saves()).toEqual([])
    resolveLoad(nodeDoc('n1', 'remote 2', 2))
    await released
    await settle()
    expect(t.saves()).toEqual([])
    expect(e.conflict).toBe(true)
    expect(s.get('n1')).toBe(e)
    expect(docOf(e.document!)).toEqual(para('typed during reload'))
  })

  it('closing the last pane while a remote reload runs with no edits drops the entry after it (LW-217)', async () => {
    const s = useDocumentsStore()
    await ready(s)
    let resolveLoad: (d: unknown) => void = () => {}
    t.handlers['DocumentBridge.LoadNodeDocument'] = () => new Promise((r) => (resolveLoad = r))
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await settle()
    const released = s.release('n1')
    await settle()
    expect(s.get('n1')).toBeDefined()
    resolveLoad(nodeDoc('n1', 'remote 2', 2))
    await released
    expect(s.get('n1')).toBeUndefined()
    expect(t.saves()).toEqual([])
  })

  it('closing the last pane of an entry in conflict keeps its edits; reopening shows the conflict', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    s.update('n1', para('mine'), 'p')
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    expect(e.conflict).toBe(true)
    await s.release('n1')
    expect(s.get('n1')).toBe(e)
    expect(t.saves()).toEqual([])

    const again = s.acquire('n1')
    expect(again).toBe(e)
    expect(again.conflict).toBe(true)
    expect(docOf(again.document!)).toEqual(para('mine'))
    expect(t.loads()).toBe(1)

    await s.keepMine('n1')
    expect(t.saves()).toHaveLength(1)
    await s.release('n1')
    expect(s.get('n1')).toBeUndefined()
  })
})

describe('useDocumentsStore: reloads and project switch (LW-213)', () => {
  it('an edit during a slow reload is not saved before the conflict is raised', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    vi.useFakeTimers()
    let resolveLoad: (d: unknown) => void = () => {}
    t.handlers['DocumentBridge.LoadNodeDocument'] = () => new Promise((r) => (resolveLoad = r))
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await settle()
    s.update('n1', para('typed during reload'), 'p')
    vi.advanceTimersByTime(SAVE_DELAY_MS * 3)
    await settle()
    expect(t.saves()).toEqual([])
    resolveLoad(nodeDoc('n1', 'remote 2', 2))
    await settle()
    expect(e.conflict).toBe(true)
    expect(t.saves()).toEqual([])
  })

  it('a failed reload saves the edits it held back', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    vi.useFakeTimers()
    let rejectLoad: (err: unknown) => void = () => {}
    t.handlers['DocumentBridge.LoadNodeDocument'] = () => new Promise((_, r) => (rejectLoad = r))
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await settle()
    s.update('n1', para('mine'), 'p')
    rejectLoad({ code: 'ERR_INTERNAL', message: 'disk' })
    await settle()
    expect(e.conflict).toBe(false)
    vi.advanceTimersByTime(SAVE_DELAY_MS)
    await settle()
    expect(t.saves()).toHaveLength(1)
  })

  it('switching project saves pending edits first and drops every entry', async () => {
    const ws = useWorkspaceStore()
    ws.manifest = { projectId: 'p1', tree: [] } as unknown as ProjectManifest
    t.handlers['ProjectBridge.CloseProject'] = () => {
      // Pending edits reached Go while the old project was still open.
      expect(t.saves()).toHaveLength(1)
    }
    const s = useDocumentsStore()
    const e = await ready(s)
    s.update('n1', para('pending'), 'p')
    await ws.closeProject()
    expect(ws.lastError).toBeNull()
    expect(t.calls.map(([m]) => m)).toContain('ProjectBridge.CloseProject')
    expect(s.entries.size).toBe(0)
    // A pane released after the switch saves nothing.
    s.update('n1', para('late'), 'p')
    await s.release('n1')
    expect(t.saves()).toHaveLength(1)
    expect(e.dirty).toBe(false)
  })

  it('a kept conflict with local edits refuses the switch, naming the node', async () => {
    const ws = useWorkspaceStore()
    ws.manifest = { projectId: 'p1', tree: [{ id: 'n1', title: 'Chapter One', children: [] }] } as unknown as ProjectManifest
    const s = useDocumentsStore()
    await ready(s)
    s.update('n1', para('mine'), 'p')
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await s.release('n1')
    await ws.closeProject()
    expect(t.calls.map(([m]) => m)).not.toContain('ProjectBridge.CloseProject')
    expect(ws.manifest?.projectId).toBe('p1')
    expect(ws.lastError?.message).toContain('“Chapter One”')
    expect(s.get('n1')?.dirty).toBe(true)
  })

  it('flushAll waits for a running remote reload: held-back edits become a conflict, not a save (LW-227)', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    let resolveLoad: (d: unknown) => void = () => {}
    t.handlers['DocumentBridge.LoadNodeDocument'] = () => new Promise((r) => (resolveLoad = r))
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await settle()
    s.update('n1', para('typed during reload'), 'p')
    const flushed = s.flushAll()
    await settle()
    expect(t.saves()).toEqual([])
    resolveLoad(nodeDoc('n1', 'remote 2', 2))
    await flushed
    expect(t.saves()).toEqual([])
    expect(e.conflict).toBe(true)
    expect(docOf(e.document!)).toEqual(para('typed during reload'))
  })

  it('flushAll saves once a reload that failed has decided nothing (LW-227)', async () => {
    const s = useDocumentsStore()
    await ready(s)
    let rejectLoad: (e: unknown) => void = () => {}
    t.handlers['DocumentBridge.LoadNodeDocument'] = () => new Promise((_, r) => (rejectLoad = r))
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    await settle()
    s.update('n1', para('mine'), 'p')
    const flushed = s.flushAll()
    await settle()
    expect(t.saves()).toEqual([])
    rejectLoad({ code: 'ERR_INTERNAL', message: 'read failed' })
    await flushed
    expect(t.saves()).toHaveLength(1)
  })

  it('a reload that never ends: release keeps the entry, flushAll saves nothing and the switch is refused (LW-227)', async () => {
    const ws = useWorkspaceStore()
    ws.manifest = { projectId: 'p1', tree: [{ id: 'n1', title: 'Chapter One', children: [] }] } as unknown as ProjectManifest
    const s = useDocumentsStore()
    const e = await ready(s)
    vi.useFakeTimers()
    try {
      t.handlers['DocumentBridge.LoadNodeDocument'] = () => new Promise(() => {})
      t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
      await vi.advanceTimersByTimeAsync(0)
      s.update('n1', para('mine'), 'p')
      const released = s.release('n1')
      await vi.advanceTimersByTimeAsync(RELOAD_WAIT_MS)
      await released
      expect(s.get('n1')).toBe(e)
      const closing = ws.closeProject()
      await vi.advanceTimersByTimeAsync(RELOAD_WAIT_MS)
      await closing
      expect(t.saves()).toEqual([])
      expect(t.calls.map(([m]) => m)).not.toContain('ProjectBridge.CloseProject')
      expect(ws.lastError?.message).toBe('“Chapter One” is still loading: try again in a moment.')
      expect(e.dirty).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  describe('a reload that ends after release gave up waiting (LW-228)', () => {
    let endLoad: { resolve: (d: unknown) => void; reject: (e: unknown) => void }

    async function releasedDuringReload(edit?: string) {
      const s = useDocumentsStore()
      await ready(s)
      vi.useFakeTimers()
      t.handlers['DocumentBridge.LoadNodeDocument'] = () => new Promise((resolve, reject) => (endLoad = { resolve, reject }))
      t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
      await vi.advanceTimersByTimeAsync(0)
      if (edit) s.update('n1', para(edit), 'p')
      const released = s.release('n1')
      await vi.advanceTimersByTimeAsync(RELOAD_WAIT_MS)
      await released
      expect(s.get('n1')).toBeDefined()
      return s
    }

    it('drops an entry without edits', async () => {
      const s = await releasedDuringReload()
      endLoad.resolve(nodeDoc('n1', 'remote 2', 2))
      await vi.advanceTimersByTimeAsync(0)
      expect(s.get('n1')).toBeUndefined()
      expect(t.saves()).toEqual([])
    })

    it('keeps an entry whose edits became a conflict', async () => {
      const s = await releasedDuringReload('mine')
      endLoad.resolve(nodeDoc('n1', 'remote 2', 2))
      await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS)
      expect(s.get('n1')?.conflict).toBe(true)
      expect(docOf(s.get('n1')!.document!)).toEqual(para('mine'))
      expect(t.saves()).toEqual([])
    })

    it('saves the edits and drops the entry when the reload fails', async () => {
      const s = await releasedDuringReload('mine')
      endLoad.reject({ code: 'ERR_INTERNAL', message: 'read failed' })
      await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS)
      expect(t.saves()).toHaveLength(1)
      expect(s.get('n1')).toBeUndefined()
    })

    it('keeps an entry that a pane uses again', async () => {
      const s = await releasedDuringReload()
      const e = s.acquire('n1')
      endLoad.resolve(nodeDoc('n1', 'remote 2', 2))
      await vi.advanceTimersByTimeAsync(0)
      expect(s.get('n1')).toBe(e)
      expect(docOf(e.document!)).toEqual(para('remote 2'))
    })

    it('leaves alone a new entry of the same node', async () => {
      const ws = useWorkspaceStore()
      ws.manifest = { projectId: 'p1', tree: [] } as unknown as ProjectManifest
      const s = await releasedDuringReload()
      const { resolve } = endLoad
      const closed = ws.closeProject()
      await vi.advanceTimersByTimeAsync(RELOAD_WAIT_MS)
      await closed
      expect(s.get('n1')).toBeUndefined()
      const e = s.acquire('n1')
      resolve(nodeDoc('n1', 'remote 2', 2))
      await vi.advanceTimersByTimeAsync(0)
      expect(s.get('n1')).toBe(e)
      expect(e.status).toBe('loading')
    })
  })

  it('a save that fails because the node was deleted meanwhile reports nothing (LW-228)', async () => {
    const ws = useWorkspaceStore()
    ws.manifest = { projectId: 'p1', tree: [{ id: 'n1', children: [] }] } as unknown as ProjectManifest
    const s = useDocumentsStore()
    await ready(s)
    let rejectSave: (e: unknown) => void = () => {}
    t.handlers['DocumentBridge.SaveNodeDocument'] = () => new Promise((_, reject) => (rejectSave = reject))
    s.update('n1', para('mine'), 'p')
    const saved = s.flush('n1')
    await settle()
    t.emit('project:manifest-updated', { schemaVersion: '1.0.0', projectId: 'p1', title: 'Book', tree: [], compositions: [], exportProfiles: [] })
    expect(s.get('n1')).toBeUndefined()
    rejectSave({ code: 'ERR_VALIDATION_FAILED', message: 'unknown node' })
    await saved
    expect(ws.lastError).toBeNull()
  })

  it('a deleted node drops its entry without saving; other entries are kept (LW-188)', async () => {
    const ws = useWorkspaceStore()
    ws.manifest = { projectId: 'p1', tree: [{ id: 'n1', children: [] }, { id: 'n2', children: [] }] } as unknown as ProjectManifest
    const s = useDocumentsStore()
    await ready(s, 'n1')
    const other = await ready(s, 'n2')
    vi.useFakeTimers()
    s.update('n1', para('pending'), 'p')
    t.emit('project:manifest-updated', { schemaVersion: '1.0.0', projectId: 'p1', title: 'Book', tree: [{ id: 'n2', children: [] }], compositions: [], exportProfiles: [] })
    expect(s.get('n1')).toBeUndefined()
    expect(s.get('n2')).toBe(other)
    await s.release('n1')
    vi.advanceTimersByTime(SAVE_DELAY_MS * 2)
    await settle()
    expect(t.saves()).toEqual([])
  })

  it('a project change from an event drops entries without saving', async () => {
    const ws = useWorkspaceStore()
    ws.manifest = { projectId: 'p1', tree: [] } as unknown as ProjectManifest
    const s = useDocumentsStore()
    await ready(s)
    vi.useFakeTimers()
    s.update('n1', para('pending'), 'p')
    t.emit('project:manifest-updated', { schemaVersion: '1.0.0', projectId: 'p2', title: 'Other', tree: [], compositions: [], exportProfiles: [] })
    expect(s.entries.size).toBe(0)
    vi.advanceTimersByTime(SAVE_DELAY_MS * 2)
    await settle()
    expect(t.saves()).toEqual([])
  })
})

describe('useDocumentsStore: more than one window (LW-256)', () => {
  const LOAD = 'DocumentBridge.LoadNodeDocument'
  const SAVE = 'DocumentBridge.SaveNodeDocument'
  const fromOther = (revision: number) =>
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision }, 'w2')
  /** Makes `method` wait; the returned list resolves each call in turn. */
  function hold(method: string): ((v: unknown) => void)[] {
    const calls: ((v: unknown) => void)[] = []
    t.handlers[method] = () => new Promise((r) => calls.push(r))
    return calls
  }

  it('asks again after a failed Keep mine when the other window saved since', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    s.update('n1', para('mine'), 'p')
    fromOther(7)
    expect(e.conflict).toBe(true)
    t.handlers[SAVE] = () => {
      throw { code: 'ERR_INTERNAL', message: 'disk full' }
    }
    await s.keepMine('n1')
    expect(e.dirty).toBe(true)
    expect(e.error?.code).toBe('ERR_INTERNAL')

    t.handlers[SAVE] = () => 8
    s.update('n1', para('mine 2'), 'p')
    await s.flush('n1')
    // Still checked against the version the author chose to replace.
    expect(t.saves().map((a) => a[1])).toEqual([7, 7])
    expect(e.dirty).toBe(false)
  })

  it('Keep mine during a save waits for it, then writes the local text over the other one', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    const saves = hold(SAVE)
    s.update('n1', para('mine'), 'p')
    const saving = s.flush('n1')
    await settle()
    fromOther(3)
    const keeping = Promise.all([s.keepMine('n1'), s.keepMine('n1')]) // a double click
    await settle()
    expect(t.saves()).toHaveLength(1)
    saves[0]!(2)
    await vi.waitFor(() => expect(saves).toHaveLength(2))
    expect(e.dirty).toBe(true)
    saves[1]!(4)
    await Promise.all([saving, keeping])
    expect(t.saves().map((a) => a[1])).toEqual([1, 3])
    expect(e.dirty).toBe(false)
    expect(e.conflict).toBe(false)

    // The second click changed nothing: later saves start from this one.
    t.handlers[SAVE] = () => 5
    s.update('n1', para('mine 2'), 'p')
    await s.flush('n1')
    expect(t.saves()[2]![1]).toBe(4)
  })

  it.each([
    ['keepMine', 'loadTheirs'],
    ['loadTheirs', 'keepMine'],
  ] as const)('%s and then %s during a save: the last choice wins, in the editor and on disk (LW-268)', async (first, last) => {
    const s = useDocumentsStore()
    const e = await ready(s)
    // The disk: a write lands when its save ends.
    let disk = { doc: para('theirs'), revision: 3 }
    t.handlers[LOAD] = () => ({ document: { ...nodeDoc('n1', '', 0).document, doc: disk.doc }, revision: disk.revision })
    const ends: (() => void)[] = []
    t.handlers[SAVE] = ([doc, base]) =>
      new Promise((resolve, reject) =>
        ends.push(() => {
          if (base !== -1 && base !== disk.revision) return reject({ code: 'ERR_REVISION_CONFLICT', message: '', details: { currentRevision: disk.revision } })
          disk = { doc: (doc as { doc: DocJSON }).doc, revision: disk.revision + 1 }
          resolve(disk.revision)
        }),
      )
    s.update('n1', para('mine'), 'p')
    const saving = s.flush('n1')
    await settle()
    fromOther(3)
    const choices = [s[first]('n1'), s[last]('n1')]
    for (let k = 0; k < 4; k++) {
      ends.shift()?.()
      await settle()
    }
    await Promise.all([saving, ...choices])
    const winner = para(last === 'keepMine' ? 'mine' : 'theirs')
    expect(docOf(e.document!)).toEqual(winner)
    expect(disk.doc).toEqual(winner)
    expect(e.dirty).toBe(false)
    expect(e.conflict).toBe(false)
  })

  it('text typed after Load theirs, while a save ends, is kept as a conflict (LW-271)', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    const saves = hold(SAVE)
    s.update('n1', para('mine'), 'p')
    const saving = s.flush('n1')
    await settle()
    fromOther(3)
    t.handlers[LOAD] = () => nodeDoc('n1', 'theirs', 3)
    const loading = s.loadTheirs('n1')
    s.update('n1', para('mine, and more'), 'p')
    saves[0]!(2)
    await Promise.all([saving, loading])
    expect(docOf(e.document!)).toEqual(para('mine, and more'))
    expect(e.conflict).toBe(true)
    expect(e.dirty).toBe(true)
    expect(t.saves()).toHaveLength(1)

    // Asked again, the author can still take the other version.
    await s.loadTheirs('n1')
    expect(docOf(e.document!)).toEqual(para('theirs'))
    expect(e.conflict).toBe(false)
    expect(e.dirty).toBe(false)
  })

  it.each([
    ['was not announced yet', false],
    ['is announced while a save ends', true],
  ])('Keep mine asks again when a write after the click %s (LW-272)', async (_name, announced) => {
    const s = useDocumentsStore()
    const e = await ready(s)
    let disk = 3
    const ends: (() => void)[] = []
    t.handlers[SAVE] = ([, base]) =>
      new Promise((resolve, reject) =>
        ends.push(() => {
          if (base !== disk) return reject({ code: 'ERR_REVISION_CONFLICT', message: '', details: { currentRevision: disk } })
          resolve(++disk)
        }),
      )
    s.update('n1', para('mine'), 'p')
    const saving = announced ? s.flush('n1') : Promise.resolve()
    await settle()
    fromOther(3)
    expect(e.conflictAgain).toBe(false)
    const keeping = s.keepMine('n1')
    disk = 4
    if (announced) fromOther(4)
    for (let k = 0; k < 3; k++) {
      ends.shift()?.()
      await settle()
    }
    await Promise.all([saving, keeping])
    expect(disk).toBe(4)
    expect(e.conflict).toBe(true)
    expect(e.conflictAgain).toBe(true)
    expect(e.dirty).toBe(true)
    expect(docOf(e.document!)).toEqual(para('mine'))
    expect(useWorkspaceStore().lastError).toBeNull()

    // Now the author knows of revision 4 and may replace it.
    const again = s.keepMine('n1')
    await settle()
    ends.shift()!()
    await again
    expect(t.saves().at(-1)![1]).toBe(4)
    expect(disk).toBe(5)
    expect(e.conflict).toBe(false)
    expect(e.conflictAgain).toBe(false)
    expect(e.dirty).toBe(false)
  })

  it.each(['closing the tab', 'closing the project'] as const)('Keep mine refused while %s keeps the text (LW-272)', async (what) => {
    const ws = useWorkspaceStore()
    ws.manifest = { projectId: 'p1', tree: [] } as unknown as ProjectManifest
    const s = useDocumentsStore()
    await ready(s)
    const ends: ((v: unknown) => void)[] = []
    const refuse: ((e: unknown) => void)[] = []
    t.handlers[SAVE] = () => new Promise((resolve, reject) => (ends.push(resolve), refuse.push(reject)))
    s.update('n1', para('mine'), 'p')
    const saving = s.flush('n1')
    await settle()
    let leaving: Promise<unknown>
    if (what === 'closing the tab') {
      fromOther(3)
      void s.keepMine('n1')
      leaving = s.release('n1')
    } else {
      leaving = ws.closeProject()
      await settle()
      fromOther(3)
      void s.keepMine('n1')
    }
    ends[0]!(2)
    await saving
    await vi.waitFor(() => expect(refuse).toHaveLength(2))
    refuse[1]!({ code: 'ERR_REVISION_CONFLICT', message: '', details: { currentRevision: 4 } })
    await leaving
    expect(t.calls.map(([m]) => m)).not.toContain('ProjectBridge.CloseProject')

    // Opened again, the conflict and the text are still there.
    const e = s.acquire('n1')
    expect(docOf(e.document!)).toEqual(para('mine'))
    expect(e.conflict).toBe(true)
    expect(e.dirty).toBe(true)
  })

  it('closing the tab after Keep mine drops the entry once the text is saved (LW-272)', async () => {
    const s = useDocumentsStore()
    await ready(s)
    const saves = hold(SAVE)
    s.update('n1', para('mine'), 'p')
    const saving = s.flush('n1')
    await settle()
    fromOther(3)
    const keeping = s.keepMine('n1')
    const closing = s.release('n1')
    saves[0]!(2)
    await vi.waitFor(() => expect(saves).toHaveLength(2))
    saves[1]!(4)
    await Promise.all([saving, keeping, closing])
    expect(t.saves().map((a) => a[1])).toEqual([1, 3])
    expect(s.entries.size).toBe(0)
  })

  it('Load theirs after a second conflict clears it', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    s.update('n1', para('mine'), 'p')
    fromOther(3)
    t.handlers[SAVE] = () => {
      throw { code: 'ERR_REVISION_CONFLICT', message: '', details: { currentRevision: 4 } }
    }
    await s.keepMine('n1')
    expect(e.conflictAgain).toBe(true)
    await s.loadTheirs('n1')
    expect(e.conflict).toBe(false)
    expect(e.conflictAgain).toBe(false)
  })

  it('Keep mine calls off a Load theirs that is still running', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    s.update('n1', para('mine'), 'p')
    fromOther(3)
    const loads = hold(LOAD)
    const loading = s.loadTheirs('n1')
    await settle()
    await s.keepMine('n1')
    loads[0]!(nodeDoc('n1', 'theirs', 3))
    await loading
    expect(docOf(e.document!)).toEqual(para('mine'))
    expect(t.saves().map((a) => a[1])).toEqual([3])
    expect(e.dirty).toBe(false)
  })

  it('loads again when the node was saved elsewhere during the first load', async () => {
    const loads = hold(LOAD)
    const s = useDocumentsStore()
    const e = s.acquire('n1')
    await settle()
    fromOther(2)
    loads[0]!(nodeDoc('n1', 'old', 1))
    await vi.waitFor(() => expect(loads).toHaveLength(2))
    expect(e.status).toBe('loading')
    loads[1]!(nodeDoc('n1', 'new', 2))
    await vi.waitFor(() => expect(e.status).toBe('ready'))
    expect(docOf(e.document!)).toEqual(para('new'))
    await settle()
    expect(loads).toHaveLength(2)
  })

  it('a first load that already holds the announced save is not repeated', async () => {
    const loads = hold(LOAD)
    const s = useDocumentsStore()
    const e = s.acquire('n1')
    await settle()
    fromOther(2)
    loads[0]!(nodeDoc('n1', 'new', 2))
    await vi.waitFor(() => expect(e.status).toBe('ready'))
    expect(loads).toHaveLength(1)
  })

  it('repeats a load once per announced save, whatever revision comes back', async () => {
    const loads = hold(LOAD)
    const s = useDocumentsStore()
    const e = s.acquire('n1')
    await settle()
    fromOther(9)
    loads[0]!(nodeDoc('n1', 'old', 1))
    await vi.waitFor(() => expect(loads).toHaveLength(2))
    loads[1]!(nodeDoc('n1', 'new', 2))
    await vi.waitFor(() => expect(e.status).toBe('ready'))
    expect(loads).toHaveLength(2)
  })

  it('loads again when the node was saved elsewhere during Load theirs', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    s.update('n1', para('mine'), 'p')
    fromOther(3)
    const loads = hold(LOAD)
    const loading = s.loadTheirs('n1')
    await settle()
    fromOther(4)
    loads[0]!(nodeDoc('n1', 'theirs', 3))
    await vi.waitFor(() => expect(loads).toHaveLength(2))
    loads[1]!(nodeDoc('n1', 'theirs again', 4))
    await loading
    expect(docOf(e.document!)).toEqual(para('theirs again'))
    expect(e.conflict).toBe(false)
    expect(e.dirty).toBe(false)
  })
})

describe('useDocumentsStore: a save that fails (LW-277)', () => {
  const SAVE = 'DocumentBridge.SaveNodeDocument'
  const full = () => {
    throw { code: 'ERR_INTERNAL', message: 'disk full' }
  }
  const closed = () => t.calls.some(([m]) => m === 'ProjectBridge.CloseProject')

  it('refuses to close the project, naming the node and the reason, until the text is saved', async () => {
    const ws = useWorkspaceStore()
    ws.manifest = { projectId: 'p1', tree: [{ id: 'n1', title: 'Chapter One', children: [] }] } as unknown as ProjectManifest
    const s = useDocumentsStore()
    const e = await ready(s)
    const save = t.handlers[SAVE]!
    t.handlers[SAVE] = full
    s.update('n1', para('mine'), 'p')
    await ws.closeProject()
    expect(closed()).toBe(false)
    expect(ws.manifest?.projectId).toBe('p1')
    expect(ws.lastError?.message).toContain('“Chapter One” (disk full)')
    expect(docOf(e.document!)).toEqual(para('mine'))

    t.handlers[SAVE] = save
    await ws.closeProject()
    expect(closed()).toBe(true)
    expect((t.saves().at(-1)![0] as { doc: DocJSON }).doc).toEqual(para('mine'))
  })

  it('closing the last tab keeps the text; opening the node again shows it and saves it', async () => {
    const s = useDocumentsStore()
    await ready(s)
    const save = t.handlers[SAVE]!
    t.handlers[SAVE] = full
    s.update('n1', para('mine'), 'p')
    await s.release('n1')
    expect(useWorkspaceStore().lastError?.message).toBe('disk full')

    t.handlers[SAVE] = save
    vi.useFakeTimers()
    const e = s.acquire('n1')
    expect(docOf(e.document!)).toEqual(para('mine'))
    expect(t.loads()).toBe(1)
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS)
    expect((t.saves().at(-1)![0] as { doc: DocJSON }).doc).toEqual(para('mine'))
    expect(e.dirty).toBe(false)
    await s.release('n1')
    expect(s.entries.size).toBe(0)
  })

  it('opening a node again while its reload still runs saves nothing over the other version', async () => {
    const s = useDocumentsStore()
    const e = await ready(s)
    vi.useFakeTimers()
    t.handlers['DocumentBridge.LoadNodeDocument'] = () => new Promise(() => {})
    t.emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 2 }, 'w2')
    s.update('n1', para('typed during the reload'), 'p')
    const closing = s.release('n1')
    await vi.advanceTimersByTimeAsync(RELOAD_WAIT_MS)
    await closing
    expect(s.acquire('n1')).toBe(e)
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS * 2)
    expect(t.saves()).toEqual([])
    expect(docOf(e.document!)).toEqual(para('typed during the reload'))
  })

  it('unsaved names the text that is not saved, and why (LW-278)', async () => {
    const ws = useWorkspaceStore()
    ws.manifest = { projectId: 'p1', tree: [{ id: 'n1', title: 'Chapter One', children: [] }] } as unknown as ProjectManifest
    const s = useDocumentsStore()
    const e = await ready(s)
    const reason = () => s.unsaved()[0]?.reason
    expect(s.unsaved()).toEqual([])
    const save = t.handlers[SAVE]!
    s.update('n1', para('mine'), 'p')
    expect(reason()).toBe('it is not saved yet')
    t.handlers[SAVE] = full
    await s.flush('n1')
    expect(s.unsaved()).toEqual([{ nodeId: 'n1', title: 'Chapter One', reason: 'disk full' }])
    t.handlers[SAVE] = () => new Promise(() => {})
    void s.flush('n1')
    expect(reason()).toBe('it is still being saved')
    e.conflict = true
    expect(reason()).toContain('choose Keep mine or Load theirs')
    t.handlers[SAVE] = save
  })

  it('flushAll, which also runs when the app quits, saves the text of a closed tab', async () => {
    const s = useDocumentsStore()
    await ready(s)
    const save = t.handlers[SAVE]!
    t.handlers[SAVE] = full
    s.update('n1', para('mine'), 'p')
    await s.release('n1')
    t.handlers[SAVE] = save
    await s.flushAll()
    expect((t.saves().at(-1)![0] as { doc: DocJSON }).doc).toEqual(para('mine'))
  })
})

describe('useDocumentsStore: Go has no project open any more (LW-279)', () => {
  const SAVE = 'DocumentBridge.SaveNodeDocument'
  const manifest = (projectId: string) =>
    ({ projectId, tree: [{ id: 'n1', title: 'Chapter One', children: [] }] }) as unknown as ProjectManifest
  const closes = () => t.calls.filter(([m]) => m === 'ProjectBridge.CloseProject').length

  async function lost(): Promise<ReturnType<typeof useDocumentsStore>> {
    const ws = useWorkspaceStore()
    ws.manifest = manifest('p1')
    const s = useDocumentsStore()
    await ready(s)
    t.handlers[SAVE] = () => {
      throw { code: 'ERR_PROJECT_NOT_OPEN', message: 'no project is open' }
    }
    s.update('n1', para('mine'), 'p')
    return s
  }

  it('warns once, naming the chapter, and then lets the author leave', async () => {
    const s = await lost()
    const ws = useWorkspaceStore()
    await ws.closeProject()
    expect(closes()).toBe(0)
    expect(ws.lastError?.message).toContain('“Chapter One” could not be saved')
    expect(ws.lastError?.message).toContain('open the same project again')

    s.update('n1', para('mine, longer'), 'p')
    await ws.closeProject()
    expect(closes()).toBe(0)

    await ws.closeProject()
    expect(closes()).toBe(1)
    expect(ws.manifest).toBeNull()
  })

  it('one warning allows one try: a cancelled folder dialog warns again', async () => {
    await lost()
    const ws = useWorkspaceStore()
    let dialogs = 0
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => {
      dialogs += 1
      return null
    }
    await ws.openProject()
    expect(dialogs).toBe(0)
    await ws.openProject()
    expect(dialogs).toBe(1)
    await ws.openProject()
    expect(dialogs).toBe(1)
  })

  it('opening the same project again keeps the text, and Keep mine saves it', async () => {
    const s = await lost()
    const ws = useWorkspaceStore()
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p1')
    await ws.openProject()
    await ws.openProject()
    const e = s.get('n1')!
    expect(docOf(e.document!)).toEqual(para('mine'))

    // Go gives an opened project new revisions, so the first save is refused.
    const REV = 1_000_000
    t.handlers[SAVE] = ([, base]) => {
      if (base !== REV) throw { code: 'ERR_REVISION_CONFLICT', message: 'x', details: { currentRevision: REV } }
      return REV + 1
    }
    await s.flush('n1')
    expect(e.conflict).toBe(true)
    await s.keepMine('n1')
    expect((t.saves().at(-1)![0] as { doc: DocJSON }).doc).toEqual(para('mine'))
    expect(e.dirty).toBe(false)
  })

  it('warns again about new text of a chapter that was closed and opened since (LW-284)', async () => {
    const s = await lost()
    const ws = useWorkspaceStore()
    await ws.closeProject()
    // The project is back: the text is saved and the chapter closed. Then it is lost again.
    const lose = t.handlers[SAVE]!
    t.handlers[SAVE] = () => 1
    await s.release('n1')
    expect(s.get('n1')).toBeUndefined()
    await ready(s)
    t.handlers[SAVE] = lose
    s.update('n1', para('new text'), 'p')
    await ws.closeProject()
    expect(closes()).toBe(0)
  })

  it('the second try leaves no error, and the kept text is saved again by itself (LW-284)', async () => {
    const s = await lost()
    const ws = useWorkspaceStore()
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => {
      t.handlers[SAVE] = () => 5
      return manifest('p1')
    }
    await ws.openProject()
    await ws.openProject()
    expect(ws.lastError).toBeNull()
    await vi.waitFor(() => expect(s.get('n1')!.dirty).toBe(false), { timeout: 5000 })
  })

  it('a conflict in another chapter: warns that the project is gone, not to resolve it (LW-284)', async () => {
    const s = await lost()
    const ws = useWorkspaceStore()
    s.acquire('n2')
    await settle()
    s.update('n2', para('other'), 'p')
    s.get('n2')!.conflict = true
    await ws.closeProject()
    expect(closes()).toBe(0)
    expect(ws.lastError?.message).toContain('closed unexpectedly')
    expect(ws.lastError?.message).not.toContain('Load theirs')
    await ws.closeProject()
    expect(closes()).toBe(1)
  })

  it('a second text that failed for another reason still keeps the project open', async () => {
    const s = await lost()
    const ws = useWorkspaceStore()
    s.acquire('n2')
    await settle()
    s.update('n2', para('other'), 'p')
    t.handlers[SAVE] = ([doc]) => {
      throw (doc as { nodeId: string }).nodeId === 'n2'
        ? { code: 'ERR_INTERNAL', message: 'disk full' }
        : { code: 'ERR_PROJECT_NOT_OPEN', message: 'no project is open' }
    }
    await ws.closeProject()
    await ws.closeProject()
    expect(closes()).toBe(0)
  })

  it('a text that failed for another reason still keeps the project open', async () => {
    const s = await lost()
    const ws = useWorkspaceStore()
    t.handlers[SAVE] = () => {
      throw { code: 'ERR_INTERNAL', message: 'disk full' }
    }
    s.update('n1', para('mine'), 'p')
    await ws.closeProject()
    await ws.closeProject()
    expect(closes()).toBe(0)
    expect(ws.lastError?.message).toContain('disk full')
  })
})

describe('useDocumentsStore: the same project is opened again (LW-282)', () => {
  const SAVE = 'DocumentBridge.SaveNodeDocument'
  const LOAD = 'DocumentBridge.LoadNodeDocument'
  const OPEN = 'ProjectBridge.OpenProjectInteractive'
  const manifest = (projectId: string) =>
    ({ projectId, tree: [{ id: 'n1', title: 'Chapter One', children: [] }] }) as unknown as ProjectManifest

  /** Go: one file per node, and a new range of revisions each time a project is opened. */
  function fakeGo() {
    const go = { text: 'saved', revision: 0, opened: 0 }
    t.handlers[LOAD] = ([id]) => nodeDoc(String(id), go.text, go.revision)
    t.handlers[SAVE] = ([doc, base]) => {
      if (base !== go.revision) throw { code: 'ERR_REVISION_CONFLICT', message: 'x', details: { currentRevision: go.revision } }
      go.text = (doc as { doc: { content: { content: { text: string }[] }[] } }).doc.content[0]!.content[0]!.text
      return ++go.revision
    }
    t.handlers[OPEN] = () => {
      go.revision = ++go.opened * 1000
      t.emit('project:manifest-updated', manifest('p1')) // Go publishes before it answers
      return manifest('p1')
    }
    useWorkspaceStore().manifest = manifest('p1')
    return go
  }

  it('saves the next edit without a conflict', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    await useWorkspaceStore().openProject()
    await settle()
    s.update('n1', para('after'), 'p')
    await s.flush('n1')
    expect(e.conflict).toBe(false)
    expect(e.dirty).toBe(false)
    expect(go.text).toBe('after')
  })

  it('shows the text of a file that changed on disk before', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    go.text = 'changed on disk'
    await useWorkspaceStore().openProject()
    await vi.waitFor(() => expect(docOf(e.document!)).toEqual(para('changed on disk')))
    expect(e.source).toBe('')
  })

  it('stays busy, which holds the editors, until the chapters are loaded', async () => {
    fakeGo()
    const s = useDocumentsStore()
    await ready(s)
    let end = (): void => {}
    t.handlers[LOAD] = () => new Promise((resolve) => { end = () => resolve(nodeDoc('n1', 'saved', 1000)) })
    const ws = useWorkspaceStore()
    const opening = ws.openProject()
    await vi.waitFor(() => expect(t.loads()).toBe(2))
    expect(ws.busy).toBe(true)
    end()
    await opening
    expect(ws.busy).toBe(false)
  })

  it('a chapter that never loads does not hold the window for ever, and its new text is not saved over the file (LW-288)', async () => {
    vi.useFakeTimers()
    const go = fakeGo()
    const s = useDocumentsStore()
    const stuck = s.acquire('n1')
    const other = s.acquire('n2')
    await settle()
    const load = t.handlers[LOAD]!
    let end = (): void => {}
    t.handlers[LOAD] = (args) => {
      if (args[0] !== 'n1') return load(args)
      return new Promise((resolve) => { end = () => resolve(nodeDoc('n1', 'on disk', go.revision)) })
    }
    const ws = useWorkspaceStore()
    const opening = ws.openProject()
    await vi.advanceTimersByTimeAsync(REOPEN_WAIT_MS - 1)
    expect(ws.busy).toBe(true)
    await vi.advanceTimersByTimeAsync(1)
    await opening
    expect(ws.busy).toBe(false)
    expect(ws.lastError).toBeNull()

    s.update('n2', para('typed'), 'p')
    s.update('n1', para('mine'), 'p')
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS)
    expect(go.text).toBe('typed') // n2 was saved, n1 waits
    expect(other.dirty).toBe(false)
    expect(stuck.dirty).toBe(true)

    end()
    await vi.advanceTimersByTimeAsync(0)
    expect(stuck.conflict).toBe(true)
    expect(docOf(stuck.document!)).toEqual(para('mine'))
    expect(go.text).toBe('typed')
  })

  it('loads again nothing when the dialog is cancelled or the open fails', async () => {
    fakeGo()
    const s = useDocumentsStore()
    await ready(s)
    t.handlers[OPEN] = () => null
    await useWorkspaceStore().openProject()
    t.handlers[OPEN] = () => {
      throw { code: 'ERR_INTERNAL', message: 'bad folder' }
    }
    await useWorkspaceStore().openProject()
    await settle()
    expect(t.loads()).toBe(1)
  })

  it.each([
    ['asks about it when the file changed', 'changed on disk', true],
    ['saves it when the file did not change (LW-343)', 'saved', false],
  ])('keeps text typed while the project opens, and %s', async (_name, onDisk, asks) => {
    vi.useFakeTimers()
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = s.acquire('n1')
    await settle()
    const open = t.handlers[OPEN]!
    t.handlers[OPEN] = (args) => {
      s.update('n1', para('typed'), 'p')
      go.text = onDisk
      return open(args)
    }
    await useWorkspaceStore().openProject()
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS)
    expect(docOf(e.document!)).toEqual(para('typed'))
    expect(e.conflict).toBe(asks)
    if (asks) await s.keepMine('n1')
    expect(go.text).toBe('typed')
  })

  it('a save that ends after the open does not leave an old revision behind', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    let end: (revision: number) => void = () => {}
    const save = t.handlers[SAVE]!
    const open = t.handlers[OPEN]!
    t.handlers[OPEN] = (args) => {
      t.handlers[SAVE] = () => new Promise<number>((resolve) => { end = resolve })
      s.update('n1', para('late'), 'p')
      void s.flush('n1')
      go.text = 'late'
      return open(args)
    }
    const opening = useWorkspaceStore().openProject()
    await settle()
    await settle()
    t.handlers[SAVE] = save
    end(1)
    await opening
    await vi.waitFor(() => expect(t.loads()).toBe(2))
    await settle()
    s.update('n1', para('next'), 'p')
    await s.flush('n1')
    expect(e.conflict).toBe(false)
    expect(go.text).toBe('next')
  })
})

describe('useDocumentsStore: a suggestion arrives during unsaved edits (LW-343)', () => {
  const LOAD = 'DocumentBridge.LoadNodeDocument'
  const SAVE = 'DocumentBridge.SaveNodeDocument'
  type Doc = Omit<ReturnType<typeof nodeDoc>['document'], 'annotations'> & { annotations: Record<string, unknown>[] }

  const anchored = (text: string): DocJSON => ({
    type: 'doc',
    content: [{ type: 'paragraph', content: [{ type: 'annotationAnchor', attrs: { id: 'x' } }, { type: 'text', text }] }],
  })
  const suggestion = (id: string, more = {}) => ({
    id, layer: 'plugin:p', anchorId: 'x', authorType: 'plugin', authorId: 'p', kind: 'suggestion', body: '', resolved: false,
    pluginData: {}, originalText: 'one', proposedText: '1', status: 'pending', ...more,
  })

  /** Go with one file, which a plugin and another window write too. */
  function fakeGo() {
    const copy = <T>(v: T): T => JSON.parse(JSON.stringify(v)) as T
    const go = {
      file: { ...nodeDoc('n1', '', 1).document, doc: anchored('one'), annotations: [suggestion('old')] } as Doc,
      revision: 1,
      write(change: (d: Doc) => void, origin = '', event = true) {
        change(go.file)
        go.revision += 1
        if (event) t.emit('document:updated', { nodeId: 'n1', originWindowId: origin, revision: go.revision }, origin)
      },
      suggest: (id: string, event = true) => go.write((d) => d.annotations.push(suggestion(id)), '', event),
    }
    t.handlers[LOAD] = () => copy({ document: go.file, revision: go.revision })
    t.handlers[SAVE] = ([doc, base]) => {
      if (base !== go.revision) throw { code: 'ERR_REVISION_CONFLICT', message: 'x', details: { currentRevision: go.revision } }
      go.file = copy(doc) as Doc
      return ++go.revision
    }
    return go
  }
  const ids = (d: { annotations: unknown }) => (d.annotations as { id: string }[]).map((a) => a.id)

  it('keeps the edits and the suggestion, and asks nothing', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    vi.useFakeTimers()
    s.update('n1', anchored('one typed'), 'p')
    go.suggest('new')
    await settle()
    await settle()
    expect(ids(e.document!)).toEqual(['old', 'new'])
    expect(e.source).toBe('')
    expect(docOf(e.document!)).toEqual(anchored('one typed'))
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS)
    expect(e.conflict).toBe(false)
    expect(e.dirty).toBe(false)
    expect(e.error).toBeNull()
    expect(go.file.doc).toEqual(anchored('one typed'))
    expect(ids(go.file)).toEqual(['old', 'new'])
    expect(t.saves()).toHaveLength(1)
  })

  it('also when the save is refused before the event arrives', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    s.update('n1', anchored('one typed'), 'p')
    await s.flush('n1') // what was saved is what the next edit starts from
    s.update('n1', anchored('one typed more'), 'p')
    go.suggest('new', false)
    await s.flush('n1')
    expect(e.conflict).toBe(false)
    expect(e.dirty).toBe(false)
    expect(go.file.doc).toEqual(anchored('one typed more'))
    expect(ids(go.file)).toEqual(['old', 'new'])
  })

  it.each(['before', 'after'] as const)('while a save runs that Go gets %s the suggestion', async (when) => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    const save = t.handlers[SAVE]!
    let end: () => void = () => {}
    t.handlers[SAVE] = (args) => {
      t.handlers[SAVE] = save
      const run = () => new Promise((resolve, reject) => {
        try {
          const r = save(args)
          end = () => resolve(r)
        } catch (err) {
          end = () => reject(err)
        }
      })
      if (when === 'before') return run()
      go.suggest('new')
      return run()
    }
    s.update('n1', anchored('one typed'), 'p')
    const saving = s.flush('n1')
    await settle()
    if (when === 'before') go.suggest('new')
    await settle()
    s.update('n1', anchored('one typed more'), 'p')
    end()
    await saving
    await s.flush('n1')
    expect(e.conflict).toBe(false)
    expect(e.dirty).toBe(false)
    expect(go.file.doc).toEqual(anchored('one typed more'))
    expect(ids(go.file)).toEqual(['old', 'new'])
  })

  it('text typed while the chapter with the suggestion is loaded, and a second suggestion meanwhile', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    const load = t.handlers[LOAD]!
    let end: () => void = () => {}
    t.handlers[LOAD] = (args) => {
      t.handlers[LOAD] = load
      const r = load(args)
      return new Promise((resolve) => { end = () => resolve(r) })
    }
    go.suggest('new')
    await settle()
    s.update('n1', anchored('one typed'), 'p')
    go.suggest('newer')
    end()
    await s.flush('n1')
    expect(e.conflict).toBe(false)
    expect(go.file.doc).toEqual(anchored('one typed'))
    expect(ids(go.file)).toEqual(['old', 'new', 'newer'])
  })

  it('saves both when the tab closes at once', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    await ready(s)
    s.update('n1', anchored('one typed'), 'p')
    go.suggest('new')
    await s.release('n1')
    expect(s.get('n1')).toBeUndefined()
    expect(go.file.doc).toEqual(anchored('one typed'))
    expect(ids(go.file)).toEqual(['old', 'new'])
  })

  it.each<[string, (d: Doc) => void]>([
    ['the text', (d) => { d.doc = anchored('one else') }],
    ['an attribute that was not there', (d) => { d.doc.content![0]!.attrs = { role: 'x', alt: '' } }],
    ['the data of a plugin', (d) => { d.pluginData = { p: { a: 1 } } }],
    ['an annotation it had', (d) => { d.annotations[0]!.status = 'rejected' }],
    ['an annotation it had, which is gone', (d) => { d.annotations = [] }],
  ])('a change of %s is a conflict, also together with a suggestion', async (_name, change) => {
    for (const event of [true, false]) {
      setActivePinia(createPinia())
      const go = fakeGo()
      go.file.doc.content![0]!.attrs = { role: 'x' }
      const s = useDocumentsStore()
      const e = await ready(s)
      s.update('n1', anchored('one typed'), 'p')
      go.write((d) => {
        change(d)
        d.annotations.push(suggestion('new'))
      }, '', event)
      await s.flush('n1')
      expect(e.conflict).toBe(true)
      expect(e.dirty).toBe(true)
      expect(docOf(e.document!)).toEqual(anchored('one typed'))
      expect(go.revision).toBe(2)
    }
  })

  it('fields that Go leaves out when they are empty are no change', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    const blank = anchored('one')
    blank.content![0]!.attrs = {}
    blank.content![0]!.marks = []
    s.update('n1', blank, 'p')
    await s.flush('n1')
    delete go.file.doc.content![0]!.attrs
    delete go.file.doc.content![0]!.marks
    s.update('n1', anchored('one typed'), 'p')
    go.suggest('new')
    await s.flush('n1')
    expect(e.conflict).toBe(false)
    expect(ids(go.file)).toEqual(['old', 'new'])
  })

  it('a conflict when the file cannot be read, and no endless tries', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    vi.useFakeTimers()
    s.update('n1', anchored('one typed'), 'p')
    t.handlers[LOAD] = () => { throw { code: 'ERR_INTERNAL', message: 'no' } }
    go.suggest('new')
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS * 20)
    expect(e.conflict).toBe(true)
    expect(t.saves()).toHaveLength(1)
    expect(docOf(e.document!)).toEqual(anchored('one typed'))
  })

  it('a write of another window while the file is read is a conflict', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    s.update('n1', anchored('one typed'), 'p')
    go.suggest('new')
    go.write(() => {}, 'w2')
    await settle()
    await s.flush('n1')
    expect(e.conflict).toBe(true)
    expect(t.saves()).toHaveLength(0)
  })

  /** Makes the next call of `method` wait; the returned function lets it end. */
  function holdNext(method: string): () => void {
    const handler = t.handlers[method]!
    let end: () => void = () => {}
    t.handlers[method] = (args) => {
      t.handlers[method] = handler
      const result = handler(args)
      return new Promise((resolve) => { end = () => resolve(result) })
    }
    return () => end()
  }

  it('a node deleted while the file is read ends the save', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    await ready(s)
    const ws = useWorkspaceStore()
    const tree = (n: number) => ({
      schemaVersion: '1.0.0', projectId: 'p1', title: 'Book', compositions: [], exportProfiles: [],
      tree: Array.from({ length: n }, () => ({ id: 'n1', title: 'One', children: [] })),
    })
    ws.manifest = tree(1) as unknown as ProjectManifest
    const endSave = holdNext(SAVE)
    s.update('n1', anchored('one typed'), 'p')
    const saving = s.flush('n1')
    await settle()
    s.update('n1', anchored('one typed more'), 'p')
    const endLoad = holdNext(LOAD)
    go.suggest('new')
    endSave()
    await settle()
    t.emit('project:manifest-updated', tree(0))
    await settle()
    expect(s.get('n1')).toBeUndefined()
    endLoad()
    await saving
    expect(t.saves()).toHaveLength(1)
  })

  it('Keep mine saves a text that was saved, but is not in the file any more', async () => {
    const go = fakeGo()
    const s = useDocumentsStore()
    const e = await ready(s)
    const endSave = holdNext(SAVE)
    s.update('n1', anchored('one typed'), 'p')
    const saving = s.flush('n1')
    await settle()
    go.write((d) => { d.doc = anchored('one else') })
    endSave()
    await saving
    await vi.waitFor(() => expect(e.conflict).toBe(true))
    expect(e.dirty).toBe(true)
    await s.keepMine('n1')
    expect(go.file.doc).toEqual(anchored('one typed'))
    expect(e.dirty).toBe(false)
  })
})
