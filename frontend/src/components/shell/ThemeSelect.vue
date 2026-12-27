<script setup lang="ts">
// Choice of the colour theme, in the status bar (LW-186).
import { THEMES, useThemeStore, type Theme } from '../../stores/theme'

const store = useThemeStore()
const labels: Record<Theme, string> = { system: 'System', light: 'Light', dark: 'Dark' }

function choose(e: Event): void {
  void store.choose((e.target as HTMLSelectElement).value as Theme)
}
</script>

<template>
  <label class="luz-theme-select">
    Theme
    <select
      class="luz-theme-select__field"
      data-testid="luz-theme"
      :value="store.theme"
      :disabled="!store.canChoose"
      @change="choose"
    >
      <option
        v-for="t in THEMES"
        :key="t"
        :value="t"
      >
        {{ labels[t] }}
      </option>
    </select>
  </label>
</template>

<style scoped>
.luz-theme-select {
  display: flex;
  flex: none;
  align-items: center;
  gap: 4px;
}

.luz-theme-select__field {
  /* WebKitGTK makes a select higher than the status bar, and lays out its inside higher still:
     without the containment the page could scroll. */
  box-sizing: border-box;
  height: 20px;
  min-height: 0;
  contain: paint;
  padding: 0 4px;
  border: 1px solid var(--luz-border);
  border-radius: 3px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  font: inherit;
}

.luz-theme-select__field:disabled {
  opacity: 0.5;
}
</style>
