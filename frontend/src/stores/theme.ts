// Theme store (LW-186): the colour theme of the open project's window. The choice is UI state, so it
// is kept in .luz-workspace.json (I-WS-02), next to the layout, and never in the manifest. With no
// project open the theme follows the system. theme.css reads the result from <html data-theme>.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { ProjectBridge, toBridgeError } from '../bridge'
import { useWorkspaceStore } from './workspace'

export type Theme = 'system' | 'light' | 'dark'
export const THEMES: readonly Theme[] = ['system', 'light', 'dark']

export const useThemeStore = defineStore('theme', () => {
  const workspace = useWorkspaceStore()
  const theme = ref<Theme>('system')

  watch(theme, (t) => {
    if (t === 'system') delete document.documentElement.dataset.theme
    else document.documentElement.dataset.theme = t
  }, { immediate: true, flush: 'sync' })

  /** Bumped by every choice and project change, so a late load does not undo a newer one. */
  let version = 0
  /** The saves so far. One at a time: each reads the session, changes the theme and writes it. */
  let saves: Promise<void> = Promise.resolve()

  async function load(): Promise<void> {
    const mine = ++version
    let saved: Theme = 'system'
    if (workspace.manifest !== null) {
      try {
        const { theme: t } = await ProjectBridge.LoadWorkspaceSession()
        if (t === 'light' || t === 'dark') saved = t
      } catch (e) {
        console.error('theme: loading the workspace session failed', e)
      }
    }
    if (version === mine) theme.value = saved
  }

  async function save(t: Theme): Promise<void> {
    try {
      const session = await ProjectBridge.LoadWorkspaceSession()
      if (t === 'system') delete session.theme
      else session.theme = t
      await ProjectBridge.SaveWorkspaceSession(session)
    } catch (e) {
      workspace.lastError = toBridgeError(e)
    }
  }

  /** Shows `t` and saves it with the open project. */
  function choose(t: Theme): Promise<void> {
    if (!canChoose.value) return Promise.resolve()
    version += 1
    theme.value = t
    saves = saves.then(() => save(t))
    return saves
  }

  /** Not during a switch: the choice would be saved in the wrong project. */
  const canChoose = computed<boolean>(() => workspace.isOpen && !workspace.busy)

  // A save still running must end in the project it was made for.
  workspace.onBeforeProjectSwitch(async () => {
    await saves
    return null
  }, 'theme')
  workspace.onProjectChange(() => void load(), 'theme')
  // It may be a copy in another folder, or a choice may have failed to be saved before.
  workspace.onProjectReopened(load, 'theme')
  if (workspace.isOpen) void load()

  return { theme, canChoose, choose }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useThemeStore, import.meta.hot))
