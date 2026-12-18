// App lifecycle hooks of the Wails runtime (LW-204). Only src/bridge touches window.runtime and
// wailsjs (bridge boundary test). Not EventHub topics: raw Wails runtime events and calls.
import { EventsEmit, EventsOn, Quit } from '../../wailsjs/runtime/runtime'

export interface AppLifecycle {
  /** Subscribes to a Wails runtime event; returns the unsubscribe function. */
  on: (name: string, cb: () => void) => () => void
  /** Quits the app. */
  quit: () => void
  /** Emits a Wails runtime event to Go. */
  emit: (name: string) => void
}

/** The Wails main window's lifecycle hooks, or null outside it (tests, companion windows). */
export function wailsAppLifecycle(): AppLifecycle | null {
  if ((window as { runtime?: unknown }).runtime === undefined) return null
  return { on: (name, cb) => EventsOn(name, () => cb()), quit: () => Quit(), emit: (name) => EventsEmit(name) }
}
