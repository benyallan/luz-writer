// Transports carry bridge calls and EventHub envelopes. The main window talks
// to Go through Wails IPC; a companion window (?companion=true) is a plain
// browser page served by the companion server and talks over WebSocket.
//
// This is the only module (with index.ts) allowed to touch wailsjs/ or
// window.go.

import { EventsOn } from '../../wailsjs/runtime/runtime'
import { toBridgeError, type BridgeError } from './errors'

export interface Transport {
  /** method is "<Service>.<Method>", e.g. "ProjectBridge.CreateNode". Rejects with a BridgeError. */
  call<T>(method: string, args: unknown[]): Promise<T>
  /** cb receives the raw EventHub envelope. Returns the unsubscribe function. */
  on(topic: string, cb: (p: unknown) => void): () => void
}

type BoundMethod = (...args: unknown[]) => Promise<unknown>

declare global {
  interface Window {
    go?: Record<string, Record<string, Record<string, BoundMethod | undefined> | undefined> | undefined>
  }
}

function splitMethod(method: string): [string, string] | null {
  const parts = method.split('.')
  if (parts.length !== 2 || !parts[0] || !parts[1]) return null
  return [parts[0], parts[1]]
}

function internal(message: string): BridgeError {
  return { code: 'ERR_INTERNAL', message }
}

/** Main window: Wails bindings under window.go.bridge, events via runtime.EventsOn. */
export class WailsTransport implements Transport {
  async call<T>(method: string, args: unknown[]): Promise<T> {
    const parts = splitMethod(method)
    const fn = parts ? window.go?.['bridge']?.[parts[0]]?.[parts[1]] : undefined
    if (typeof fn !== 'function') throw internal(`bridge method not bound: ${method}`)
    try {
      return (await fn(...args)) as T
    } catch (e) {
      throw toBridgeError(e)
    }
  }

  on(topic: string, cb: (p: unknown) => void): () => void {
    // The hub emits each topic with one argument: the whole envelope.
    return EventsOn(topic, (envelope: unknown) => cb(envelope))
  }
}

// ---------------------------------------------------------------------------
// Companion WebSocket wire format (the server is internal/workspace/companion/ws.go,
// which must speak exactly this). One JSON object per message.
//
//   client -> server  {"type":"call","id":<n>,"method":"<Service>.<Method>","args":[...]}
//   server -> client  {"type":"result","id":<n>,"result":<any>}
//                     {"type":"error","id":<n>,"error":<BridgeError>}
//                     {"type":"event","envelope":{topic,originWindowId?,seq,payload}}
//                     {"type":"close-request"}: save what is pending, then answer
//                     {"type":"token","token":<string>}: to connect with from now on
//   client -> server  {"type":"close-ready"} or {"type":"close-held","reason":<string>}
//
// The socket URL is ws(s)://<page host>/ws?windowId=<id>&token=<token>. The token in the address of the
// page opens one connection; the server answers it with the token that the page uses afterwards.
// ---------------------------------------------------------------------------

export interface WebSocketLike {
  readonly readyState: number
  send(data: string): void
  close(): void
  onopen: ((ev: Event) => void) | null
  onmessage: ((ev: MessageEvent) => void) | null
  onclose: ((ev: CloseEvent) => void) | null
  onerror: ((ev: Event) => void) | null
}

export type WebSocketFactory = (url: string) => WebSocketLike

const WS_OPEN = 1

/** Close codes after which the server does not take this page back: the window was closed, or
 *  another page has its place (statusWindowClosed and StatusPolicyViolation in ws.go). */
const FINAL_CLOSE_CODES: readonly number[] = [1001, 1008]

/** Waits before each try to connect again. Their sum stays below goneWait of the server (10 s). */
export const RECONNECT_DELAYS_MS: readonly number[] = [100, 400, 1000, 2000, 4000]

/** 'lost': connecting again; 'back': connected again, events may be missing; 'closed': for good. */
export type LinkStatus = 'lost' | 'back' | 'closed'

interface Pending {
  method: string
  start: number
  resolve: (v: unknown) => void
  reject: (e: BridgeError) => void
}

export class CompanionWsTransport implements Transport {
  private socket!: WebSocketLike
  private readonly pending = new Map<number, Pending>()
  private readonly listeners = new Map<string, Set<(p: unknown) => void>>()
  private readonly queue: string[] = []
  private nextId = 1
  private closed = false
  /** close() was called, or the server does not take the page back. */
  private ended = false
  private tries = 0
  private statusCb: (status: LinkStatus) => void = () => {}
  private closeRequestCb: () => Promise<string | null> = () => Promise.resolve(null)

  constructor(
    private url: string,
    private readonly factory: WebSocketFactory = (u) => new WebSocket(u),
    private readonly onToken: (token: string) => void = () => {},
  ) {
    this.connect()
  }

  private connect(): void {
    const socket = this.factory(this.url)
    this.socket = socket
    socket.onopen = () => {
      const again = this.closed
      this.closed = false
      this.tries = 0
      for (const frame of this.queue.splice(0)) socket.send(frame)
      if (again) this.statusCb('back')
    }
    socket.onmessage = (ev) => this.receive(ev.data)
    // An error is always followed by a close.
    socket.onerror = () => this.fail('companion connection failed')
    socket.onclose = (ev) => {
      this.fail('companion connection closed')
      const delay = RECONNECT_DELAYS_MS[this.tries++]
      if (this.ended) return
      if (FINAL_CLOSE_CODES.includes(ev.code) || delay === undefined) {
        this.ended = true
        this.statusCb('closed')
        return
      }
      if (this.tries === 1) this.statusCb('lost')
      setTimeout(() => {
        if (!this.ended) this.connect()
      }, delay)
    }
  }

  /** `cb` hears when the connection is lost, is back, or is over for good. */
  onStatus(cb: (status: LinkStatus) => void): void {
    this.statusCb = cb
  }

  /**
   * `cb` runs when this window is about to be closed: it saves what is pending, and resolves to null,
   * or to the reason to stay open, for the author.
   */
  onCloseRequest(cb: () => Promise<string | null>): void {
    this.closeRequestCb = cb
  }

  call<T>(method: string, args: unknown[]): Promise<T> {
    if (this.closed) return Promise.reject(internal('companion connection closed'))
    if (!splitMethod(method)) return Promise.reject(internal(`invalid bridge method: ${method}`))
    const id = this.nextId++
    const frame = JSON.stringify({ type: 'call', id, method, args })
    return new Promise<T>((resolve, reject) => {
      this.pending.set(id, { method, start: performance.now(), resolve: (v) => resolve(v as T), reject })
      if (this.socket.readyState === WS_OPEN) this.socket.send(frame)
      else this.queue.push(frame)
    })
  }

  on(topic: string, cb: (p: unknown) => void): () => void {
    let set = this.listeners.get(topic)
    if (!set) {
      set = new Set()
      this.listeners.set(topic, set)
    }
    set.add(cb)
    return () => {
      set.delete(cb)
    }
  }

  close(): void {
    this.ended = true
    this.socket.close()
    this.fail('companion connection closed')
  }

  private receive(data: unknown): void {
    if (typeof data !== 'string') return
    let msg: unknown
    try {
      msg = JSON.parse(data)
    } catch {
      return
    }
    if (typeof msg !== 'object' || msg === null) return
    const m = msg as { type?: unknown; token?: unknown; id?: unknown; result?: unknown; error?: unknown; envelope?: unknown }
    if ((m.type === 'result' || m.type === 'error') && typeof m.id === 'number') {
      const p = this.pending.get(m.id)
      if (!p) return
      this.pending.delete(m.id)
      // G-05: the 16 ms target of specs/01 §4.2 has no agreed measure yet; this only informs.
      if (p.method === 'DocumentBridge.SaveNodeDocument') {
        console.debug(`companion: save answered in ${(performance.now() - p.start).toFixed(1)} ms`)
      }
      if (m.type === 'result') p.resolve(m.result)
      else p.reject(toBridgeError(m.error))
      return
    }
    if (m.type === 'token' && typeof m.token === 'string') {
      const url = new URL(this.url)
      url.searchParams.set('token', m.token)
      this.url = url.toString()
      this.onToken(m.token)
      return
    }
    if (m.type === 'close-request') {
      const { socket } = this
      void this.closeRequestCb().then((reason) => {
        if (socket.readyState !== WS_OPEN) return
        socket.send(JSON.stringify(reason === null ? { type: 'close-ready' } : { type: 'close-held', reason }))
      })
      return
    }
    if (m.type === 'event' && typeof m.envelope === 'object' && m.envelope !== null) {
      const topic = (m.envelope as { topic?: unknown }).topic
      if (typeof topic !== 'string') return
      for (const cb of [...(this.listeners.get(topic) ?? [])]) cb(m.envelope)
    }
  }

  private fail(message: string): void {
    this.closed = true
    this.queue.length = 0
    for (const p of this.pending.values()) p.reject(internal(message))
    this.pending.clear()
  }
}

export interface WindowContext {
  companion: boolean
  windowId: string
  token: string
}

/** Reads ?companion=true&windowId=..&token=.. from a location search string. Without a window id it
 *  is the main window. */
export function readWindowContext(search: string): WindowContext {
  const q = new URLSearchParams(search)
  const id = q.get('windowId')
  if (q.get('companion') !== 'true' || !id) return { companion: false, windowId: 'main', token: '' }
  return { companion: true, windowId: id, token: q.get('token') ?? '' }
}

/** The token of a window, kept for a reload of its page. Only this browser tab can read it, unlike a
 *  cookie, which other local servers get too. */
const tokenKey = (id: string) => `luz-window-token:${id}`

function storedToken(id: string): string | null {
  try {
    return sessionStorage.getItem(tokenKey(id))
  } catch {
    return null // the browser allows no storage
  }
}

/** Keeps the token, and takes the used one out of the address. */
function keepToken(id: string, token: string): void {
  try {
    sessionStorage.setItem(tokenKey(id), token)
  } catch {
    // A reload then cannot connect, and the tabs go back to the main window.
  }
  const q = new URLSearchParams({ companion: 'true', windowId: id })
  history.replaceState(history.state, '', `?${q.toString()}`)
}

/** Builds the transport for this window: WebSocket in companion mode, Wails otherwise. */
export function createTransport(ctx: WindowContext, loc: Pick<Location, 'protocol' | 'host'>, factory?: WebSocketFactory): Transport {
  if (!ctx.companion) return new WailsTransport()
  const scheme = loc.protocol === 'https:' ? 'wss:' : 'ws:'
  const q = new URLSearchParams({ windowId: ctx.windowId, token: storedToken(ctx.windowId) ?? ctx.token })
  return new CompanionWsTransport(`${scheme}//${loc.host}/ws?${q.toString()}`, factory, (token) => keepToken(ctx.windowId, token))
}

// ---------------------------------------------------------------------------
// Process-wide transport for this window.
// ---------------------------------------------------------------------------

const context = readWindowContext(typeof location === 'undefined' ? '' : location.search)

/** 'main' in the Wails window; the ?windowId= value in companion mode. */
export const windowId: string = context.windowId

let active: Transport | null = null

/** The transport of this window, created on first use. */
export function getTransport(): Transport {
  active ??= createTransport(context, location)
  return active
}

/** Replaces the transport (tests, or a companion reconnect). Pass null to reset. */
export function setTransport(t: Transport | null): void {
  active = t
}
