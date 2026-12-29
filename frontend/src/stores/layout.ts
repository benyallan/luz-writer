// Workspace layout store (Pinia setup store) — wraps the pure operations of layout/ops.ts.
// Contract (LW-086): useLayoutStore() exposes root, focusedGroupId, maximizedGroupId, split, open,
// close, move and resize. Every mutation replaces `root` with the tree returned by ops.ts, then
// repairs focusedGroupId / maximizedGroupId when their group no longer exists.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { ref, shallowRef } from 'vue'
import {
  activateTab,
  allGroups,
  closeTab,
  findGroup,
  moveTab,
  moveTabToEdge,
  nextGroupId,
  openTab,
  resize as resizeSplit,
  setSyncGroup as setSyncGroupOf,
  setTabPinned,
  splitGroup,
  type DropEdge,
  type SplitDirection,
  type SplitMode,
} from '../layout/ops'
import type { LayoutNode, WorkspaceTab } from '../layout/types'
import { validateLayout } from '../layout/validate'

export const DEFAULT_GROUP_ID = 'tabGroup-1'

function emptyLayout(): LayoutNode {
  return { type: 'tabGroup', id: DEFAULT_GROUP_ID, tabs: [], activeTabId: null, syncGroupId: null }
}

export const useLayoutStore = defineStore('layout', () => {
  // The tree is immutable (ops.ts never mutates), so a shallow ref is enough.
  const root = shallowRef<LayoutNode>(emptyLayout())
  const focusedGroupId = ref<string>(DEFAULT_GROUP_ID)
  const maximizedGroupId = ref<string | null>(null)

  function commit(next: LayoutNode): void {
    if (next === root.value) return
    root.value = next
    if (!findGroup(next, focusedGroupId.value)) {
      focusedGroupId.value = allGroups(next)[0]?.id ?? DEFAULT_GROUP_ID
    }
    if (maximizedGroupId.value !== null && !findGroup(next, maximizedGroupId.value)) {
      maximizedGroupId.value = null
    }
  }

  /**
   * Replaces the whole tree (e.g. restored from .luz-workspace.json). The input is repaired by
   * validateLayout first (unique ids, sane sizes and activeTabId), so it may be untrusted JSON.
   */
  function setRoot(next: unknown): void {
    maximizedGroupId.value = null
    commit(validateLayout(next))
  }

  /** Splits `groupId`, moving or duplicating `tabId` into the new group, which gets focus. */
  function split(groupId: string, direction: SplitDirection, tabId: string, mode: SplitMode): void {
    const before = new Set(allGroups(root.value).map((g) => g.id))
    commit(splitGroup(root.value, groupId, direction, tabId, mode))
    const created = allGroups(root.value).find((g) => !before.has(g.id))
    if (created) focusedGroupId.value = created.id
  }

  /** Opens `tab` in `groupId` (default: the focused group) and focuses that group. */
  function open(tab: WorkspaceTab, groupId: string = focusedGroupId.value): void {
    const target = findGroup(root.value, groupId) ? groupId : (allGroups(root.value)[0]?.id ?? groupId)
    commit(openTab(root.value, target, tab))
    focusedGroupId.value = target
  }

  function close(groupId: string, tabId: string): void {
    commit(closeTab(root.value, groupId, tabId))
  }

  /** Moves a tab to `index` of `toGroup` (reorders within one group); `toGroup` gets focus. */
  function move(fromGroup: string, toGroup: string, tabId: string, index: number): void {
    commit(moveTab(root.value, fromGroup, toGroup, tabId, index))
    if (findGroup(root.value, toGroup)) focusedGroupId.value = toGroup
  }

  /** Moves a tab into a new group on `edge` of `toGroup` (drag to an edge); the new group gets focus. */
  function moveToEdge(fromGroup: string, toGroup: string, tabId: string, edge: DropEdge): void {
    const before = new Set(allGroups(root.value).map((g) => g.id))
    commit(moveTabToEdge(root.value, fromGroup, toGroup, tabId, edge))
    const created = allGroups(root.value).find((g) => !before.has(g.id))
    if (created) focusedGroupId.value = created.id
  }

  function resize(splitId: string, sizes: [number, number]): void {
    commit(resizeSplit(root.value, splitId, sizes))
  }

  /** Makes `tabId` the active tab of `groupId` and focuses the group. */
  function activate(groupId: string, tabId: string): void {
    const group = findGroup(root.value, groupId)
    if (!group || !group.tabs.some((t) => t.id === tabId)) return
    focusedGroupId.value = groupId
    commit(activateTab(root.value, groupId, tabId))
  }

  /** Toggles the pinned flag of a tab. */
  function togglePin(groupId: string, tabId: string): void {
    const tab = findGroup(root.value, groupId)?.tabs.find((t) => t.id === tabId)
    if (!tab) return
    commit(setTabPinned(root.value, groupId, tabId, !tab.pinned))
  }

  /** Puts a group into a sync group, or out of it with null. */
  function setSyncGroup(groupId: string, syncGroupId: string | null): void {
    commit(setSyncGroupOf(root.value, groupId, syncGroupId))
  }

  function focus(groupId: string): void {
    if (findGroup(root.value, groupId)) focusedGroupId.value = groupId
  }

  /** Focuses the next group in DFS order (keyboard cycle), keeping maximize on the new group. */
  function focusNext(): void {
    focusedGroupId.value = nextGroupId(root.value, focusedGroupId.value)
    if (maximizedGroupId.value !== null) maximizedGroupId.value = focusedGroupId.value
  }

  /** Maximizes `groupId` to the whole workspace, or restores the layout if it is maximized. */
  function toggleMaximize(groupId: string = focusedGroupId.value): void {
    if (!findGroup(root.value, groupId)) return
    maximizedGroupId.value = maximizedGroupId.value === groupId ? null : groupId
    focusedGroupId.value = groupId
  }

  return {
    root,
    focusedGroupId,
    maximizedGroupId,
    setRoot,
    split,
    open,
    close,
    move,
    moveToEdge,
    resize,
    activate,
    togglePin,
    setSyncGroup,
    focus,
    focusNext,
    toggleMaximize,
  }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useLayoutStore, import.meta.hot))
