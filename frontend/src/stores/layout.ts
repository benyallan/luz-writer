// Workspace layout store (Pinia setup store) — wraps the pure operations of layout/ops.ts.
// Contract (LW-086): useLayoutStore() exposes root, focusedGroupId, maximizedGroupId, split, open,
// close, move and resize. Every mutation replaces `root` with the tree returned by ops.ts, then
// repairs focusedGroupId / maximizedGroupId when their group no longer exists.
import { defineStore } from 'pinia'
import { ref, shallowRef } from 'vue'
import {
  allGroups,
  closeTab,
  findGroup,
  moveTab,
  nextGroupId,
  openTab,
  resize as resizeSplit,
  splitGroup,
  type SplitDirection,
  type SplitMode,
} from '../layout/ops'
import type { LayoutNode, TabGroupNode, WorkspaceTab } from '../layout/types'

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

  /** Replaces the whole tree (e.g. restored from .luz-workspace.json). */
  function setRoot(next: LayoutNode): void {
    maximizedGroupId.value = null
    commit(next)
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

  function resize(splitId: string, sizes: [number, number]): void {
    commit(resizeSplit(root.value, splitId, sizes))
  }

  /** Makes `tabId` the active tab of `groupId` and focuses the group. */
  function activate(groupId: string, tabId: string): void {
    const group = findGroup(root.value, groupId)
    if (!group || !group.tabs.some((t) => t.id === tabId)) return
    focusedGroupId.value = groupId
    if (group.activeTabId === tabId) return
    commit(replaceGroup(root.value, { ...group, activeTabId: tabId }))
  }

  /** Toggles the pinned flag of a tab. */
  function togglePin(groupId: string, tabId: string): void {
    const group = findGroup(root.value, groupId)
    if (!group || !group.tabs.some((t) => t.id === tabId)) return
    const tabs = group.tabs.map((t) => (t.id === tabId ? { ...t, pinned: !t.pinned } : t))
    commit(replaceGroup(root.value, { ...group, tabs }))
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
    resize,
    activate,
    togglePin,
    focus,
    focusNext,
    toggleMaximize,
  }
})

/** Replaces the group with the same id, keeping every other subtree by reference. */
function replaceGroup(node: LayoutNode, group: TabGroupNode): LayoutNode {
  if (node.type === 'tabGroup') return node.id === group.id ? group : node
  const first = replaceGroup(node.first, group)
  if (first !== node.first) return { ...node, first }
  const second = replaceGroup(node.second, group)
  if (second !== node.second) return { ...node, second }
  return node
}
