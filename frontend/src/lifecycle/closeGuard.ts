// Close guard (LW-204): when the user closes the window or quits, Go's OnBeforeClose holds the
// first close and emits BEFORE_CLOSE_EVENT (a Wails runtime event, not an EventHub topic).
// The guard flushes the pending document saves, waiting at most FLUSH_TIMEOUT_MS, then asks
// Wails to quit; Go lets that second close through. If this window never answers, Go quits on
// its own after its own grace period (internal/app closeGrace).
// Once subscribed, the guard emits CLOSE_GUARD_READY_EVENT: until Go has it, no window can
// answer, so Go lets a close through at once instead of waiting its grace period (LW-214).

export const BEFORE_CLOSE_EVENT = 'app:before-close'
export const CLOSE_GUARD_READY_EVENT = 'app:close-guard-ready'
export const FLUSH_TIMEOUT_MS = 3000

export interface CloseGuardDeps {
  /** Subscribes to a Wails runtime event; returns the unsubscribe function. */
  on: (name: string, cb: () => void) => () => void
  /** Saves every pending document (documents store flushAll). */
  flush: () => Promise<void>
  /** Quits the app (Wails runtime Quit). */
  quit: () => void
  /** Emits a Wails runtime event to Go (CLOSE_GUARD_READY_EVENT). */
  emit?: (name: string) => void
  timeoutMs?: number
}

/** Installs the guard; returns the uninstall function. A second close request while one is
 *  being handled does nothing. */
export function installCloseGuard(deps: CloseGuardDeps): () => void {
  const timeoutMs = deps.timeoutMs ?? FLUSH_TIMEOUT_MS
  let closing = false
  const off = deps.on(BEFORE_CLOSE_EVENT, () => {
    if (closing) return
    closing = true
    let timer: ReturnType<typeof setTimeout> | undefined
    const timeout = new Promise<void>((resolve) => {
      timer = setTimeout(resolve, timeoutMs)
    })
    void Promise.race([deps.flush().catch(() => undefined), timeout]).finally(() => {
      clearTimeout(timer)
      deps.quit()
    })
  })
  deps.emit?.(CLOSE_GUARD_READY_EVENT)
  return off
}
