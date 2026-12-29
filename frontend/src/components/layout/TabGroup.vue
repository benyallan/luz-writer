<script lang="ts">
import { shallowRef } from 'vue'

/** The group of the tab being dragged, for every TabGroup: a dragover cannot read the drag payload
 *  (LW-231). Null when no tab of this window is dragged. */
const draggedFrom = shallowRef<string | null>(null)
</script>

<script setup lang="ts">
// A leaf of the layout tree: tab strip + the active tab's content.
// - Tabs are dragged between groups with HTML5 drag-and-drop (payload type TAB_DRAG_TYPE);
//   dropping on a tab inserts before it, dropping on the strip's free space or the body's centre
//   appends, and dropping near an edge of the body (EDGE_ZONE) moves the tab into a new group on
//   that side (LW-191); a highlight shows the zone while dragging.
// - Each tab has a Reka UI context menu: Split right / Split down (move or duplicate), Move to new
//   window (LW-104, main window only), Pin, Close.
// - The active tab's kind is resolved in tabRegistry; an unknown kind renders a placeholder.
import { computed, inject, ref, watch } from 'vue'
import {
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuPortal,
  ContextMenuRoot,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from 'reka-ui'
import { dropEdgeAt, type DropEdge, type SplitDirection, type SplitMode } from '../../layout/ops'
import type { TabGroupNode, WorkspaceTab } from '../../layout/types'
import { useLayoutStore } from '../../stores/layout'
import SyncGroupMenu from './SyncGroupMenu.vue'
import { POP_OUT, resolveTabKind } from './tabRegistry'

const props = defineProps<{ group: TabGroupNode }>()

const store = useLayoutStore()
const popOut = inject(POP_OUT, null)

/** MIME type of the drag payload: JSON {groupId, tabId}. */
const TAB_DRAG_TYPE = 'application/x-luz-tab'

interface DragPayload {
  groupId: string
  tabId: string
}

const activeTab = computed<WorkspaceTab | null>(
  () => props.group.tabs.find((t) => t.id === props.group.activeTabId) ?? null,
)
const activeComponent = computed(() => (activeTab.value ? resolveTabKind(activeTab.value.kind) : null))
const isFocused = computed<boolean>(() => store.focusedGroupId === props.group.id)
const isMaximized = computed<boolean>(() => store.maximizedGroupId === props.group.id)

const splitItems: ReadonlyArray<{ label: string; direction: SplitDirection; mode: SplitMode }> = [
  { label: 'Split right', direction: 'horizontal', mode: 'move' },
  { label: 'Split down', direction: 'vertical', mode: 'move' },
  { label: 'Split right (duplicate)', direction: 'horizontal', mode: 'duplicate' },
  { label: 'Split down (duplicate)', direction: 'vertical', mode: 'duplicate' },
]

function onSplit(tab: WorkspaceTab, direction: SplitDirection, mode: SplitMode): void {
  store.split(props.group.id, direction, tab.id, mode)
}

function onDragStart(event: DragEvent, tab: WorkspaceTab): void {
  const dt = event.dataTransfer
  if (!dt) return
  const payload: DragPayload = { groupId: props.group.id, tabId: tab.id }
  dt.setData(TAB_DRAG_TYPE, JSON.stringify(payload))
  dt.effectAllowed = 'move'
  draggedFrom.value = props.group.id
}

function onDragEnd(): void {
  draggedFrom.value = null
}

function isTabDrag(event: DragEvent): boolean {
  return Array.from(event.dataTransfer?.types ?? []).includes(TAB_DRAG_TYPE)
}

function onDragOver(event: DragEvent): void {
  if (!isTabDrag(event)) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
}

function readPayload(event: DragEvent): DragPayload | null {
  const raw = event.dataTransfer?.getData(TAB_DRAG_TYPE)
  if (!raw) return null
  try {
    const value: unknown = JSON.parse(raw)
    if (
      typeof value === 'object' &&
      value !== null &&
      typeof (value as DragPayload).groupId === 'string' &&
      typeof (value as DragPayload).tabId === 'string'
    ) {
      return value as DragPayload
    }
  } catch {
    // Foreign or malformed payload: ignore the drop.
  }
  return null
}

/** Edge zone under the pointer while a tab is dragged over the body; null = centre / none. */
const dropEdge = ref<DropEdge | null>(null)

// An engine can skip the last dragleave: no highlight outlives the drag.
watch(draggedFrom, (from) => {
  if (from === null) dropEdge.value = null
})

function edgeFor(event: DragEvent): DropEdge | null {
  const el = event.currentTarget
  if (!(el instanceof HTMLElement)) return null
  return dropEdgeAt(el.getBoundingClientRect(), event.clientX, event.clientY)
}

/** A group's only tab dropped on an edge of its own group changes nothing (moveTabToEdge). */
const edgeDropIsNoop = computed<boolean>(() => draggedFrom.value === props.group.id && props.group.tabs.length === 1)

function onBodyDragOver(event: DragEvent): void {
  if (!isTabDrag(event)) return
  onDragOver(event)
  dropEdge.value = edgeDropIsNoop.value ? null : edgeFor(event)
}

function onBodyDragLeave(event: DragEvent): void {
  const el = event.currentTarget
  if (el instanceof HTMLElement && event.relatedTarget instanceof Node && el.contains(event.relatedTarget)) return
  dropEdge.value = null
}

function onBodyDrop(event: DragEvent): void {
  const edge = edgeFor(event)
  dropEdge.value = null
  draggedFrom.value = null
  if (edge === null) {
    onDrop(event, null)
    return
  }
  const payload = readPayload(event)
  if (!payload) return
  event.preventDefault()
  event.stopPropagation()
  store.moveToEdge(payload.groupId, props.group.id, payload.tabId, edge)
}

/** Drop handler; `beforeTabId` null appends at the end of this group. */
function onDrop(event: DragEvent, beforeTabId: string | null): void {
  draggedFrom.value = null
  const payload = readPayload(event)
  if (!payload) return
  event.preventDefault()
  event.stopPropagation()
  let index = beforeTabId === null ? props.group.tabs.length : props.group.tabs.findIndex((t) => t.id === beforeTabId)
  if (index < 0) index = props.group.tabs.length
  if (payload.groupId === props.group.id) {
    // moveTab indexes the list without the dragged tab.
    const from = props.group.tabs.findIndex((t) => t.id === payload.tabId)
    if (from >= 0 && from < index) index--
  }
  store.move(payload.groupId, props.group.id, payload.tabId, index)
}
</script>

<template>
  <section
    class="luz-tabgroup"
    :class="{ 'luz-tabgroup--focused': isFocused }"
    :data-group-id="group.id"
    data-testid="luz-tabgroup"
    @mousedown="store.focus(group.id)"
    @keyup.tab="store.focus(group.id)"
  >
    <div
      class="luz-tabgroup__strip"
      role="tablist"
      data-testid="luz-tabstrip"
      @dragover="onDragOver"
      @drop="onDrop($event, null)"
    >
      <ContextMenuRoot
        v-for="tab in group.tabs"
        :key="tab.id"
        :modal="false"
      >
        <ContextMenuTrigger as-child>
          <div
            class="luz-tab"
            :class="{ 'luz-tab--active': tab.id === group.activeTabId, 'luz-tab--pinned': tab.pinned }"
            role="tab"
            tabindex="0"
            draggable="true"
            :aria-selected="tab.id === group.activeTabId"
            :data-tab-id="tab.id"
            data-testid="luz-tab"
            @click="store.activate(group.id, tab.id)"
            @keydown.enter="store.activate(group.id, tab.id)"
            @dragstart="onDragStart($event, tab)"
            @dragend="onDragEnd"
            @dragover="onDragOver"
            @drop="onDrop($event, tab.id)"
          >
            <span
              v-if="tab.pinned"
              class="luz-tab__pin"
              aria-label="Pinned"
            >📌</span>
            <span class="luz-tab__title">{{ tab.title }}</span>
            <button
              v-if="!tab.pinned"
              type="button"
              class="luz-tab__close"
              :aria-label="`Close ${tab.title}`"
              data-testid="luz-tab-close"
              @click.stop="store.close(group.id, tab.id)"
            >
              ×
            </button>
          </div>
        </ContextMenuTrigger>
        <ContextMenuPortal>
          <ContextMenuContent
            class="luz-menu"
            data-testid="luz-tab-menu"
          >
            <ContextMenuItem
              v-for="item in splitItems"
              :key="item.label"
              class="luz-menu__item"
              :disabled="item.mode === 'move' && group.tabs.length < 2"
              :data-action="`split-${item.direction}-${item.mode}`"
              @select="onSplit(tab, item.direction, item.mode)"
            >
              {{ item.label }}
            </ContextMenuItem>
            <ContextMenuItem
              v-if="popOut"
              class="luz-menu__item"
              data-action="pop-out"
              @select="popOut?.(tab)"
            >
              Move to new window
            </ContextMenuItem>
            <ContextMenuSeparator class="luz-menu__separator" />
            <ContextMenuItem
              class="luz-menu__item"
              data-action="pin"
              @select="store.togglePin(group.id, tab.id)"
            >
              {{ tab.pinned ? 'Unpin' : 'Pin' }}
            </ContextMenuItem>
            <ContextMenuItem
              class="luz-menu__item"
              data-action="close"
              @select="store.close(group.id, tab.id)"
            >
              Close
            </ContextMenuItem>
          </ContextMenuContent>
        </ContextMenuPortal>
      </ContextMenuRoot>
      <div class="luz-tabgroup__spacer" />
      <SyncGroupMenu
        v-if="group.syncGroupId !== null || store.root.type === 'split'"
        :group="group"
      />
      <button
        type="button"
        class="luz-tabgroup__maximize"
        :aria-pressed="isMaximized"
        :aria-label="isMaximized ? 'Restore pane' : 'Maximize pane'"
        data-testid="luz-maximize"
        @click="store.toggleMaximize(group.id)"
      >
        {{ isMaximized ? '⤡' : '⤢' }}
      </button>
    </div>

    <div class="luz-tabgroup__main">
      <div
        class="luz-tabgroup__body"
        role="tabpanel"
        data-testid="luz-tabpanel"
        @dragover="onBodyDragOver"
        @dragleave="onBodyDragLeave"
        @drop="onBodyDrop"
      >
        <template v-if="activeTab">
          <component
            :is="activeComponent"
            v-if="activeComponent"
            :key="activeTab.id"
            :tab="activeTab"
            :group-id="group.id"
          />
          <div
            v-else
            class="luz-tabgroup__placeholder"
            data-testid="luz-tab-placeholder"
          >
            No view available for “{{ activeTab.kind }}”.
          </div>
        </template>
        <div
          v-else
          class="luz-tabgroup__placeholder"
          data-testid="luz-tabgroup-empty"
        >
          No open tabs.{{ popOut ? ' Click a chapter in the side panel to open it.' : '' }}
        </div>
      </div>
      <div
        v-if="dropEdge"
        class="luz-tabgroup__dropzone"
        :class="`luz-tabgroup__dropzone--${dropEdge}`"
        :data-edge="dropEdge"
        data-testid="luz-dropzone"
        aria-hidden="true"
      />
    </div>
  </section>
</template>

<style scoped>
.luz-tabgroup {
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-width: 0;
  min-height: 0;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-tabgroup__strip {
  display: flex;
  align-items: stretch;
  flex: 0 0 auto;
  overflow-x: auto;
  background: var(--luz-bg-subtle);
  border-bottom: 1px solid var(--luz-border);
}

.luz-tabgroup--focused > .luz-tabgroup__strip {
  box-shadow: inset 0 2px 0 var(--luz-accent);
}

.luz-tab {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 4px 10px;
  border-right: 1px solid var(--luz-border);
  color: var(--luz-fg-muted);
  cursor: pointer;
  white-space: nowrap;
  user-select: none;
}

.luz-tab--active {
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-tab:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: -2px;
}

.luz-tab__close,
.luz-tabgroup__maximize {
  border: 0;
  background: transparent;
  color: inherit;
  cursor: pointer;
}

.luz-tabgroup__spacer {
  flex: 1 1 auto;
}

/* Holds the drop highlight over the visible part of the body, which scrolls (LW-231). */
.luz-tabgroup__main {
  position: relative;
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-height: 0;
}

.luz-tabgroup__body {
  position: relative;
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
}

.luz-tabgroup__dropzone {
  position: absolute;
  z-index: 1;
  background: var(--luz-accent);
  opacity: 0.2;
  pointer-events: none;
}

.luz-tabgroup__dropzone--left {
  inset: 0 50% 0 0;
}

.luz-tabgroup__dropzone--right {
  inset: 0 0 0 50%;
}

.luz-tabgroup__dropzone--top {
  inset: 0 0 50% 0;
}

.luz-tabgroup__dropzone--bottom {
  inset: 50% 0 0 0;
}

.luz-tabgroup__placeholder {
  padding: 16px;
  color: var(--luz-fg-muted);
}

.luz-menu {
  min-width: 200px;
  padding: 4px;
  border: 1px solid var(--luz-border);
  border-radius: 6px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  box-shadow: 0 4px 12px rgb(0 0 0 / 15%);
}

.luz-menu__item {
  padding: 4px 8px;
  border-radius: 4px;
  cursor: pointer;
  outline: none;
}

.luz-menu__item[data-highlighted] {
  background: var(--luz-bg-subtle);
}

.luz-menu__item[data-disabled] {
  color: var(--luz-fg-muted);
  cursor: default;
}

.luz-menu__separator {
  height: 1px;
  margin: 4px 0;
  background: var(--luz-border);
}
</style>
