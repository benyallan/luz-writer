// Detached tabs (LW-104), for the main window. A tab moves to a companion window: a page in the
// author's browser, served by Go, with a layout of its own. That layout is in the companionWindows
// list of the session, where the page saves it.
//
// The tabs come back when the window is closed: here, in its page, or by closing the page itself (Go
// then waits some seconds, as the page may only be reloading). All windows are closed before a
// project is opened, created or closed and before the app quits, since a page left open would act
// on the next project. A page that cannot save its text keeps its window, and so the project, open.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { ref } from 'vue'
import { PluginAndWindowBridge, openInBrowser, toBridgeError, useLuzEvent } from '../bridge'
import { allGroups } from '../layout/ops'
import { restoreLayout, scopeIds, unscopedId } from '../layout/session'
import type { WorkspaceTab } from '../layout/types'
import type { UnsavedText } from '../lifecycle/closeGuard'
import { settingsSaved, unsavedSettings } from '../lifecycle/unsavedSettings'
import { useDocumentsStore } from '../stores/documents'
import { useLayoutStore } from '../stores/layout'
import { useSessionStore, type WorkspaceSession } from '../stores/session'
import { useWorkspaceStore } from '../stores/workspace'

type CompanionWindow = WorkspaceSession['companionWindows'][number]

export const usePopOut = defineStore('popOut', () => {
  const workspace = useWorkspaceStore()
  const layout = useLayoutStore()
  const session = useSessionStore()

  /** The ids of the open companion windows. */
  const windows = ref<string[]>([])
  /** Why a window did not close the last time it was asked, by id. */
  const held = new Map<string, string>()

  useLuzEvent<{ windowId: string }>('companion:closed', (p) => void takeBack(p.windowId))
  workspace.onBeforeProjectSwitch(() => closeAll(), 'popOut')
  workspace.onProjectChange(() => {
    windows.value = []
    held.clear()
  }, 'popOut')

  function drop(s: WorkspaceSession, id: string): void {
    s.companionWindows = s.companionWindows.filter((w) => w.windowId !== id)
  }

  /** Saves what the tab shows; resolves to why it must stay here, or null. */
  async function notSaved(tab: WorkspaceTab): Promise<string | null> {
    if (tab.kind === 'node-editor') {
      const documents = useDocumentsStore()
      await documents.flush(tab.targetId)
      const text = documents.unsaved().find((t) => t.nodeId === tab.targetId)
      return text ? `“${text.title}” cannot move to a new window: ${text.reason}.` : null
    }
    await settingsSaved()
    return unsavedSettings().length > 0
      ? `“${tab.title}” cannot move to a new window: save or revert the changes to the project settings first.`
      : null
  }

  /** Moves a tab of the layout to a new companion window. */
  async function popOut(tab: WorkspaceTab): Promise<void> {
    if (workspace.busy) return
    const projectId = workspace.manifest?.projectId
    let opened: string | null = null
    try {
      const reason = await notSaved(tab)
      if (workspace.busy) return
      if (reason !== null) {
        workspace.lastError = { code: 'ERR_VALIDATION_FAILED', message: reason }
        return
      }
      const info = await PluginAndWindowBridge.OpenCompanionWindow(tab)
      opened = info.windowId
      // The page reads its layout from here, and writes where it is on the screen.
      const root = scopeIds({ type: 'tabGroup', id: 'main', tabs: [tab], activeTabId: tab.id, syncGroupId: null }, opened)
      await session.update((s) => {
        s.companionWindows.push({ windowId: info.windowId, layout: root, geometry: { x: 0, y: 0, width: 1, height: 1 } } as unknown as CompanionWindow)
      })
      const sameProject = () => !workspace.busy && workspace.manifest?.projectId === projectId
      const group = allGroups(layout.root).find((g) => g.tabs.some((t) => t.id === tab.id))
      if (!sameProject() || !group) {
        // The project or the tab was closed meanwhile: a closed tab must not come back.
        if (sameProject()) await session.update((s) => drop(s, info.windowId))
        void PluginAndWindowBridge.CloseCompanionWindow(opened).catch(() => undefined)
        return
      }
      windows.value.push(opened)
      layout.close(group.id, tab.id)
      openInBrowser(info.url) // it holds a token: not for logs or files
    } catch (e) {
      if (opened !== null) void PluginAndWindowBridge.CloseCompanionWindow(opened).catch(() => undefined)
      workspace.lastError = toBridgeError(e)
    }
  }

  /** Puts the tabs of a closed window back into the layout; once, however often it is called. */
  async function takeBack(id: string): Promise<void> {
    windows.value = windows.value.filter((w) => w !== id)
    held.delete(id)
    let saved: unknown
    try {
      await session.update((s) => {
        saved = s.companionWindows.find((w) => w.windowId === id)?.layout
        drop(s, id)
      })
    } catch (e) {
      const err = toBridgeError(e)
      if (err.code !== 'ERR_PROJECT_NOT_OPEN') workspace.lastError = err
    }
    if (saved === undefined || workspace.manifest === null) return
    for (const tab of allGroups(restoreLayout(saved, workspace.manifest)).flatMap((g) => g.tabs)) {
      const own = unscopedId(tab.id, id)
      const taken = allGroups(layout.root).some((g) => g.id === own || g.tabs.some((t) => t.id === own))
      layout.open(taken ? tab : { ...tab, id: own })
    }
  }

  /** Closes a window and takes its tabs back; resolves to why it stays open, or null. */
  async function close(id: string): Promise<string | null> {
    try {
      await PluginAndWindowBridge.CloseCompanionWindow(id)
    } catch (e) {
      const reason = toBridgeError(e).message
      held.set(id, reason)
      if (!windows.value.includes(id)) windows.value.push(id)
      return reason
    }
    await takeBack(id)
    return null
  }

  /** Closes every window; resolves to why some stay open, or null. */
  async function closeAll(ids: readonly string[] = windows.value): Promise<string | null> {
    const reasons = await Promise.all(ids.map(close))
    await session.settled() // a window that closed by itself just before
    return reasons.filter((r) => r !== null).join(' ') || null
  }

  /** The author asks for the detached tabs. */
  async function bringBack(ids?: readonly string[]): Promise<void> {
    const reason = await closeAll(ids)
    if (reason !== null) workspace.lastError = { code: 'ERR_VALIDATION_FAILED', message: reason }
  }

  /** Windows that the session of a project just opened still lists: the app ended, or this page was
   *  loaded again. */
  function recover(ids: readonly string[]): Promise<void> {
    return bringBack(ids.filter((id) => !windows.value.includes(id)))
  }

  /** The windows that would not close, asked about before quitting. */
  function unsaved(): UnsavedText[] {
    return windows.value.map((id) => ({
      nodeId: id,
      title: 'Detached window',
      reason: held.get(id) ?? 'it is still being saved',
    }))
  }

  return { windows, popOut, bringBack, recover, closeAll, unsaved }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(usePopOut, import.meta.hot))
