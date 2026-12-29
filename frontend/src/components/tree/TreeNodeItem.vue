<script setup lang="ts">
// One tree row plus its children (recursive). Keys: Enter opens/toggles, F2 renames, Delete
// arms/confirms the delete, Escape cancels. Drop zones: the thin strip above the row (before this
// node), the row itself (last child of this node) and the strip after the children list.
import { computed, inject, nextTick, ref, watch } from 'vue'
import type { NodeItem } from '../../types/manifest'
import { TREE_CONTEXT, type TreeContext } from './ProjectTree.vue'

const props = defineProps<{
  node: NodeItem
  parentId: string
  index: number
  depth: number
}>()

const injected = inject(TREE_CONTEXT, null)
if (!injected) throw new Error('TreeNodeItem must be rendered inside ProjectTree (no tree context provided)')
const ctx: TreeContext = injected

const expanded = computed<boolean>(() => !ctx.collapsed.value.has(props.node.id))
const hasChildren = computed<boolean>(() => props.node.children.length > 0)
const renaming = computed<boolean>(() => ctx.renamingId.value === props.node.id)
const confirmingDelete = computed<boolean>(() => ctx.pendingDeleteId.value === props.node.id)
const deletable = computed<boolean>(() => ctx.canDelete(props.node))
const dropInside = ref(false)
/** dragenter/dragleave fire for every child element the pointer crosses: count them, so the
 *  highlight only goes off when the pointer really leaves the row (LW-202). */
let dragDepth = 0

function onRowDragEnter(): void {
  if (ctx.dragId.value === null) return // a tab or a file: dropping it here does nothing (LW-301)
  dragDepth += 1
  dropInside.value = true
}

function onRowDragOver(): void {
  if (ctx.dragId.value !== null) dropInside.value = true
}

function onRowDragLeave(): void {
  dragDepth = Math.max(0, dragDepth - 1)
  if (dragDepth === 0) dropInside.value = false
}

function clearDropHighlight(): void {
  dragDepth = 0
  dropInside.value = false
}

// An engine can skip the last dragleave, and dragend reaches only the dragged row: every row
// starts from zero when the drag ends anywhere (LW-219).
watch(ctx.dragId, (id) => {
  if (id === null) clearDropHighlight()
})

const draft = ref('')
const input = ref<HTMLInputElement | null>(null)

watch(
  renaming,
  async (on) => {
    if (!on) return
    draft.value = props.node.title
    await nextTick()
    input.value?.focus()
    input.value?.select()
  },
  { immediate: true },
)

function onKey(e: KeyboardEvent): void {
  if (renaming.value) return
  switch (e.key) {
    case 'Enter':
      e.preventDefault()
      ctx.activate(props.node)
      break
    case 'F2':
      e.preventDefault()
      ctx.startRename(props.node.id)
      break
    case 'Delete':
      e.preventDefault()
      ctx.requestDelete(props.node)
      break
    case 'Escape':
      ctx.cancelDelete()
      break
    case 'ArrowRight':
      if (!expanded.value) ctx.toggle(props.node.id)
      break
    case 'ArrowLeft':
      if (expanded.value && hasChildren.value) ctx.toggle(props.node.id)
      break
  }
}

function onRenameKey(e: KeyboardEvent): void {
  if (e.key === 'Enter') {
    e.preventDefault()
    ctx.commitRename(props.node, draft.value)
  } else if (e.key === 'Escape') {
    e.preventDefault()
    ctx.cancelRename()
  }
}

function onRenameBlur(): void {
  if (renaming.value) ctx.commitRename(props.node, draft.value)
}

function onDragStart(e: DragEvent): void {
  ctx.dragStart(props.node.id)
  e.dataTransfer?.setData('text/plain', props.node.id)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}

function dropBefore(): void {
  ctx.drop(props.parentId, props.index)
}

function dropAsChild(): void {
  clearDropHighlight()
  ctx.drop(props.node.id, props.node.children.length)
}
</script>

<template>
  <li
    class="luz-tree-node"
    role="treeitem"
    :aria-expanded="hasChildren || !node.hasContent ? expanded : undefined"
    :aria-selected="false"
    :data-node-id="node.id"
  >
    <div
      class="luz-tree-node__drop-before"
      :class="{ 'luz-tree-node__drop-before--active': ctx.dragId.value !== null }"
      data-testid="luz-tree-drop-before"
      @dragover.prevent
      @drop.prevent="dropBefore"
    />
    <div
      class="luz-tree-node__row"
      :class="{
        'luz-tree-node__row--excluded': node.excludeFromDefaultBuild,
        'luz-tree-node__row--group': !node.hasContent,
        'luz-tree-node__row--drop': dropInside,
      }"
      :style="{ paddingLeft: `${8 + depth * 14}px` }"
      data-testid="luz-tree-row"
      tabindex="0"
      draggable="true"
      :title="node.excludeFromDefaultBuild ? 'Excluded from the default build' : undefined"
      @click="ctx.show(node)"
      @dblclick="ctx.activate(node)"
      @keydown="onKey"
      @dragstart="onDragStart"
      @dragend="clearDropHighlight(); ctx.dragEnd()"
      @dragenter.prevent="onRowDragEnter"
      @dragover.prevent="onRowDragOver"
      @dragleave="onRowDragLeave"
      @drop.prevent="dropAsChild"
    >
      <button
        class="luz-tree-node__twisty"
        type="button"
        tabindex="-1"
        data-testid="luz-tree-toggle"
        :aria-label="expanded ? 'Collapse' : 'Expand'"
        :style="{ visibility: hasChildren ? 'visible' : 'hidden' }"
        @click.stop="ctx.toggle(node.id)"
      >
        {{ expanded ? '▾' : '▸' }}
      </button>
      <span
        class="luz-tree-node__icon"
        aria-hidden="true"
      >{{ node.hasContent ? '📄' : '📁' }}</span>

      <input
        v-if="renaming"
        ref="input"
        v-model="draft"
        class="luz-tree-node__input"
        data-testid="luz-tree-rename-input"
        aria-label="Node title"
        @keydown.stop="onRenameKey"
        @blur="onRenameBlur"
        @click.stop
        @dblclick.stop
      >
      <span
        v-else
        class="luz-tree-node__title"
        data-testid="luz-tree-title"
      >{{ node.title }}</span>

      <span
        v-if="!renaming"
        class="luz-tree-node__actions"
      >
        <button
          type="button"
          tabindex="-1"
          data-testid="luz-tree-add-child"
          aria-label="Add child"
          title="Add child"
          @click.stop="ctx.addChild(node)"
        >+</button>
        <button
          type="button"
          tabindex="-1"
          data-testid="luz-tree-rename"
          aria-label="Rename"
          title="Rename (F2)"
          @click.stop="ctx.startRename(node.id)"
        >✎</button>
        <button
          type="button"
          tabindex="-1"
          data-testid="luz-tree-delete"
          :class="{ 'luz-tree-node__confirm': confirmingDelete }"
          :disabled="!deletable"
          :aria-label="confirmingDelete ? 'Confirm delete' : 'Delete'"
          :title="deletable ? (confirmingDelete ? 'Click again to delete' : 'Delete') : 'The last content node cannot be deleted'"
          @click.stop="ctx.requestDelete(node)"
          @blur="ctx.cancelDelete()"
        >{{ confirmingDelete ? 'Delete?' : '🗑' }}</button>
      </span>
    </div>

    <ul
      v-if="hasChildren && expanded"
      class="luz-tree-node__children"
      role="group"
    >
      <TreeNodeItem
        v-for="(child, i) in node.children"
        :key="child.id"
        :node="child"
        :parent-id="node.id"
        :index="i"
        :depth="depth + 1"
      />
      <li
        class="luz-tree-node__drop-end"
        data-testid="luz-tree-drop-end"
        role="none"
        @dragover.prevent
        @drop.prevent="ctx.drop(node.id, node.children.length)"
      />
    </ul>
  </li>
</template>

<style scoped>
.luz-tree-node__children {
  margin: 0;
  padding: 0;
  list-style: none;
}

.luz-tree-node__drop-before {
  height: 2px;
}

.luz-tree-node__drop-before--active {
  height: 6px;
}

.luz-tree-node__drop-before:hover,
.luz-tree-node__drop-end:hover {
  background: var(--luz-focus-ring);
}

.luz-tree-node__drop-end {
  height: 4px;
}

.luz-tree-node__row {
  display: flex;
  align-items: center;
  gap: 4px;
  min-height: 24px;
  padding-right: 4px;
  border-radius: 4px;
  cursor: default;
  user-select: none;
}

.luz-tree-node__row:hover,
.luz-tree-node__row:focus-within {
  background: var(--luz-bg-activity);
}

.luz-tree-node__row:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: -2px;
}

.luz-tree-node__row--excluded .luz-tree-node__title,
.luz-tree-node__row--excluded .luz-tree-node__icon {
  opacity: 0.45;
}

.luz-tree-node__row--group .luz-tree-node__title {
  font-weight: 600;
}

.luz-tree-node__row--drop {
  outline: 1px dashed var(--luz-focus-ring);
}

.luz-tree-node__twisty {
  width: 16px;
  border: 0;
  background: transparent;
  color: var(--luz-fg-muted);
  cursor: pointer;
}

.luz-tree-node__title {
  flex: 1 1 auto;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.luz-tree-node__input {
  flex: 1 1 auto;
  min-width: 0;
  padding: 1px 4px;
  border: 1px solid var(--luz-focus-ring);
  border-radius: 3px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  font: inherit;
}

.luz-tree-node__actions {
  display: none;
  gap: 2px;
}

.luz-tree-node__row:hover .luz-tree-node__actions,
.luz-tree-node__row:focus-within .luz-tree-node__actions {
  display: inline-flex;
}

.luz-tree-node__actions button {
  min-width: 20px;
  height: 20px;
  border: 0;
  border-radius: 3px;
  background: transparent;
  color: var(--luz-fg-muted);
  cursor: pointer;
}

.luz-tree-node__actions button:hover:not(:disabled) {
  color: var(--luz-fg);
}

.luz-tree-node__actions button:disabled {
  opacity: 0.35;
  cursor: default;
}

.luz-tree-node__confirm {
  color: var(--luz-danger) !important;
  font-weight: 600;
}
</style>
