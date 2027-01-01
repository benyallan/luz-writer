import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  CompanionWsTransport,
  WailsTransport,
  createTransport,
  readWindowContext,
  type WebSocketLike,
} from '../transport'

type RuntimeWindow = Window & { runtime?: unknown }

afterEach(() => {
  delete window.go
  delete (window as RuntimeWindow).runtime
})

describe('readWindowContext', () => {
  it('is the main window without ?companion=true', () => {
    expect(readWindowContext('')).toEqual({ companion: false, windowId: 'main', token: '' })
    expect(readWindowContext('?companion=false&windowId=w1')).toEqual({ companion: false, windowId: 'main', token: '' })
  })

  it('reads windowId and token in companion mode', () => {
    expect(readWindowContext('?companion=true&windowId=w-7&token=t%2B1')).toEqual({
      companion: true,
      windowId: 'w-7',
      token: 't+1',
    })
  })
})

describe('createTransport', () => {
  it('selects Wails in the main window', () => {
    expect(createTransport(readWindowContext(''), { protocol: 'http:', host: 'wails.localhost' })).toBeInstanceOf(WailsTransport)
  })

  it('selects the WebSocket transport for ?companion=true and connects to /ws with windowId and token', () => {
    const urls: string[] = []
    const t = createTransport(
      readWindowContext('?companion=true&windowId=w1&token=abc'),
      { protocol: 'http:', host: '127.0.0.1:4100' },
      (url) => {
        urls.push(url)
        return new FakeSocket()
      },
    )
    expect(t).toBeInstanceOf(CompanionWsTransport)
    expect(urls).toEqual(['ws://127.0.0.1:4100/ws?windowId=w1&token=abc'])
  })

  it('works without storage, and still takes the token out of the address', () => {
    const denied = () => {
      throw new DOMException('denied', 'SecurityError')
    }
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(denied)
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(denied)
    history.replaceState(null, '', '/?companion=true&windowId=w1&token=abc')
    const socket = new FakeSocket()
    createTransport(readWindowContext(location.search), location, () => socket)
    socket.receive({ type: 'token', token: 'own' })
    expect(location.search).toBe('?companion=true&windowId=w1')
    vi.restoreAllMocks()
    history.replaceState(null, '', '/')
  })
})

describe('WailsTransport', () => {
  it('calls window.go.bridge.<Service>.<Method> with the args', async () => {
    const fn = vi.fn((...args: unknown[]) => Promise.resolve({ echoed: args }))
    window.go = { bridge: { ProjectBridge: { RenameNode: fn } } }
    await expect(new WailsTransport().call('ProjectBridge.RenameNode', ['n1', 'Title'])).resolves.toEqual({
      echoed: ['n1', 'Title'],
    })
    expect(fn).toHaveBeenCalledWith('n1', 'Title')
  })

  it('rejects with the BridgeError the binding rejected with', async () => {
    const err = { code: 'ERR_PROJECT_NOT_OPEN', message: 'no project' }
    window.go = { bridge: { ProjectBridge: { GetActiveProject: () => Promise.reject(err) } } }
    await expect(new WailsTransport().call('ProjectBridge.GetActiveProject', [])).rejects.toEqual(err)
  })

  it('normalises a non-BridgeError rejection to ERR_INTERNAL', async () => {
    window.go = { bridge: { ProjectBridge: { CloseProject: () => Promise.reject('boom') } } }
    await expect(new WailsTransport().call('ProjectBridge.CloseProject', [])).rejects.toEqual({
      code: 'ERR_INTERNAL',
      message: 'boom',
    })
  })

  it('rejects with ERR_INTERNAL when the method is not bound', async () => {
    window.go = { bridge: {} }
    await expect(new WailsTransport().call('NopeBridge.Nope', [])).rejects.toMatchObject({ code: 'ERR_INTERNAL' })
    await expect(new WailsTransport().call('bad', [])).rejects.toMatchObject({ code: 'ERR_INTERNAL' })
  })

  it('subscribes through runtime.EventsOn and returns its unsubscribe', () => {
    const off = vi.fn()
    let handler: ((...data: unknown[]) => void) | undefined
    ;(window as RuntimeWindow).runtime = {
      EventsOnMultiple: (_topic: string, cb: (...data: unknown[]) => void) => {
        handler = cb
        return off
      },
    }
    const cb = vi.fn()
    const unsubscribe = new WailsTransport().on('document:updated', cb)
    const env = { topic: 'document:updated', seq: 1, payload: { nodeId: 'n' } }
    handler?.(env)
    expect(cb).toHaveBeenCalledWith(env)
    unsubscribe()
    expect(off).toHaveBeenCalledOnce()
  })
})

class FakeSocket implements WebSocketLike {
  readyState = 0
  sent: string[] = []
  onopen: ((ev: Event) => void) | null = null
  onmessage: ((ev: MessageEvent) => void) | null = null
  onclose: ((ev: CloseEvent) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  send(data: string): void {
    this.sent.push(data)
  }
  close(): void {
    this.readyState = 3
  }
  open(): void {
    this.readyState = 1
    this.onopen?.(new Event('open'))
  }
  receive(msg: unknown): void {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(msg) }))
  }
  sentFrames(): unknown[] {
    return this.sent.map((s) => JSON.parse(s) as unknown)
  }
}

function companion(): { t: CompanionWsTransport; s: FakeSocket } {
  const s = new FakeSocket()
  return { t: new CompanionWsTransport('ws://x/ws', () => s), s }
}

describe('CompanionWsTransport', () => {
  it('queues calls until the socket opens, then resolves by id', async () => {
    const { t, s } = companion()
    const a = t.call<number>('ProjectBridge.CreateProject', ['/p', 'T', 'pt-BR'])
    const b = t.call<string>('DocumentBridge.ListAllAnchors', [])
    expect(s.sent).toEqual([])
    s.open()
    expect(s.sentFrames()).toEqual([
      { type: 'call', id: 1, method: 'ProjectBridge.CreateProject', args: ['/p', 'T', 'pt-BR'] },
      { type: 'call', id: 2, method: 'DocumentBridge.ListAllAnchors', args: [] },
    ])
    s.receive({ type: 'result', id: 2, result: 'second' })
    s.receive({ type: 'result', id: 1, result: 1 })
    await expect(a).resolves.toBe(1)
    await expect(b).resolves.toBe('second')
  })

  it('sends immediately when open and rejects with the server BridgeError', async () => {
    const { t, s } = companion()
    s.open()
    const p = t.call('ProjectBridge.DeleteNode', ['n1'])
    expect(s.sent).toHaveLength(1)
    s.receive({ type: 'error', id: 1, error: { code: 'ERR_LAST_NODE_PROTECTED', message: 'last node' } })
    await expect(p).rejects.toEqual({ code: 'ERR_LAST_NODE_PROTECTED', message: 'last node' })
  })

  it('rejects pending and later calls when the connection closes', async () => {
    const { t, s } = companion()
    s.open()
    const p = t.call('ProjectBridge.CloseProject', [])
    s.onclose?.(new CloseEvent('close'))
    await expect(p).rejects.toMatchObject({ code: 'ERR_INTERNAL' })
    await expect(t.call('ProjectBridge.CloseProject', [])).rejects.toMatchObject({ code: 'ERR_INTERNAL' })
  })

  it('rejects a malformed method name without sending', async () => {
    const { t, s } = companion()
    s.open()
    await expect(t.call('nodot', [])).rejects.toMatchObject({ code: 'ERR_INTERNAL' })
    expect(s.sent).toEqual([])
  })

  it('dispatches event envelopes by topic until unsubscribed and ignores garbage', () => {
    const { t, s } = companion()
    const cb = vi.fn()
    const other = vi.fn()
    const off = t.on('document:updated', cb)
    t.on('export:progress', other)
    const env = { topic: 'document:updated', originWindowId: 'w2', seq: 3, payload: { nodeId: 'n' } }
    s.receive({ type: 'event', envelope: env })
    s.onmessage?.(new MessageEvent('message', { data: 'not json' }))
    s.receive({ type: 'event', envelope: { seq: 1 } })
    s.receive({ type: 'result', id: 99, result: 1 })
    expect(cb).toHaveBeenCalledExactlyOnceWith(env)
    expect(other).not.toHaveBeenCalled()
    off()
    s.receive({ type: 'event', envelope: env })
    expect(cb).toHaveBeenCalledOnce()
  })
})
