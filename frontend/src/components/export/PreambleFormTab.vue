<script setup lang="ts">
// `preamble-form` tab (LW-100): the typesetting of one export profile (tab.targetId) in its own
// tab. It edits the shared profiles draft, so the profiles tab shows the same values; Save
// saves the whole profile list.
import { computed } from 'vue'
import PreambleForm from '../preamble/PreambleForm.vue'
import type { PreambleConfig, PreambleSource } from '../../stores/preamble'
import { useExportProfilesStore } from '../../stores/exportProfiles'
import type { TabComponentProps } from '../layout/tabRegistry'

const props = defineProps<TabComponentProps>()
const store = useExportProfilesStore()

const profile = computed(() => store.get(props.tab.targetId) ?? null)

const config = computed<PreambleConfig | null>(() => {
  const p = profile.value
  if (!p) return null
  return {
    engineId: p.engineId,
    preambleSource: (p.preambleSource || 'solver') as PreambleSource,
    customPreamblePath: p.customPreamblePath ?? '',
    preambleValues: p.preambleValues ?? {},
  }
})

function onChange(c: PreambleConfig): void {
  const p = profile.value
  if (!p) return
  const next = { ...p, engineId: c.engineId, preambleSource: c.preambleSource, preambleValues: c.preambleValues }
  if (c.customPreamblePath) next.customPreamblePath = c.customPreamblePath
  else delete next.customPreamblePath
  store.update(p.id, next)
}
</script>

<template>
  <section
    class="luz-preamble-tab"
    data-testid="luz-preamble-tab"
  >
    <template v-if="profile && config">
      <header class="luz-preamble-tab__header">
        <h2>Typesetting — {{ profile.name }}</h2>
        <span
          v-if="store.dirty"
          class="luz-preamble-tab__muted"
        >Unsaved changes</span>
        <button
          type="button"
          data-testid="luz-preamble-tab-save"
          :disabled="!store.canSave"
          @click="store.save()"
        >
          {{ store.saving ? 'Saving…' : 'Save' }}
        </button>
      </header>
      <div class="luz-preamble-tab__body">
        <PreambleForm
          :model-value="config"
          @update:model-value="onChange"
        />
      </div>
    </template>
    <p
      v-else
      class="luz-preamble-tab__muted luz-preamble-tab__body"
      data-testid="luz-preamble-tab-missing"
    >
      This export profile no longer exists.
    </p>
  </section>
</template>

<style scoped>
.luz-preamble-tab {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  color: var(--luz-fg);
  font-size: 13px;
}

.luz-preamble-tab__header {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 12px;
  border-bottom: 1px solid var(--luz-border);
}

.luz-preamble-tab__header h2 {
  margin: 0 auto 0 0;
  font-size: 14px;
}

.luz-preamble-tab__header button {
  padding: 3px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-preamble-tab__body {
  flex: 1 1 auto;
  padding: 12px 16px;
  overflow: auto;
}

.luz-preamble-tab__muted {
  color: var(--luz-fg-muted);
}
</style>
