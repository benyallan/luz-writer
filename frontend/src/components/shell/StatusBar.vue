<script setup lang="ts">
// Bottom status bar: a left (default) and a right content area.
defineSlots<{
  default?: () => unknown
  right?: () => unknown
}>()
</script>

<template>
  <div
    class="luz-status-bar"
    data-testid="luz-status-bar"
    role="status"
  >
    <div class="luz-status-bar__left">
      <slot />
    </div>
    <div class="luz-status-bar__right">
      <slot name="right" />
    </div>
  </div>
</template>

<style scoped>
.luz-status-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  height: 100%;
  padding: 0 8px;
  font-size: 12px;
  color: var(--luz-fg-muted);
}

.luz-status-bar__left,
.luz-status-bar__right {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}

.luz-status-bar__right {
  flex: none;
}

:slotted(.luz-status-title) {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

:slotted(.luz-status-button) {
  flex: none;
  padding: 0 8px;
  border: 1px solid var(--luz-border);
  border-radius: 3px;
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: pointer;
  white-space: nowrap;
}

:slotted(.luz-status-button:disabled) {
  opacity: 0.5;
  cursor: default;
}
</style>
