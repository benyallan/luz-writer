// Keeps the layout of the open project in .luz-workspace.json (LW-089): restores it when a project
// opens and saves it SAVE_DELAY_MS after the last change, and at once before the project is left or
// the app quits. The layout never goes into the manifest (I-WS-02).
import { onScopeDispose, watch } from 'vue'
import { ProjectBridge, toBridgeError } from '../bridge'
import { allGroups } from '../layout/ops'
import { restoreLayout } from '../layout/session'
import type { LayoutNode } from '../layout/types'
import { useLayoutStore } from '../stores/layout'
import { useSessionStore, type WorkspaceSession } from '../stores/session'
import { useWorkspaceStore } from '../stores/workspace'

export const SAVE_DELAY_MS = 500
const OWNER = 'layout'

export interface LayoutPersistence {
  /** Saves a change that still waits; resolves when it is written or has failed. */
  flush: () => Promise<void>
}

/** Where the layout of this window is in the session; a companion window has its own place. */
export interface SessionPart {
  read: (session: WorkspaceSession) => unknown
  write: (session: WorkspaceSession, root: LayoutNode) => void
}

const MAIN_WINDOW: SessionPart = {
  read: (session) => session.layout,
  write: (session, root) => {
    session.layout = root as unknown as WorkspaceSession['layout']
  },
}

/** `restored` runs each time the layout of a project was read and is on screen. */
export function useLayoutPersistence(part = MAIN_WINDOW, restored: (session: WorkspaceSession) => void = () => {}): LayoutPersistence {
  const workspace = useWorkspaceStore()
  const layout = useLayoutStore()
  const store = useSessionStore()

  /** The tree in the file; null until it is read, and then nothing is saved. */
  let saved: LayoutNode | null = null
  /** Bumped by every project change, so that a late answer does not touch the next project. */
  let version = 0
  let timer: ReturnType<typeof setTimeout> | undefined

  async function load(): Promise<void> {
    const mine = ++version
    clearTimeout(timer)
    saved = null
    if (workspace.manifest === null) return
    let session: WorkspaceSession
    let inFile: unknown
    try {
      session = await ProjectBridge.LoadWorkspaceSession()
      inFile = part.read(session)
    } catch (e) {
      console.error('layout: loading the workspace session failed', e)
      return
    }
    if (version !== mine || workspace.manifest === null) return
    const openedMeanwhile = allGroups(layout.root).flatMap((g) => g.tabs)
    layout.setRoot(restoreLayout(inFile, workspace.manifest))
    saved = layout.root
    // All of them are there already when this runs again on the same layout (hot update).
    const restoredIds = new Set(allGroups(layout.root).flatMap((g) => g.tabs).map((t) => t.id))
    for (const tab of openedMeanwhile) if (!restoredIds.has(tab.id)) layout.open(tab)
    restored(session)
  }

  function schedule(): void {
    clearTimeout(timer)
    timer = setTimeout(() => {
      // During a switch Go may already have the next project open.
      if (workspace.busy) schedule()
      else void flush()
    }, SAVE_DELAY_MS)
  }

  async function flush(): Promise<void> {
    clearTimeout(timer)
    const root = layout.root
    if (saved === null || root === saved) return store.settled()
    const mine = version
    try {
      await store.update((s) => part.write(s, root))
      if (version === mine) saved = root
    } catch (e) {
      const error = toBridgeError(e)
      // Go has closed the project, or opened another: its layout was saved before that.
      if (error.code !== 'ERR_PROJECT_NOT_OPEN') workspace.lastError = error
    }
  }

  watch(() => layout.root, schedule, { flush: 'sync' }) // flush() knows whether there is something to save

  const offs = [
    workspace.onBeforeProjectSwitch(async () => {
      await flush()
      return null
    }, OWNER),
    workspace.onProjectChange(() => void load(), OWNER),
  ]
  onScopeDispose(() => {
    clearTimeout(timer)
    version += 1
    offs.forEach((off) => off())
  })
  if (workspace.isOpen) void load()

  return { flush }
}
