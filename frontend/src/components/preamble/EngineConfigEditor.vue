<script setup lang="ts">
// Project typesetting defaults (LW-206, D-39): edits the project's engineConfig (default engine,
// preamble options, custom preamble file) with PreambleForm and saves it with
// TypographyBridge.SaveEngineConfig. Go validates; an ERR_VALIDATION_FAILED lists one
// {field, message} per problem, shown here. Edits stay in a local draft until Save; while it
// has no unsaved edits the draft follows project:manifest-updated (through the workspace store).
//
// Export reads each profile's own engine and preamble fields, not engineConfig: these defaults
// seed the profiles created afterwards (exportProfiles.create), they never change existing ones.
import { computed, ref, watch } from 'vue'
import { TypographyBridge, toBridgeError, type BridgeError, type workspace as models } from '../../bridge'
import type { EngineConfiguration } from '../../types/manifest'
import type { PreambleConfig } from '../../stores/preamble'
import { useWorkspaceStore } from '../../stores/workspace'
import PreambleForm from './PreambleForm.vue'

interface FieldProblem {
  field: string
  message: string
}

const workspace = useWorkspaceStore()

/** engineConfig as the form's PreambleConfig. */
function toForm(c: EngineConfiguration | undefined): PreambleConfig {
  const file = c?.customPreambleFile ?? ''
  return {
    engineId: c?.defaultEngine ?? '',
    preambleSource: file ? 'custom_file' : 'solver',
    customPreamblePath: file,
    preambleValues: { ...(c?.preambleOptions ?? {}) },
  }
}

/** The form's PreambleConfig as engineConfig (a plugin preset has no project-level meaning). */
function toConfig(f: PreambleConfig, fallbackEngine: string): EngineConfiguration {
  const file = f.preambleSource === 'custom_file' ? f.customPreamblePath.trim() : ''
  return {
    defaultEngine: f.engineId || fallbackEngine,
    preambleOptions: { ...f.preambleValues },
    customPreambleFile: file || null,
  }
}

const draft = ref<PreambleConfig>(toForm(undefined))
const dirty = ref(false)
const saving = ref(false)
const error = ref<BridgeError | null>(null)

function revert(): void {
  draft.value = toForm(workspace.manifest?.engineConfig)
  dirty.value = false
  error.value = null
}

watch(
  () => workspace.manifest?.engineConfig,
  () => {
    if (!dirty.value) revert()
  },
  { immediate: true },
)

function onChange(next: PreambleConfig): void {
  draft.value = next
  dirty.value = true
}

/** Field problems of a validation failure, if Go sent them. */
const problems = computed<FieldProblem[]>(() => {
  const d = error.value?.details
  if (!Array.isArray(d)) return []
  return d.filter((p): p is FieldProblem =>
    typeof p === 'object' && p !== null && typeof (p as FieldProblem).field === 'string' && typeof (p as FieldProblem).message === 'string')
})

async function save(): Promise<void> {
  if (!dirty.value || saving.value) return
  saving.value = true
  try {
    const cfg = toConfig(draft.value, workspace.manifest?.engineConfig?.defaultEngine ?? '')
    // Plain JSON DTO; the generated class type only adds a convertValues helper.
    await TypographyBridge.SaveEngineConfig(cfg as unknown as models.EngineConfiguration)
    // Keep the saved draft on screen; project:manifest-updated brings the same config back.
    dirty.value = false
    error.value = null
  } catch (e) {
    error.value = toBridgeError(e)
  } finally {
    saving.value = false
  }
}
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
        v-if="dirty"
        class="luz-engine-config__muted"
        data-testid="luz-engine-config-dirty"
      >Unsaved changes</span>
      <button
        type="button"
        data-testid="luz-engine-config-revert"
        :disabled="!dirty || saving"
        @click="revert"
      >
        Revert
      </button>
      <button
        type="button"
        class="luz-engine-config__primary"
        data-testid="luz-engine-config-save"
        :disabled="!dirty || saving"
        @click="save"
      >
        {{ saving ? 'Saving…' : 'Save' }}
      </button>
    </header>
    <p class="luz-engine-config__muted luz-engine-config__hint">
      New export profiles start with these settings. Existing profiles keep their own.
    </p>
    <div
      v-if="error"
      class="luz-engine-config__error"
      role="alert"
      data-testid="luz-engine-config-error"
    >
      <p v-if="problems.length > 0">
        <code>{{ error.code }}</code> Fix these settings:
      </p>
      <p v-else>
        <code>{{ error.code }}</code> {{ error.message }}
      </p>
      <ul v-if="problems.length > 0">
        <li
          v-for="(p, i) in problems"
          :key="i"
          data-testid="luz-engine-config-problem"
        >
          <code>{{ p.field }}</code>: {{ p.message }}
        </li>
      </ul>
    </div>
    <div class="luz-engine-config__body">
      <PreambleForm
        :model-value="draft"
        @update:model-value="onChange"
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
