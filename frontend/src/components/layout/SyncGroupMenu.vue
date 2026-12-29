<script setup lang="ts">
// Chooses the sync group of a pane (LW-097): panes with the same letter follow each other.
import { computed } from 'vue'
import type { TabGroupNode } from '../../layout/types'
import { useLayoutStore } from '../../stores/layout'

const props = defineProps<{ group: TabGroupNode }>()

const layout = useLayoutStore()

const LETTERS = ['A', 'B', 'C', 'D']

/** With the group of the saved session, whatever its name. */
const options = computed<string[]>(() => {
  const own = props.group.syncGroupId
  return own === null || LETTERS.includes(own) ? LETTERS : [...LETTERS, own]
})

function choose(event: Event): void {
  layout.setSyncGroup(props.group.id, (event.target as HTMLSelectElement).value || null)
}
</script>

<template>
  <select
    class="luz-sync-group"
    aria-label="Sync group"
    title="Panes in the same sync group scroll to the place of the cursor"
    data-testid="luz-sync-group"
    :value="group.syncGroupId ?? ''"
    @change="choose"
  >
    <option value="">
      No sync
    </option>
    <option
      v-for="id in options"
      :key="id"
      :value="id"
    >
      Sync {{ id }}
    </option>
  </select>
</template>

<style scoped>
.luz-sync-group {
  max-width: 100px;
  border: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  font-size: 12px;
  cursor: pointer;
}

.luz-sync-group option {
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-sync-group:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: -2px;
}
</style>
