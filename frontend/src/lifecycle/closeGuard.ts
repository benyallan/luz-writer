// Close guard (LW-204, LW-278): when the user closes the window or quits, Go's OnBeforeClose holds
// the close and emits BEFORE_CLOSE_EVENT (a Wails runtime event, not an EventHub topic). The guard
// flushes the pending document saves and lets a running settings save end, waiting at most
// FLUSH_TIMEOUT_MS, then answers:
// - CLOSE_READY_EVENT when nothing is left unsaved: Go quits the app;
// - CLOSE_HELD_EVENT when text could not be saved or project settings have unsaved changes: the
//   app stays open and the author is asked (QuitDialog).
//   A later close request saves and asks again.
// If this window never answers, Go quits on its own after its grace period (internal/app closeGrace).
// Once subscribed, the guard emits CLOSE_GUARD_READY_EVENT: until Go has it, no window can
// answer, so Go lets a close through at once instead of waiting its grace period (LW-214). Go may
// start to listen after that, so it then asks with CLOSE_GUARD_QUERY_EVENT, and the guard emits
// it again (LW-225).
import { shallowRef, type ShallowRef } from 'vue'

export const BEFORE_CLOSE_EVENT = 'app:before-close'
export const CLOSE_GUARD_READY_EVENT = 'app:close-guard-ready'
export const CLOSE_GUARD_QUERY_EVENT = 'app:close-guard-query'
export const CLOSE_READY_EVENT = 'app:close-ready'
export const CLOSE_HELD_EVENT = 'app:close-held'
export const FLUSH_TIMEOUT_MS = 3000

/** A chapter whose text is not saved, or project settings that are not (LW-285), and why. */
export interface UnsavedText {
  nodeId: string
  title: string
  reason: string
}

export interface CloseGuardDeps {
  /** Subscribes to a Wails runtime event; returns the unsubscribe function. */
  on: (name: string, cb: () => void) => () => void
  /** Emits a Wails runtime event to Go. */
  emit: (name: string) => void
  /** Saves every pending document (flushAll) and waits for running settings saves (settingsSaved). */
  flush: () => Promise<void>
  /** What is still not saved (documents store unsaved, and unsavedSettings). */
  unsaved: () => UnsavedText[]
  timeoutMs?: number
}

export interface CloseGuard {
  /** From the close request until the app quits or the author stays: no typing meanwhile. */
  closing: Readonly<ShallowRef<boolean>>
  /** The texts and settings to ask the author about; empty when there is nothing to ask. */
  asking: Readonly<ShallowRef<UnsavedText[]>>
  /** The author's answer: keep the app open. */
  stay: () => void
  /** The author's answer: quit and lose those texts and settings. */
  quitAnyway: () => void
  uninstall: () => void
}

export function installCloseGuard(deps: CloseGuardDeps): CloseGuard {
  const timeoutMs = deps.timeoutMs ?? FLUSH_TIMEOUT_MS
  const closing = shallowRef(false)
  const asking = shallowRef<UnsavedText[]>([])
  /** The close request being handled; null when it has been answered. */
  let request: symbol | null = null

  async function handle(): Promise<void> {
    if (request) return
    const mine = Symbol('close request')
    request = mine
    closing.value = true
    let timer: ReturnType<typeof setTimeout> | undefined
    const timeout = new Promise<void>((resolve) => {
      timer = setTimeout(resolve, timeoutMs)
    })
    await Promise.race([deps.flush().catch(() => undefined), timeout])
    clearTimeout(timer)
    // The author answered an earlier question meanwhile.
    if (request !== mine) return
    request = null
    asking.value = deps.unsaved()
    deps.emit(asking.value.length > 0 ? CLOSE_HELD_EVENT : CLOSE_READY_EVENT)
  }

  const ready = () => deps.emit(CLOSE_GUARD_READY_EVENT)
  const offs = [
    deps.on(BEFORE_CLOSE_EVENT, () => void handle()),
    deps.on(CLOSE_GUARD_QUERY_EVENT, ready),
  ]
  ready()
  return {
    closing,
    asking,
    stay: () => {
      // Go still waits when a new request came while the question was open.
      if (request) deps.emit(CLOSE_HELD_EVENT)
      request = null
      asking.value = []
      closing.value = false
    },
    quitAnyway: () => {
      request = null
      deps.emit(CLOSE_READY_EVENT)
    },
    uninstall: () => offs.forEach((off) => off()),
  }
}
