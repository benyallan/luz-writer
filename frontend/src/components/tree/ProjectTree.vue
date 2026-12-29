<script lang="ts">
// Pure tree helpers, exported for tests.
import type { InjectionKey, Ref } from 'vue'
import type { NodeItem } from '../../types/manifest'

export interface NodeLocation {
  node: NodeItem
  parentId: string
  index: number
}

/** Finds a node and where it sits ("" = root). */
export function locate(tree: NodeItem[], id: string, parentId = ''): NodeLocation | null {
  for (const [index, node] of tree.entries()) {
    if (node.id === id) return { node, parentId, index }
    const found = locate(node.children, id, node.id)
    if (found) return found
  }
  return null
}

/** Number of content nodes (hasContent) in a list of subtrees. */
export function countContent(nodes: NodeItem[]): number {
  return nodes.reduce((n, node) => n + (node.hasContent ? 1 : 0) + countContent(node.children), 0)
}

/** True when `id` is `ancestorId` or lies in its subtree. */
export function isInSubtree(tree: NodeItem[], ancestorId: string, id: string): boolean {
  const anc = locate(tree, ancestorId)
  if (!anc) return false
  return anc.node.id === id || locate(anc.node.children, id) !== null
}

/**
 * Turns "drop dragId at slot `index` of parentId's children (as displayed, before removal)" into
 * the MoveNode arguments, whose index counts the children after the node is taken out (Go
 * Service.MoveNode). Returns null for a no-op or an invalid move (into its own subtree).
 */
export function resolveMove(
  tree: NodeItem[],
  dragId: string,
  parentId: string,
  index: number,
): { parentId: string; index: number } | null {
  const from = locate(tree, dragId)
  if (!from) return null
  if (parentId !== '' && isInSubtree(tree, dragId, parentId)) return null
  let target = index
  if (from.parentId === parentId && from.index < index) target -= 1
  if (from.parentId === parentId && from.index === target) return null
  return { parentId, index: target }
}

/** State and actions ProjectTree shares with every TreeNodeItem. */
export interface TreeContext {
  collapsed: Ref<ReadonlySet<string>>
  renamingId: Ref<string | null>
  pendingDeleteId: Ref<string | null>
  dragId: Ref<string | null>
  toggle(id: string): void
  /** Opens a chapter with the cursor in its text, or toggles a group. */
  activate(node: NodeItem): void
  /** Opens a chapter; the focus stays in the tree. */
  show(node: NodeItem): void
  startRename(id: string): void
  commitRename(node: NodeItem, title: string): void
  cancelRename(): void
  canDelete(node: NodeItem): boolean
  requestDelete(node: NodeItem): void
  cancelDelete(): void
  addChild(parent: NodeItem): void
  dragStart(id: string): void
  dragEnd(): void
  drop(parentId: string, index: number): void
}

export const TREE_CONTEXT: InjectionKey<TreeContext> = Symbol('luz-project-tree')
</script>

<script setup lang="ts">
// Project tree panel (LW-088): the manifest tree in children order. Content nodes open in the
// focused tab group with one click, and take the cursor with a double click or Enter (LW-334);
// logical groups only expand and collapse. Create,
// rename, delete and drag-to-move go through useWorkspaceStore; the new tree comes back on
// project:manifest-updated. G-04: there is no hasContent toggle.
import { computed, provide, ref, shallowRef } from 'vue'
import { useWorkspaceStore } from '../../stores/workspace'
import { openChapter } from '../../layout/openChapter'
import TreeNodeItem from './TreeNodeItem.vue'

const workspace = useWorkspaceStore()

const tree = computed<NodeItem[]>(() => workspace.manifest?.tree ?? [])
const totalContent = computed<number>(() => countContent(tree.value))

const collapsed = shallowRef<ReadonlySet<string>>(new Set())
const renamingId = ref<string | null>(null)
const pendingDeleteId = ref<string | null>(null)
const dragId = ref<string | null>(null)

function toggle(id: string): void {
  const next = new Set(collapsed.value)
  if (next.has(id)) next.delete(id)
  else next.add(id)
  collapsed.value = next
}

function activate(node: NodeItem): void {
  if (!node.hasContent) {
    toggle(node.id)
    return
  }
  openChapter(node, true)
}

function show(node: NodeItem): void {
  if (node.hasContent) openChapter(node)
}

function startRename(id: string): void {
  pendingDeleteId.value = null
  renamingId.value = id
}

function commitRename(node: NodeItem, title: string): void {
  renamingId.value = null
  const t = title.trim()
  if (t === '' || t === node.title) return
  void workspace.renameNode(node.id, t)
}

function cancelRename(): void {
  renamingId.value = null
}

/** A delete may not remove every content node (Go guards it too: ERR_LAST_NODE_PROTECTED). */
function canDelete(node: NodeItem): boolean {
  const removed = (node.hasContent ? 1 : 0) + countContent(node.children)
  return totalContent.value - removed > 0
}

/** First call arms the delete; a second call on the same node confirms it. */
function requestDelete(node: NodeItem): void {
  if (!canDelete(node)) return
  if (pendingDeleteId.value !== node.id) {
    pendingDeleteId.value = node.id
    return
  }
  pendingDeleteId.value = null
  void workspace.deleteNode(node.id)
}

function cancelDelete(): void {
  pendingDeleteId.value = null
}

async function create(parentId: string, title: string, role: string, hasContent: boolean): Promise<void> {
  const node = await workspace.createNode({ parentId, title, role, hasContent })
  if (!node) return
  if (parentId !== '' && collapsed.value.has(parentId)) toggle(parentId)
  renamingId.value = node.id
}

function addChild(parent: NodeItem): void {
  void create(parent.id, 'Untitled', 'section', true)
}

function dragStart(id: string): void {
  dragId.value = id
}

function dragEnd(): void {
  dragId.value = null
}

function drop(parentId: string, index: number): void {
  const id = dragId.value
  dragId.value = null
  if (!id) return
  const move = resolveMove(tree.value, id, parentId, index)
  if (move) void workspace.moveNode(id, move.parentId, move.index)
}

provide(TREE_CONTEXT, {
  collapsed,
  renamingId,
  pendingDeleteId,
  dragId,
  toggle,
  activate,
  show,
  startRename,
  commitRename,
  cancelRename,
  canDelete,
  requestDelete,
  cancelDelete,
  addChild,
  dragStart,
  dragEnd,
  drop,
})
</script>

<template>
  <nav
    class="luz-tree"
    data-testid="luz-tree"
    aria-label="Project tree"
  >
    <header class="luz-tree__header">
      <span
        class="luz-tree__project"
        :title="workspace.manifest?.title"
      >{{ workspace.manifest?.title }}</span>
      <button
        class="luz-tree__add"
        type="button"
        data-testid="luz-tree-new-chapter"
        aria-label="New chapter"
        title="New chapter"
        @click="create('', 'Untitled', 'chapter', true)"
      >
        +
      </button>
      <button
        class="luz-tree__add"
        type="button"
        data-testid="luz-tree-new-group"
        aria-label="New group"
        title="New group"
        @click="create('', 'New group', '', false)"
      >
        ⊞
      </button>
    </header>

    <ul
      class="luz-tree__list"
      role="tree"
      aria-label="Nodes"
    >
      <TreeNodeItem
        v-for="(node, i) in tree"
        :key="node.id"
        :node="node"
        parent-id=""
        :index="i"
        :depth="0"
      />
      <li
        class="luz-tree__drop-end"
        :class="{ 'luz-tree__drop-end--active': dragId !== null }"
        data-testid="luz-tree-drop-end"
        role="none"
        @dragover.prevent
        @drop.prevent="drop('', tree.length)"
      />
    </ul>
  </nav>
</template>

<style scoped>
.luz-tree {
  display: flex;
  flex-direction: column;
  height: 100%;
  font-size: 13px;
}

.luz-tree__header {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 8px 8px 6px 12px;
  border-bottom: 1px solid var(--luz-border);
}

.luz-tree__project {
  flex: 1 1 auto;
  overflow: hidden;
  font-weight: 600;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.luz-tree__add {
  width: 24px;
  height: 24px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--luz-fg-muted);
  cursor: pointer;
}

.luz-tree__add:hover {
  color: var(--luz-fg);
}

.luz-tree__add:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
}

.luz-tree__list {
  flex: 1 1 auto;
  margin: 0;
  padding: 4px 0;
  list-style: none;
  overflow: auto;
}

.luz-tree__drop-end {
  min-height: 24px;
}

.luz-tree__drop-end--active {
  min-height: 48px;
}
</style>
