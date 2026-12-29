// Pure, immutable operations over the workspace layout tree (01-workspace.min.md §LAYOUT L1).
// Rules shared by every operation:
// - inputs are never mutated; untouched subtrees are reused by reference (structural sharing);
// - an operation that cannot apply (unknown group/split/tab id, invalid sizes) returns `root` itself;
// - the tree always keeps at least one TabGroupNode, so the root is never empty.

import type { LayoutNode, SplitPaneNode, TabGroupNode, WorkspaceTab } from './types'

export type SplitDirection = SplitPaneNode['direction']
export type SplitMode = 'move' | 'duplicate'

/** Kind of id an operation needs to mint. */
export type LayoutIdKind = 'split' | 'tabGroup' | 'tab'

/**
 * Mints a new id that must not be in `taken` (every split, group and tab id already in the tree,
 * plus ids minted earlier in the same operation).
 */
export type LayoutIdGenerator = (kind: LayoutIdKind, taken: ReadonlySet<string>) => string

/** Deterministic default: `<kind>-<n>` with the lowest n not already taken. */
export const defaultLayoutIdGenerator: LayoutIdGenerator = (kind, taken) => {
  let n = 1
  while (taken.has(`${kind}-${n}`)) n++
  return `${kind}-${n}`
}

const MIN_SIZE_BP = 1000 // 10.00 %
const MAX_SIZE_BP = 9000 // 90.00 %
const TOTAL_BP = 10000 // 100.00 %

// ---------------------------------------------------------------------------
// Queries
// ---------------------------------------------------------------------------

/** Tab groups in depth-first order (`first` before `second`). Never empty. */
export function allGroups(root: LayoutNode): TabGroupNode[] {
  if (root.type === 'tabGroup') return [root]
  return [...allGroups(root.first), ...allGroups(root.second)]
}

export function findGroup(root: LayoutNode, id: string): TabGroupNode | null {
  if (root.type === 'tabGroup') return root.id === id ? root : null
  return findGroup(root.first, id) ?? findGroup(root.second, id)
}

/**
 * Next group in the keyboard cycle (DFS order, wrapping around).
 * Unknown `currentId` yields the first group.
 */
export function nextGroupId(root: LayoutNode, currentId: string): string {
  const groups = allGroups(root)
  const index = groups.findIndex((g) => g.id === currentId)
  const next = index < 0 ? groups[0] : groups[(index + 1) % groups.length]
  // allGroups never returns an empty list; the fallback only satisfies the type checker.
  return next?.id ?? currentId
}

// ---------------------------------------------------------------------------
// Mutations (return a new tree)
// ---------------------------------------------------------------------------

/**
 * Splits `groupId` in `direction`: the group becomes the `first` child of a new 50/50 split and a
 * new group holding the tab becomes the `second` child.
 * - `move`: the tab leaves the source group (no-op when it is the group's only tab).
 * - `duplicate`: the source group is untouched; the new group gets a copy of the tab with a new id.
 */
export function splitGroup(
  root: LayoutNode,
  groupId: string,
  direction: SplitDirection,
  tabId: string,
  mode: SplitMode,
  newId: LayoutIdGenerator = defaultLayoutIdGenerator,
): LayoutNode {
  const group = findGroup(root, groupId)
  if (!group) return root
  const index = group.tabs.findIndex((t) => t.id === tabId)
  const tab = group.tabs[index]
  if (!tab) return root
  if (mode === 'move' && group.tabs.length === 1) return root

  const mint = idMinter(root, newId)
  const splitId = mint('split')
  const newGroupId = mint('tabGroup')
  const newTab: WorkspaceTab = mode === 'duplicate' ? { ...tab, id: mint('tab') } : tab

  const source = mode === 'move' ? removeTabAt(group, index) : group
  const created: TabGroupNode = {
    type: 'tabGroup',
    id: newGroupId,
    tabs: [newTab],
    activeTabId: newTab.id,
    syncGroupId: null,
  }
  const split: SplitPaneNode = {
    type: 'split',
    id: splitId,
    direction,
    sizes: [50, 50],
    first: source,
    second: created,
  }
  return updateNode(root, groupId, () => split)
}

/**
 * Closes a tab. When the active tab closes, its right neighbour (else its left one) becomes active.
 * A group left empty is removed and its parent split collapses into the sibling; the root group is
 * kept (with no tabs) so the tree is never empty.
 */
export function closeTab(root: LayoutNode, groupId: string, tabId: string): LayoutNode {
  const group = findGroup(root, groupId)
  if (!group) return root
  const index = group.tabs.findIndex((t) => t.id === tabId)
  if (index < 0) return root

  const next = removeTabAt(group, index)
  if (next.tabs.length === 0 && root.id !== groupId) {
    return updateNode(root, groupId, () => null)
  }
  return updateNode(root, groupId, () => next)
}

/**
 * Opens `tab` in `groupId` (appended) and activates it. If the group already holds a tab with the
 * same kind and targetId, that tab is activated instead and nothing is added.
 * Throws when `tab.id` is already used by another tab in the tree.
 */
export function openTab(root: LayoutNode, groupId: string, tab: WorkspaceTab): LayoutNode {
  const group = findGroup(root, groupId)
  if (!group) return root

  const existing = findSameTarget(group, tab)
  if (existing) {
    if (group.activeTabId === existing.id) return root
    return updateNode(root, groupId, () => ({ ...group, activeTabId: existing.id }))
  }
  if (collectIds(root).has(tab.id)) {
    throw new Error(`layout: id "${tab.id}" already exists in the tree`)
  }
  return updateNode(root, groupId, () => ({
    ...group,
    tabs: [...group.tabs, { ...tab }],
    activeTabId: tab.id,
  }))
}

/**
 * Moves a tab to `index` (clamped) of `toGroup` and activates it there.
 * Within one group this reorders. Across groups, if `toGroup` already holds a tab with the same
 * kind and targetId, the moved tab is dropped and the existing one is activated. A source group
 * left empty collapses its split.
 */
export function moveTab(
  root: LayoutNode,
  fromGroup: string,
  toGroup: string,
  tabId: string,
  index: number,
): LayoutNode {
  const source = findGroup(root, fromGroup)
  const target = findGroup(root, toGroup)
  if (!source || !target) return root
  const fromIndex = source.tabs.findIndex((t) => t.id === tabId)
  const tab = source.tabs[fromIndex]
  if (!tab) return root

  if (fromGroup === toGroup) {
    const rest = source.tabs.filter((t) => t.id !== tabId)
    const toIndex = clampIndex(index, rest.length)
    if (toIndex === fromIndex && source.activeTabId === tabId) return root
    return updateNode(root, fromGroup, () => ({
      ...source,
      tabs: insertAt(rest, toIndex, tab),
      activeTabId: tabId,
    }))
  }

  const duplicate = findSameTarget(target, tab)
  const nextTarget: TabGroupNode = duplicate
    ? { ...target, activeTabId: duplicate.id }
    : {
        ...target,
        tabs: insertAt(target.tabs, clampIndex(index, target.tabs.length), tab),
        activeTabId: tab.id,
      }
  const nextSource = removeTabAt(source, fromIndex)

  const withTarget = updateNode(root, toGroup, () => nextTarget)
  // The target group survives, so the source group is never the root here.
  return updateNode(withTarget, fromGroup, () => (nextSource.tabs.length === 0 ? null : nextSource))
}

/** Makes `tabId` the active tab of `groupId`. Returns `root` when it already is, or ids are unknown. */
export function activateTab(root: LayoutNode, groupId: string, tabId: string): LayoutNode {
  const group = findGroup(root, groupId)
  if (!group || group.activeTabId === tabId || !group.tabs.some((t) => t.id === tabId)) return root
  return updateNode(root, groupId, () => ({ ...group, activeTabId: tabId }))
}

/** Sets the pinned flag of a tab. Returns `root` when it is already `pinned`, or ids are unknown. */
export function setTabPinned(root: LayoutNode, groupId: string, tabId: string, pinned: boolean): LayoutNode {
  const group = findGroup(root, groupId)
  const tab = group?.tabs.find((t) => t.id === tabId)
  if (!group || !tab || tab.pinned === pinned) return root
  const tabs = group.tabs.map((t) => (t.id === tabId ? { ...t, pinned } : t))
  return updateNode(root, groupId, () => ({ ...group, tabs }))
}

/** Puts a group into a sync group (LW-097), or out of it with null. Returns `root` when nothing changes. */
export function setSyncGroup(root: LayoutNode, groupId: string, syncGroupId: string | null): LayoutNode {
  const group = findGroup(root, groupId)
  if (!group || group.syncGroupId === syncGroupId) return root
  return updateNode(root, groupId, () => ({ ...group, syncGroupId }))
}

/** Edge of a tab group a tab can be dropped on. */
export type DropEdge = 'left' | 'right' | 'top' | 'bottom'

/** Share of a group's width/height, from each edge, that counts as that edge's drop zone. */
export const EDGE_ZONE = 0.25

/**
 * Edge drop zone under the point (x, y) in `rect`: the nearest edge when the point lies within
 * EDGE_ZONE of it (relative to the group's size), else null (the centre: append to the group).
 * An empty rect (no layout, e.g. jsdom) or a point outside it yields null.
 */
export function dropEdgeAt(
  rect: { left: number; top: number; width: number; height: number },
  x: number,
  y: number,
): DropEdge | null {
  if (rect.width <= 0 || rect.height <= 0) return null
  const fx = (x - rect.left) / rect.width
  const fy = (y - rect.top) / rect.height
  if (fx < 0 || fx > 1 || fy < 0 || fy > 1) return null
  const candidates: Array<[DropEdge, number]> = [
    ['left', fx],
    ['right', 1 - fx],
    ['top', fy],
    ['bottom', 1 - fy],
  ]
  let best: [DropEdge, number] | null = null
  for (const c of candidates) {
    if (c[1] < EDGE_ZONE && (best === null || c[1] < best[1])) best = c
  }
  return best?.[0] ?? null
}

/**
 * Moves `tabId` from `fromGroup` into a new group beside `toGroup`, on `edge`: left/right split
 * side-by-side, top/bottom stack; the new group is `first` for left/top and `second` for
 * right/bottom, sized 50/50. A source group left empty collapses its split.
 * Returns `root` when ids are unknown, or when the tab is the only tab of `toGroup` itself
 * (splitting a group with its own last tab would leave it empty).
 */
export function moveTabToEdge(
  root: LayoutNode,
  fromGroup: string,
  toGroup: string,
  tabId: string,
  edge: DropEdge,
  newId: LayoutIdGenerator = defaultLayoutIdGenerator,
): LayoutNode {
  const source = findGroup(root, fromGroup)
  if (!source || !findGroup(root, toGroup)) return root
  const fromIndex = source.tabs.findIndex((t) => t.id === tabId)
  const tab = source.tabs[fromIndex]
  if (!tab) return root
  if (fromGroup === toGroup && source.tabs.length === 1) return root

  const mint = idMinter(root, newId)
  const splitId = mint('split')
  const created: TabGroupNode = {
    type: 'tabGroup',
    id: mint('tabGroup'),
    tabs: [tab],
    activeTabId: tab.id,
    syncGroupId: null,
  }
  const nextSource = removeTabAt(source, fromIndex)
  // Across groups the target survives, so the source group is never the root here.
  const withoutTab = updateNode(root, fromGroup, () =>
    nextSource.tabs.length === 0 && fromGroup !== toGroup ? null : nextSource,
  )
  const target = findGroup(withoutTab, toGroup)
  if (!target) return root
  const before = edge === 'left' || edge === 'top'
  const split: SplitPaneNode = {
    type: 'split',
    id: splitId,
    direction: edge === 'left' || edge === 'right' ? 'horizontal' : 'vertical',
    sizes: [50, 50],
    first: before ? created : target,
    second: before ? target : created,
  }
  return updateNode(withoutTab, toGroup, () => split)
}

/**
 * Sets a split's sizes. Values are normalised to percentages of their sum, rounded to 0.01,
 * clamped to 10..90 for the first pane, and the second pane takes the remainder (sum is exactly 100).
 * Negative, non-finite or all-zero sizes are ignored.
 */
export function resize(root: LayoutNode, splitId: string, sizes: [number, number]): LayoutNode {
  const split = findSplit(root, splitId)
  if (!split) return root
  const normalized = normalizeSizes(sizes)
  if (!normalized) return root
  if (normalized[0] === split.sizes[0] && normalized[1] === split.sizes[1]) return root
  return updateNode(root, splitId, () => ({ ...split, sizes: normalized }))
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

function findSplit(root: LayoutNode, id: string): SplitPaneNode | null {
  if (root.type === 'tabGroup') return null
  if (root.id === id) return root
  return findSplit(root.first, id) ?? findSplit(root.second, id)
}

/**
 * Replaces the node `id` with `fn(node)`. Returning null removes the node and collapses its parent
 * split into the sibling. Unchanged subtrees keep their identity; if `id` is not found (or the
 * root itself would be removed) `root` is returned.
 */
function updateNode(
  root: LayoutNode,
  id: string,
  fn: (node: LayoutNode) => LayoutNode | null,
): LayoutNode {
  return replaceIn(root, id, fn) ?? root
}

function replaceIn(
  node: LayoutNode,
  id: string,
  fn: (node: LayoutNode) => LayoutNode | null,
): LayoutNode | null {
  if (node.id === id) return fn(node)
  if (node.type === 'tabGroup') return node

  const first = replaceIn(node.first, id, fn)
  if (first !== node.first) return first === null ? node.second : { ...node, first }
  const second = replaceIn(node.second, id, fn)
  if (second !== node.second) return second === null ? node.first : { ...node, second }
  return node
}

function removeTabAt(group: TabGroupNode, index: number): TabGroupNode {
  const removed = group.tabs[index]
  const tabs = group.tabs.filter((_, i) => i !== index)
  const activeTabId =
    removed && group.activeTabId === removed.id
      ? (tabs[Math.min(index, tabs.length - 1)]?.id ?? null)
      : group.activeTabId
  return { ...group, tabs, activeTabId }
}

function findSameTarget(group: TabGroupNode, tab: WorkspaceTab): WorkspaceTab | undefined {
  return group.tabs.find((t) => t.kind === tab.kind && t.targetId === tab.targetId)
}

function insertAt<T>(items: readonly T[], index: number, item: T): T[] {
  return [...items.slice(0, index), item, ...items.slice(index)]
}

function clampIndex(index: number, max: number): number {
  if (Number.isNaN(index)) return max
  return Math.min(max, Math.max(0, Math.trunc(index)))
}

/**
 * Normalises two pane sizes to percentages of their sum, rounded to 0.01, with the first pane
 * clamped to 10..90 and the second taking the remainder (sum exactly 100). Negative, non-finite or
 * all-zero sizes give null.
 */
export function normalizeSizes([a, b]: [number, number]): [number, number] | null {
  if (!Number.isFinite(a) || !Number.isFinite(b) || a < 0 || b < 0 || a + b <= 0) return null
  const firstBp = Math.min(MAX_SIZE_BP, Math.max(MIN_SIZE_BP, Math.round((a / (a + b)) * TOTAL_BP)))
  // Integer basis points keep the two halves summing to exactly 100.
  return [firstBp / 100, (TOTAL_BP - firstBp) / 100]
}

function collectIds(root: LayoutNode, into: Set<string> = new Set()): Set<string> {
  into.add(root.id)
  if (root.type === 'tabGroup') {
    for (const tab of root.tabs) into.add(tab.id)
  } else {
    collectIds(root.first, into)
    collectIds(root.second, into)
  }
  return into
}

function idMinter(root: LayoutNode, newId: LayoutIdGenerator): (kind: LayoutIdKind) => string {
  const taken = collectIds(root)
  return (kind) => {
    const id = newId(kind, taken)
    if (taken.has(id)) throw new Error(`layout: id "${id}" already exists in the tree`)
    taken.add(id)
    return id
  }
}
