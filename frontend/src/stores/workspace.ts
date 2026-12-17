// Workspace store (Pinia setup store): the active project's manifest, kept in sync with
// project:manifest-updated, and the project / tree actions of ProjectBridge (LW-087).
//
// - Folder selection happens in Go (native dialog, D-40): Vue never sends or receives paths.
// - Every action catches its BridgeError: the store state stays unchanged, `lastError` holds the
//   error (the app shows it as a toast) and the action resolves to its "failed" value.
// - Tree actions do not patch the manifest themselves: Go publishes the new manifest on
//   project:manifest-updated, which every window, this one included, applies.
import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { ProjectBridge, isBridgeError, toBridgeError, useLuzEvent, type BridgeError } from '../bridge'
import {
  isProjectManifest,
  type CreateNodeRequest,
  type NodeItem,
  type PluginDataMap,
  type ProjectManifest,
} from '../types/manifest'
import { DEFAULT_GROUP_ID, useLayoutStore } from './layout'

export const useWorkspaceStore = defineStore('workspace', () => {
  const manifest = shallowRef<ProjectManifest | null>(null)
  const isOpen = computed<boolean>(() => manifest.value !== null)
  /** True while a create/open/close call (and its folder dialog) is running. */
  const busy = ref(false)
  /** The last failed call's error, until dismissed or the next failure. */
  const lastError = ref<BridgeError | null>(null)

  const layout = useLayoutStore()
  /** Bumped by every setManifest, so init() can tell that a newer manifest arrived (LW-201). */
  let manifestVersion = 0

  useLuzEvent<unknown>('project:manifest-updated', (payload) => {
    if (isProjectManifest(payload)) setManifest(payload)
  })

  /** Applies a manifest; a different project starts with an empty layout. */
  function setManifest(next: ProjectManifest | null): void {
    const previousId = manifest.value?.projectId ?? null
    manifestVersion += 1
    manifest.value = next
    if ((next?.projectId ?? null) !== previousId) {
      layout.setRoot({ type: 'tabGroup', id: DEFAULT_GROUP_ID, tabs: [], activeTabId: null, syncGroupId: null })
    }
  }

  function fail(e: unknown): void {
    lastError.value = toBridgeError(e)
  }

  function dismissError(): void {
    lastError.value = null
  }

  /** Runs a create/open/close call unless one is already running (one folder dialog at a time). */
  async function exclusive(run: () => Promise<void>): Promise<void> {
    if (busy.value) return
    busy.value = true
    try {
      await run()
    } catch (e) {
      fail(e)
    } finally {
      busy.value = false
    }
  }

  /**
   * Loads the project Go already has open (e.g. after a frontend reload). None open is fine. A
   * manifest set while the call runs (project:manifest-updated, or an open/create/close) is
   * newer than its result, which is then dropped.
   */
  async function init(): Promise<void> {
    const version = manifestVersion
    try {
      const m = await ProjectBridge.GetActiveProject()
      if (manifestVersion === version) setManifest(m)
    } catch (e) {
      if (manifestVersion !== version) return
      if (isBridgeError(e) && e.code === 'ERR_PROJECT_NOT_OPEN') return
      fail(e)
    }
  }

  /** Asks Go for a folder and creates the project there. Cancelling the dialog changes nothing. */
  function createProject(name: string, defaultLang = ''): Promise<void> {
    return exclusive(async () => {
      const m = await ProjectBridge.CreateProjectInteractive(name.trim(), defaultLang)
      if (m) setManifest(m)
    })
  }

  /** Asks Go for a project folder and opens it. Cancelling the dialog changes nothing. */
  function openProject(): Promise<void> {
    return exclusive(async () => {
      const m = await ProjectBridge.OpenProjectInteractive()
      if (m) setManifest(m)
    })
  }

  function closeProject(): Promise<void> {
    return exclusive(async () => {
      await ProjectBridge.CloseProject()
      setManifest(null)
    })
  }

  /** Adds a node; resolves to it, or null on failure. */
  async function createNode(req: CreateNodeRequest): Promise<NodeItem | null> {
    try {
      return await ProjectBridge.CreateNode(req)
    } catch (e) {
      fail(e)
      return null
    }
  }

  async function attempt(run: () => Promise<void>): Promise<boolean> {
    try {
      await run()
      return true
    } catch (e) {
      fail(e)
      return false
    }
  }

  function renameNode(nodeId: string, newTitle: string): Promise<boolean> {
    return attempt(() => ProjectBridge.RenameNode(nodeId, newTitle))
  }

  function moveNode(nodeId: string, newParentId: string, targetIndex: number): Promise<boolean> {
    return attempt(() => ProjectBridge.MoveNode(nodeId, newParentId, targetIndex))
  }

  function deleteNode(nodeId: string): Promise<boolean> {
    return attempt(() => ProjectBridge.DeleteNode(nodeId))
  }

  function updateNodeMetadata(
    nodeId: string,
    role: string,
    excludeFromDefaultBuild: boolean,
    pluginData: PluginDataMap,
  ): Promise<boolean> {
    return attempt(() => ProjectBridge.UpdateNodeMetadata(nodeId, role, excludeFromDefaultBuild, pluginData))
  }

  return {
    manifest,
    isOpen,
    busy,
    lastError,
    init,
    createProject,
    openProject,
    closeProject,
    createNode,
    renameNode,
    moveNode,
    deleteNode,
    updateNodeMetadata,
    dismissError,
  }
})
