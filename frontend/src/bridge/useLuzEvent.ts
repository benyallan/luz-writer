import { getCurrentScope, onScopeDispose } from 'vue'
import { getTransport, windowId } from './transport'

/** EventHub topics (06-ipc §EVENTHUB). */
export type EventTopic =
  | 'project:manifest-updated'
  | 'document:updated'
  | 'preflight:diagnostics'
  | 'export:started'
  | 'export:preflight'
  | 'export:progress'
  | 'export:completed'
  | 'export:failed'
  | 'export:batch-finished'
  | 'plugin:proposal-added'
  | 'companion:closed'

/** What the hub sends for every topic: one argument, this envelope. */
export interface LuzEnvelope<T = unknown> {
  topic: string
  originWindowId?: string
  seq: number
  payload: T
}

export function isLuzEnvelope(p: unknown): p is LuzEnvelope {
  if (typeof p !== 'object' || p === null) return false
  const e = p as { topic?: unknown; seq?: unknown; originWindowId?: unknown }
  return (
    typeof e.topic === 'string' &&
    typeof e.seq === 'number' &&
    (e.originWindowId === undefined || typeof e.originWindowId === 'string')
  )
}

/**
 * Subscribes cb to a hub topic for the lifetime of the current component or
 * effect scope (a Pinia setup store counts), and unsubscribes when it is
 * disposed. Drops this window's own echo (originWindowId === windowId), any
 * malformed envelope, and any envelope whose seq is not newer than the last one
 * delivered to this subscription.
 */
export function useLuzEvent<T>(topic: EventTopic, cb: (payload: T) => void): void {
  if (!getCurrentScope()) {
    throw new Error(`useLuzEvent('${topic}') must run inside a component setup or an effect scope`)
  }
  let lastSeq = 0
  const off = getTransport().on(topic, (p) => {
    if (!isLuzEnvelope(p) || p.topic !== topic) return
    if (p.originWindowId !== undefined && p.originWindowId === windowId) return
    if (p.seq <= lastSeq) return
    lastSeq = p.seq
    cb(p.payload as T)
  })
  onScopeDispose(off)
}
