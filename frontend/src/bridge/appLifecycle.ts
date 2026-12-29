// App lifecycle hooks of the Wails runtime (LW-204). Only src/bridge touches window.runtime and
// wailsjs (bridge boundary test). Not EventHub topics: raw Wails runtime events and calls.
import { BrowserOpenURL, EventsEmit, EventsOn } from '../../wailsjs/runtime/runtime'

export interface AppLifecycle {
  /** Subscribes to a Wails runtime event; returns the unsubscribe function. */
  on: (name: string, cb: () => void) => () => void
  /** Emits a Wails runtime event to Go. */
  emit: (name: string) => void
}

/** The Wails main window's lifecycle hooks, or null outside it (tests, companion windows). */
export function wailsAppLifecycle(): AppLifecycle | null {
  if ((window as { runtime?: unknown }).runtime === undefined) return null
  return { on: (name, cb) => EventsOn(name, () => cb()), emit: (name) => EventsEmit(name) }
}

/** Opens `url` in the author's browser (main window only). */
export function openInBrowser(url: string): void {
  BrowserOpenURL(url)
}
