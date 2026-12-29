<script setup lang="ts">
// Top-level layout: activity bar | side panel | main workspace, status bar below.
// Companion mode (?companion=true) renders only the workspace and the status bar.
import { computed, ref } from 'vue'
import { ToolbarButton, ToolbarRoot } from 'reka-ui'

const props = withDefaults(
  defineProps<{
    /** Overrides the ?companion=true URL detection when set. */
    companion?: boolean | undefined
    /** Shows the settings button. */
    settings?: boolean
  }>(),
  { companion: undefined, settings: false },
)

const emit = defineEmits<{
  /** The settings button, which gets the focus back later. */
  settings: [button: HTMLElement]
}>()

defineSlots<{
  sidebar?: () => unknown
  workspace?: () => unknown
  status?: () => unknown
}>()

function companionFromUrl(): boolean {
  if (typeof window === 'undefined') return false
  return new URLSearchParams(window.location.search).get('companion') === 'true'
}

const isCompanion = computed<boolean>(() => props.companion ?? companionFromUrl())
const sidebarOpen = ref(true)
const showSidebar = computed<boolean>(() => !isCompanion.value && sidebarOpen.value)

function toggleSidebar(): void {
  sidebarOpen.value = !sidebarOpen.value
}
</script>

<template>
  <div
    class="luz-shell"
    :class="{ 'luz-shell--companion': isCompanion }"
    data-testid="luz-shell"
  >
    <div class="luz-shell__body">
      <ToolbarRoot
        v-if="!isCompanion"
        as="nav"
        class="luz-shell__activity"
        data-testid="luz-activity-bar"
        orientation="vertical"
        aria-label="Activity bar"
      >
        <ToolbarButton
          class="luz-shell__activity-button"
          data-testid="luz-toggle-sidebar"
          :aria-pressed="sidebarOpen"
          aria-label="Toggle side panel"
          @click="toggleSidebar"
        >
          <span aria-hidden="true">☰</span>
        </ToolbarButton>
        <ToolbarButton
          v-if="settings"
          class="luz-shell__activity-button luz-shell__activity-button--end"
          data-testid="luz-open-settings"
          aria-label="Settings"
          title="Settings"
          @click="emit('settings', $event.currentTarget as HTMLElement)"
        >
          <span aria-hidden="true">⚙</span>
        </ToolbarButton>
      </ToolbarRoot>

      <aside
        v-if="showSidebar"
        class="luz-shell__sidebar"
        data-testid="luz-sidebar"
      >
        <slot name="sidebar" />
      </aside>

      <main
        class="luz-shell__workspace"
        data-testid="luz-workspace"
      >
        <slot name="workspace" />
      </main>
    </div>

    <footer
      class="luz-shell__status"
      data-testid="luz-status"
    >
      <slot name="status" />
    </footer>
  </div>
</template>

<style scoped>
.luz-shell {
  display: flex;
  flex-direction: column;
  height: 100%;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-shell__body {
  display: flex;
  flex: 1 1 auto;
  min-height: 0;
}

.luz-shell__activity {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 4px;
  flex: 0 0 var(--luz-activity-width);
  padding: 8px 0;
  background: var(--luz-bg-activity);
  border-right: 1px solid var(--luz-border);
}

.luz-shell__activity-button {
  width: 36px;
  height: 36px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: var(--luz-fg-muted);
  font-size: 18px;
  cursor: pointer;
}

.luz-shell__activity-button--end {
  margin-top: auto;
}

.luz-shell__activity-button:hover,
.luz-shell__activity-button[aria-pressed='true'] {
  color: var(--luz-fg);
}

.luz-shell__activity-button:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: -2px;
}

.luz-shell__sidebar {
  flex: 0 0 var(--luz-sidebar-width);
  overflow: auto;
  background: var(--luz-bg-subtle);
  border-right: 1px solid var(--luz-border);
}

.luz-shell__workspace {
  flex: 1 1 auto;
  min-width: 0;
  overflow: auto;
}

.luz-shell__status {
  flex: 0 0 var(--luz-status-height);
  border-top: 1px solid var(--luz-border);
  background: var(--luz-bg-subtle);
}
</style>
