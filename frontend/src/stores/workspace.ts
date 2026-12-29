// Workspace store (Pinia setup store): the active project's manifest, kept in sync with
// project:manifest-updated, and the project / tree actions of ProjectBridge (LW-087).
//
// - Folder selection happens in Go (native dialog, D-40): Vue never sends or receives paths.
// - Every action catches its BridgeError: the store state stays unchanged, `lastError` holds the
//   error (the app shows it as a toast) and the action resolves to its "failed" value.
// - Tree actions do not patch the manifest themselves: Go publishes the new manifest on
//   project:manifest-updated, which every window, this one included, applies.
// - Project switch (LW-213): stores holding per-project state register hooks. Before
//   create/open/close, `onBeforeProjectSwitch` hooks run while the old project is still open in
//   Go (they save pending edits, or veto the switch by returning a reason). After the active
//   project changes by any path (actions or events), `onProjectChange` hooks drop that state.
// - Late events (LW-286): the event of a tree change can arrive after this window left that project.
//   Go is therefore asked what is open now, instead of applying the manifest of that event.
// - Same project opened again (LW-282): nothing is dropped, but Go read the files again and counts
//   revisions anew, so `onProjectReopened` hooks load their state again, while `busy`
//   still holds the editors, for at most REOPEN_WAIT_MS (LW-288).
// - Removed nodes (LW-188): when a manifest of the same project no longer holds some nodes (a
//   delete, here or in another window), `onNodesRemoved` hooks drop their state, then every
//   node-editor tab showing one of them is closed.
import { acceptHMRUpdate, defineStore } from 'pinia'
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
import { allGroups } from '../layout/ops'
import { firstChapter, openChapter } from '../layout/openChapter'

/**
 * How long a reopened project holds the editors and the project buttons while its state is loaded
 * again. What is still loading then goes on by itself: a text edited meanwhile is not saved over
 * the file, but asked about once it is read (LW-288).
 */
export const REOPEN_WAIT_MS = 5000

/** The ids of every node in `tree`. */
function treeIds(tree: readonly NodeItem[] | undefined, out = new Set<string>()): Set<string> {
  for (const n of tree ?? []) {
    out.add(n.id)
    treeIds(n.children, out)
  }
  return out
}

export const useWorkspaceStore = defineStore('workspace', () => {
  const manifest = shallowRef<ProjectManifest | null>(null)
  const isOpen = computed<boolean>(() => manifest.value !== null)
  /** True while a create/open/close call (and its folder dialog) is running. */
  const busy = ref(false)
  /** The last failed call's error, until dismissed or the next failure. */
  const lastError = ref<BridgeError | null>(null)

  const layout = useLayoutStore()
  /** Returns a reason to refuse the switch, or null; may save pending work first. */
  type SwitchGuard = () => Promise<string | null> | string | null
  // By owner, or by the hook itself when none is given.
  const switchGuards = new Map<unknown, SwitchGuard>()
  const changeHooks = new Map<unknown, () => void>()
  const reopenedHooks = new Map<unknown, () => Promise<void>>()
  const removedHooks = new Set<(ids: ReadonlySet<string>) => void>()

  function onNodesRemoved(hook: (ids: ReadonlySet<string>) => void): () => void {
    removedHooks.add(hook)
    return () => removedHooks.delete(hook)
  }

  /**
   * Registers a hook and returns its removal. An `owner` (a store id) has one hook of each kind: a
   * later one replaces it, so a hot update that runs a store's setup again leaves no hook that
   * reads the old state (LW-264).
   */
  function register<H>(hooks: Map<unknown, H>, hook: H, owner: string | undefined): () => void {
    const key = owner ?? hook
    hooks.set(key, hook)
    return () => {
      if (hooks.get(key) === hook) hooks.delete(key)
    }
  }

  function onBeforeProjectSwitch(guard: SwitchGuard, owner?: string): () => void {
    return register(switchGuards, guard, owner)
  }

  function onProjectChange(hook: () => void, owner?: string): () => void {
    return register(changeHooks, hook, owner)
  }

  function onProjectReopened(hook: () => Promise<void>, owner?: string): () => void {
    return register(reopenedHooks, hook, owner)
  }

  /** Runs the guards; false (with lastError set) when one refuses the switch. */
  async function mayLeaveProject(): Promise<boolean> {
    if (manifest.value === null) return true
    for (const guard of [...switchGuards.values()]) {
      const reason = await guard()
      if (reason !== null) {
        lastError.value = { code: 'ERR_VALIDATION_FAILED', message: reason }
        return false
      }
    }
    return true
  }
  /** Bumped by every setManifest, so init() can tell that a newer manifest arrived (LW-201). */
  let manifestVersion = 0

  /** The projects this window showed before the one it shows now (LW-286). */
  const leftProjects = new Set<string>()

  useLuzEvent<unknown>('project:manifest-updated', (payload) => {
    if (!isProjectManifest(payload)) return
    if (leftProjects.has(payload.projectId)) void applyActive()
    else setManifest(payload)
  })

  /**
   * An event of a project this window left: a change made before that, or the project was opened
   * again elsewhere. Only Go knows, so apply the manifest it has open, not the event's (LW-286).
   */
  async function applyActive(): Promise<void> {
    for (;;) {
      const version = manifestVersion
      let active: ProjectManifest
      try {
        active = await ProjectBridge.GetActiveProject()
      } catch {
        return // none is open
      }
      if (manifestVersion === version) return setManifest(active)
      // A manifest was set meanwhile, and the answer may be older: ask again.
    }
  }

  /** Applies a manifest; a different project starts with an empty layout. */
  function setManifest(next: ProjectManifest | null): void {
    const previous = manifest.value
    const previousId = previous?.projectId ?? null
    manifestVersion += 1
    manifest.value = next
    if (next) leftProjects.delete(next.projectId)
    if ((next?.projectId ?? null) !== previousId) {
      if (previousId !== null) leftProjects.add(previousId)
      // A failing hook must not stop the others, nor the layout reset (LW-217).
      for (const hook of [...changeHooks.values()]) {
        try {
          hook()
        } catch (e) {
          console.error('workspace: project change hook failed', e)
        }
      }
      layout.setRoot({ type: 'tabGroup', id: DEFAULT_GROUP_ID, tabs: [], activeTabId: null, syncGroupId: null })
    } else if (previous && next && previous.tree !== next.tree) {
      dropRemovedNodes(previous, next)
    }
  }

  /** Same project, new tree: drops what belongs to nodes that are gone (LW-188). */
  function dropRemovedNodes(previous: ProjectManifest, next: ProjectManifest): void {
    const kept = treeIds(next.tree)
    const removed = new Set([...treeIds(previous.tree)].filter((id) => !kept.has(id)))
    if (removed.size === 0) return
    for (const hook of [...removedHooks]) {
      try {
        hook(removed)
      } catch (e) {
        console.error('workspace: nodes-removed hook failed', e)
      }
    }
    for (const group of allGroups(layout.root)) {
      for (const tab of group.tabs) {
        if (tab.kind === 'node-editor' && removed.has(tab.targetId)) layout.close(group.id, tab.id)
      }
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

  /** The author's create, open or close worked: an error about the project before it is over. */
  function switched(next: ProjectManifest | null): void {
    setManifest(next)
    dismissError()
  }

  /** Asks Go for a folder and creates the project there, ready to write in its first chapter.
   *  Cancelling the dialog changes nothing. */
  function createProject(name: string, defaultLang = ''): Promise<void> {
    return exclusive(async () => {
      if (!(await mayLeaveProject())) return
      const m = await ProjectBridge.CreateProjectInteractive(name.trim(), defaultLang)
      if (!m) return
      switched(m)
      const first = firstChapter(m.tree)
      if (first) openChapter(first, true)
    })
  }

  /** Asks Go for a project folder and opens it. Cancelling the dialog changes nothing. */
  function openProject(): Promise<void> {
    return exclusive(async () => {
      if (!(await mayLeaveProject())) return
      // Before the call: its manifest event can arrive before its result.
      const previousId = manifest.value?.projectId
      const m = await ProjectBridge.OpenProjectInteractive()
      if (!m) return
      switched(m)
      // Still busy, so the editors take no input until their text is the one in the files.
      if (m.projectId === previousId) await reopened()
    })
  }

  /** Runs the onProjectReopened hooks and waits for them, at most REOPEN_WAIT_MS. */
  async function reopened(): Promise<void> {
    let timer: ReturnType<typeof setTimeout> | undefined
    const timeout = new Promise<void>((resolve) => {
      timer = setTimeout(resolve, REOPEN_WAIT_MS)
    })
    try {
      await Promise.race([Promise.all([...reopenedHooks.values()].map((hook) => hook())), timeout])
    } finally {
      clearTimeout(timer)
    }
  }

  /** Loads everything again after events may have been missed (a companion window, LW-104). */
  function refresh(): Promise<void> {
    return exclusive(async () => {
      setManifest(await ProjectBridge.GetActiveProject())
      await reopened()
    })
  }

  function closeProject(): Promise<void> {
    return exclusive(async () => {
      if (!(await mayLeaveProject())) return
      await ProjectBridge.CloseProject()
      switched(null)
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
    refresh,
    createNode,
    renameNode,
    moveNode,
    deleteNode,
    updateNodeMetadata,
    dismissError,
    onBeforeProjectSwitch,
    onProjectChange,
    onProjectReopened,
    onNodesRemoved,
  }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useWorkspaceStore, import.meta.hot))
