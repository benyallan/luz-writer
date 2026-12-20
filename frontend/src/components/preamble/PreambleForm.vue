<script setup lang="ts">
// Preamble form (LW-099): edits the preamble fields of an export profile (engine, preamble
// source, custom preamble path, option values) through v-model. Fields come from the catalog
// (GetPreambleCatalog), grouped by category; every value change re-solves the preamble after
// 250 ms of quiet and SolverResultView shows the result. Switching engine keeps compatible
// values and lists the dropped ones. The form saves nothing: its host saves the profile.
//
// G-08 (open): a custom preamble file and the generated options are shown as mutually
// exclusive; with a custom file the options are kept but greyed out.
import { computed, onMounted, ref, watch } from 'vue'
import type { solver } from '../../bridge'
import {
  categoryLabel,
  engineUnavailableReason,
  isTexDimension,
  switchEngine,
  usePreambleSolver,
  usePreambleStore,
  type DroppedValue,
  type PreambleConfig,
} from '../../stores/preamble'
import { toBridgeError } from '../../bridge'
import SolverResultView from './SolverResultView.vue'

const props = defineProps<{ modelValue: PreambleConfig }>()
const emit = defineEmits<{ 'update:modelValue': [value: PreambleConfig] }>()

const store = usePreambleStore()
const session = usePreambleSolver()
const dropped = ref<{ engine: string; values: DroppedValue[] } | null>(null)
const switching = ref(false)

const engineId = computed(() => props.modelValue.engineId || store.defaultEngineId)
const values = computed(() => props.modelValue.preambleValues ?? {})
const customFile = computed(() => props.modelValue.preambleSource === 'custom_file')
const states = computed(() => new Map((session.result.value?.options ?? []).map((s) => [s.id, s])))

/** Key of the last (engine, values) pair sent to the solver, to skip duplicate solves. */
let solvedKey = ''
const keyOf = (engine: string, v: Record<string, unknown>) => JSON.stringify([engine, v])

function solveLater(engine: string, v: Record<string, unknown>): void {
  if (!engine) return
  const key = keyOf(engine, v)
  if (key === solvedKey) return
  solvedKey = key
  session.request(engine, v)
}

function update(patch: Partial<PreambleConfig>): void {
  emit('update:modelValue', { ...props.modelValue, ...patch })
}

// Any change of engine or values (from this form or from the host) re-solves, debounced.
watch(
  () => [engineId.value, values.value] as const,
  ([engine, v]) => solveLater(engine, v),
  { deep: true },
)

onMounted(async () => {
  await store.load()
  const engine = engineId.value
  if (!engine) return
  solvedKey = keyOf(engine, values.value)
  await session.now(engine, values.value)
})

function setValue(id: string, value: unknown): void {
  update({ preambleValues: { ...values.value, [id]: value } })
}

function resetValue(id: string): void {
  const next = { ...values.value }
  delete next[id]
  update({ preambleValues: next })
  clearBad(id)
}

async function onEngineChange(next: string): Promise<void> {
  if (next === engineId.value) return
  switching.value = true
  // A solve of the old engine still running must not land after the switch (LW-206).
  session.cancel()
  try {
    const res = await switchEngine({ ...props.modelValue, engineId: engineId.value }, next, store.optionById)
    session.cancel()
    session.result.value = res.result
    session.error.value = null
    solvedKey = keyOf(next, res.config.preambleValues)
    dropped.value = res.dropped.length > 0 ? { engine: next, values: res.dropped } : null
    emit('update:modelValue', res.config)
  } catch (e) {
    session.error.value = toBridgeError(e)
  } finally {
    switching.value = false
  }
}

/** Result of the last "Detect again", shown next to the button. */
const detected = ref('')

async function detectAgain(): Promise<void> {
  detected.value = ''
  if (!(await store.refreshEngines())) return
  const found = store.engines.filter((e) => e.available).map((e) => e.displayName)
  detected.value = found.length > 0 ? `Found: ${found.join(', ')}` : 'No TeX engine was found on this computer'
}

const engineName = (id: string) => store.engines.find((e) => e.engineId === id)?.displayName ?? id

/** The value a field shows: the user's value, else the solver's, else the catalog default. */
function shown(o: solver.PreambleOption): unknown {
  if (Object.prototype.hasOwnProperty.call(values.value, o.id)) return values.value[o.id]
  const s = states.value.get(o.id)
  if (s && s.value !== undefined && s.value !== null) return s.value
  return o.defaultValue
}

function isSet(id: string): boolean {
  return Object.prototype.hasOwnProperty.call(values.value, id)
}

function disabledReason(id: string): string | null {
  const s = states.value.get(id)
  return s?.disabledByEngine ? s.disabledReason || `Not available with ${engineName(engineId.value)}` : null
}

function autoBy(id: string): string | null {
  const by = states.value.get(id)?.autoActivatedBy
  return by ? (store.optionById.get(by)?.label ?? by) : null
}

/** Dimension text the user typed that Go would reject, by option id (not sent until fixed). */
const badDimension = ref<Record<string, string>>({})

function clearBad(id: string): void {
  if (!(id in badDimension.value)) return
  const next = { ...badDimension.value }
  delete next[id]
  badDimension.value = next
}

function onText(o: solver.PreambleOption, raw: string): void {
  if (o.control === 'dimension') {
    const v = raw.trim()
    clearBad(o.id)
    if (v === '') {
      resetValue(o.id)
      return
    }
    if (!isTexDimension(v)) {
      badDimension.value = { ...badDimension.value, [o.id]: raw }
      return
    }
    setValue(o.id, v)
    return
  }
  setValue(o.id, raw)
}

function onNumber(o: solver.PreambleOption, raw: string): void {
  if (raw.trim() === '') resetValue(o.id)
  else setValue(o.id, Number(raw))
}

const asString = (v: unknown) => (v === null || v === undefined ? '' : String(v))
</script>

<template>
  <section
    class="luz-preamble"
    data-testid="luz-preamble-form"
    aria-label="Preamble"
  >
    <p
      v-if="store.error"
      class="luz-preamble__error"
      role="alert"
      data-testid="luz-preamble-load-error"
    >
      <code>{{ store.error.code }}</code> {{ store.error.message }}
      <button
        type="button"
        @click="store.load(true)"
      >
        Retry
      </button>
    </p>

    <div class="luz-preamble__field">
      <label for="luz-preamble-engine">TeX engine</label>
      <select
        id="luz-preamble-engine"
        data-testid="luz-preamble-engine"
        :value="engineId"
        :disabled="switching || store.engines.length === 0"
        @change="onEngineChange(($event.target as HTMLSelectElement).value)"
      >
        <option
          v-for="e in store.engines"
          :key="e.engineId"
          :value="e.engineId"
          :disabled="!e.available"
          :title="engineUnavailableReason(e) ?? (e.version ? `${e.displayName} ${e.version}` : e.displayName)"
          :data-testid="`luz-preamble-engine-${e.engineId}`"
        >
          {{ e.displayName }}{{ e.isDefault ? ' (default)' : '' }}{{ e.available ? '' : ' — not installed' }}
        </option>
      </select>
      <button
        type="button"
        data-testid="luz-preamble-detect"
        title="Look for TeX engines again, for example after installing TeX"
        :disabled="store.refreshing"
        @click="detectAgain"
      >
        {{ store.refreshing ? 'Detecting…' : 'Detect again' }}
      </button>
      <span
        class="luz-preamble__note"
        role="status"
        data-testid="luz-preamble-detected"
      >{{ detected }}</span>
    </div>

    <div
      v-if="dropped"
      class="luz-preamble__dropped"
      role="status"
      data-testid="luz-preamble-dropped"
    >
      <span>Switching to {{ engineName(dropped.engine) }} removed:</span>
      <ul>
        <li
          v-for="d in dropped.values"
          :key="d.id"
          data-testid="luz-preamble-dropped-item"
        >
          {{ d.label }} — {{ d.reason }}
        </li>
      </ul>
      <button
        type="button"
        data-testid="luz-preamble-dropped-dismiss"
        @click="dropped = null"
      >
        OK
      </button>
    </div>

    <fieldset class="luz-preamble__field">
      <legend>Preamble</legend>
      <label>
        <input
          type="radio"
          name="preamble-source"
          data-testid="luz-preamble-source-generated"
          :checked="!customFile"
          @change="update({ preambleSource: modelValue.preambleSource === 'plugin_preset' ? 'plugin_preset' : 'solver' })"
        >
        Generated from the options below
      </label>
      <label>
        <input
          type="radio"
          name="preamble-source"
          data-testid="luz-preamble-source-custom"
          :checked="customFile"
          @change="update({ preambleSource: 'custom_file' })"
        >
        My own preamble file (advanced)
      </label>
      <input
        v-if="customFile"
        type="text"
        data-testid="luz-preamble-custom-path"
        placeholder="preambles/my-preamble.tex (inside the project)"
        :value="modelValue.customPreamblePath"
        @input="update({ customPreamblePath: ($event.target as HTMLInputElement).value })"
      >
      <p
        v-if="customFile"
        class="luz-preamble__note"
      >
        Your file replaces the generated preamble; the options below are kept but not used.
      </p>
      <p
        v-else-if="modelValue.preambleSource === 'plugin_preset'"
        class="luz-preamble__note"
        data-testid="luz-preamble-preset-note"
      >
        These options came from a plugin preset; you can change them freely.
      </p>
    </fieldset>

    <div
      class="luz-preamble__options"
      :class="{ 'is-inactive': customFile }"
    >
      <fieldset
        v-for="g in store.groups"
        :key="g.category"
        class="luz-preamble__group"
        :disabled="customFile"
        :data-testid="`luz-preamble-group-${g.category}`"
      >
        <legend>{{ categoryLabel(g.category) }}</legend>
        <div
          v-for="o in g.options"
          :key="o.id"
          class="luz-preamble__option"
          :class="{ 'is-disabled': disabledReason(o.id) }"
          data-testid="luz-preamble-option"
          :data-option-id="o.id"
        >
          <label
            v-if="o.control === 'toggle'"
            class="luz-preamble__toggle"
          >
            <input
              type="checkbox"
              :checked="shown(o) === true"
              :disabled="!!disabledReason(o.id)"
              :data-testid="`luz-opt-${o.id}`"
              @change="setValue(o.id, ($event.target as HTMLInputElement).checked)"
            >
            {{ o.label }}
          </label>
          <template v-else>
            <label :for="`luz-opt-${o.id}`">{{ o.label }}</label>
            <select
              v-if="o.control === 'select'"
              :id="`luz-opt-${o.id}`"
              :value="asString(shown(o))"
              :disabled="!!disabledReason(o.id)"
              :data-testid="`luz-opt-${o.id}`"
              @change="setValue(o.id, ($event.target as HTMLSelectElement).value)"
            >
              <option
                v-for="c in o.choices ?? []"
                :key="c.value"
                :value="c.value"
              >
                {{ c.label }}
              </option>
            </select>
            <input
              v-else-if="o.control === 'number'"
              :id="`luz-opt-${o.id}`"
              type="number"
              :value="asString(shown(o))"
              :disabled="!!disabledReason(o.id)"
              :data-testid="`luz-opt-${o.id}`"
              @change="onNumber(o, ($event.target as HTMLInputElement).value)"
            >
            <input
              v-else
              :id="`luz-opt-${o.id}`"
              type="text"
              :value="badDimension[o.id] ?? asString(shown(o))"
              :aria-invalid="badDimension[o.id] !== undefined"
              :placeholder="o.control === 'font-picker' ? 'Font name, e.g. TeX Gyre Pagella' : o.control === 'dimension' ? 'e.g. 12pt' : ''"
              :disabled="!!disabledReason(o.id)"
              :data-testid="`luz-opt-${o.id}`"
              @change="onText(o, ($event.target as HTMLInputElement).value)"
            >
          </template>
          <button
            v-if="isSet(o.id)"
            type="button"
            class="luz-preamble__reset"
            :aria-label="`Reset ${o.label} to default`"
            :data-testid="`luz-opt-reset-${o.id}`"
            @click="resetValue(o.id)"
          >
            ↺
          </button>
          <span
            v-if="autoBy(o.id)"
            class="luz-preamble__badge"
          >needed by {{ autoBy(o.id) }}</span>
          <p
            v-if="badDimension[o.id] !== undefined"
            class="luz-preamble__note luz-preamble__invalid"
            role="alert"
            :data-testid="`luz-opt-invalid-${o.id}`"
          >
            Not a TeX dimension: use a number and a unit, e.g. 12pt, 2.5cm or 1.2em.
          </p>
          <p
            v-else-if="disabledReason(o.id)"
            class="luz-preamble__note"
            :data-testid="`luz-opt-disabled-${o.id}`"
          >
            {{ disabledReason(o.id) }}
          </p>
          <p
            v-else-if="o.description"
            class="luz-preamble__note"
          >
            {{ o.description }}
          </p>
        </div>
      </fieldset>
    </div>

    <SolverResultView
      :result="session.result.value"
      :option-by-id="store.optionById"
      :solving="session.solving.value || switching"
      :error="session.error.value"
    />
  </section>
</template>

<style scoped>
.luz-preamble {
  display: flex;
  flex-direction: column;
  gap: 12px;
  color: var(--luz-fg);
  font-size: 13px;
}

.luz-preamble__field,
.luz-preamble__group {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin: 0;
  padding: 0;
  border: 0;
}

.luz-preamble legend {
  margin-bottom: 4px;
  font-weight: 600;
}

.luz-preamble select,
.luz-preamble input[type='text'],
.luz-preamble input[type='number'],
.luz-preamble button {
  padding: 3px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-preamble__options {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.luz-preamble__options.is-inactive {
  opacity: 0.5;
}

.luz-preamble__option {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
}

.luz-preamble__option > label:not(.luz-preamble__toggle) {
  min-width: 160px;
}

.luz-preamble__option.is-disabled {
  opacity: 0.6;
}

.luz-preamble__invalid {
  color: var(--luz-danger) !important;
}

.luz-preamble__note {
  flex-basis: 100%;
  margin: 0;
  color: var(--luz-fg-muted);
  font-size: 12px;
}

.luz-preamble__badge {
  padding: 0 6px;
  border-radius: 8px;
  background: var(--luz-bg-activity);
  color: var(--luz-fg-muted);
  font-size: 11px;
}

.luz-preamble__reset {
  padding: 0 6px;
}

.luz-preamble__dropped,
.luz-preamble__error {
  padding: 6px 10px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg-subtle);
}

.luz-preamble__dropped ul {
  margin: 4px 0;
  padding-left: 20px;
}
</style>
