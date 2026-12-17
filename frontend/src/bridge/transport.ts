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
// Companion WebSocket wire format (provisional: the server is LW-076, which
// must speak exactly this). One JSON object per message.
//
//   client -> server  {"type":"call","id":<n>,"method":"<Service>.<Method>","args":[...]}
//   server -> client  {"type":"result","id":<n>,"result":<any>}
//                     {"type":"error","id":<n>,"error":<BridgeError>}
//                     {"type":"event","envelope":{topic,originWindowId?,seq,payload}}
//
// The socket URL is ws(s)://<page host>/ws?windowId=<id>&token=<token>.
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

interface Pending {
  resolve: (v: unknown) => void
  reject: (e: BridgeError) => void
}

export class CompanionWsTransport implements Transport {
  private readonly socket: WebSocketLike
  private readonly pending = new Map<number, Pending>()
  private readonly listeners = new Map<string, Set<(p: unknown) => void>>()
  private readonly queue: string[] = []
  private nextId = 1
  private closed = false

  constructor(url: string, factory: WebSocketFactory = (u) => new WebSocket(u)) {
    this.socket = factory(url)
    this.socket.onopen = () => {
      for (const frame of this.queue.splice(0)) this.socket.send(frame)
    }
    this.socket.onmessage = (ev) => this.receive(ev.data)
    this.socket.onclose = () => this.fail('companion connection closed')
    this.socket.onerror = () => this.fail('companion connection failed')
  }

  call<T>(method: string, args: unknown[]): Promise<T> {
    if (this.closed) return Promise.reject(internal('companion connection closed'))
    if (!splitMethod(method)) return Promise.reject(internal(`invalid bridge method: ${method}`))
    const id = this.nextId++
    const frame = JSON.stringify({ type: 'call', id, method, args })
    return new Promise<T>((resolve, reject) => {
      this.pending.set(id, { resolve: (v) => resolve(v as T), reject })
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
    const m = msg as { type?: unknown; id?: unknown; result?: unknown; error?: unknown; envelope?: unknown }
    if ((m.type === 'result' || m.type === 'error') && typeof m.id === 'number') {
      const p = this.pending.get(m.id)
      if (!p) return
      this.pending.delete(m.id)
      if (m.type === 'result') p.resolve(m.result)
      else p.reject(toBridgeError(m.error))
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

/** Reads ?companion=true&windowId=..&token=.. from a location search string. */
export function readWindowContext(search: string): WindowContext {
  const q = new URLSearchParams(search)
  const companion = q.get('companion') === 'true'
  if (!companion) return { companion: false, windowId: 'main', token: '' }
  return { companion: true, windowId: q.get('windowId') ?? '', token: q.get('token') ?? '' }
}

/** Builds the transport for this window: WebSocket in companion mode, Wails otherwise. */
export function createTransport(ctx: WindowContext, loc: Pick<Location, 'protocol' | 'host'>, factory?: WebSocketFactory): Transport {
  if (!ctx.companion) return new WailsTransport()
  const scheme = loc.protocol === 'https:' ? 'wss:' : 'ws:'
  const q = new URLSearchParams({ windowId: ctx.windowId, token: ctx.token })
  return new CompanionWsTransport(`${scheme}//${loc.host}/ws?${q.toString()}`, factory)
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
