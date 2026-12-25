<script setup lang="ts">
// Project typesetting defaults (LW-206, D-39): edits the project's engineConfig (default engine,
// preamble options, custom preamble file) with PreambleForm. The draft lives in the engineConfig
// store, so unsaved edits survive leaving this section or closing the tab (LW-218).
//
// Export reads each profile's own engine and preamble fields, not engineConfig: these defaults
// seed the profiles created afterwards (exportProfiles.create), they never change existing ones.
import { useEngineConfigStore } from '../../stores/engineConfig'
import PreambleForm from './PreambleForm.vue'

const store = useEngineConfigStore()
</script>

<template>
  <section
    class="luz-engine-config"
    data-testid="luz-engine-config"
    aria-label="Project typesetting defaults"
  >
    <header class="luz-engine-config__header">
      <h2>Typesetting defaults</h2>
      <span
        v-if="store.dirty"
        class="luz-engine-config__muted"
        data-testid="luz-engine-config-dirty"
      >Unsaved changes</span>
      <span
        v-if="store.problem"
        class="luz-engine-config__problem"
        role="alert"
        data-testid="luz-engine-config-invalid"
      >{{ store.problem }}</span>
      <button
        type="button"
        data-testid="luz-engine-config-revert"
        :disabled="!store.dirty || store.saving"
        @click="store.revert()"
      >
        Revert
      </button>
      <button
        type="button"
        class="luz-engine-config__primary"
        data-testid="luz-engine-config-save"
        :disabled="!store.canSave"
        @click="store.save()"
      >
        {{ store.saving ? 'Saving…' : 'Save' }}
      </button>
    </header>
    <p class="luz-engine-config__muted luz-engine-config__hint">
      New export profiles start with these settings. Existing profiles keep their own.
    </p>
    <div
      v-if="store.error"
      class="luz-engine-config__error"
      role="alert"
      data-testid="luz-engine-config-error"
    >
      <p v-if="store.fieldProblems.length > 0">
        <code>{{ store.error.code }}</code> Fix these settings:
      </p>
      <p v-else>
        <code>{{ store.error.code }}</code> {{ store.error.message }}
      </p>
      <ul v-if="store.fieldProblems.length > 0">
        <li
          v-for="(p, i) in store.fieldProblems"
          :key="i"
          data-testid="luz-engine-config-problem"
        >
          <code>{{ p.field }}</code>: {{ p.message }}
        </li>
      </ul>
    </div>
    <div class="luz-engine-config__body">
      <PreambleForm
        :model-value="store.draft"
        @update:model-value="store.update"
      />
    </div>
  </section>
</template>

<style scoped>
.luz-engine-config {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.luz-engine-config__header {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--luz-border);
}

.luz-engine-config__header h2 {
  margin: 0;
  margin-right: auto;
  font-size: 14px;
}

.luz-engine-config__primary {
  font-weight: 600;
}

.luz-engine-config__muted {
  color: var(--luz-fg-muted);
  font-size: 12px;
}

.luz-engine-config__problem {
  color: var(--luz-danger);
  font-size: 12px;
}

.luz-engine-config__hint {
  margin: 8px 12px 0;
}

.luz-engine-config__error {
  margin: 8px 12px 0;
  padding: 6px 10px;
  border-left: 3px solid var(--luz-danger);
  background: var(--luz-bg-subtle);
  font-size: 12px;
}

.luz-engine-config__error p,
.luz-engine-config__error ul {
  margin: 0;
}

.luz-engine-config__body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 8px 12px;
}
</style>
