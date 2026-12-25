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
</style>
