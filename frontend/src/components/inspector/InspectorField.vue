<script setup lang="ts">
// One property: its label, the field for its control, and what is wrong with the value.
import { computed, ref, shallowRef, useId, type Component } from 'vue'
import type { ast } from '../../bridge'
import ColorField from './fields/ColorField.vue'
import JsonField from './fields/JsonField.vue'
import NumberField from './fields/NumberField.vue'
import SelectField from './fields/SelectField.vue'
import TextField from './fields/TextField.vue'
import ToggleField from './fields/ToggleField.vue'
import { optionsFor, storedProblem } from './rules'
import { sameValue } from './storage'

const props = defineProps<{
  descriptor: ast.PropertyDescriptor
  value: unknown
  /** Type of the node that has the property. */
  nodeType: string
  /** Why a new value cannot be stored; null when it can. */
  check: (value: unknown) => string | null
}>()
const emit = defineEmits<{ change: [value: unknown] }>()

const FIELDS = new Map<string, Component>([
  ['toggle', ToggleField],
  ['text', TextField],
  ['select', SelectField],
  ['color', ColorField],
  ['number', NumberField],
  ['anchor-picker', TextField], // the picker comes with LW-095
  ['url', TextField],
])

const id = useId()
const field = computed<Component>(() => FIELDS.get(props.descriptor.control) ?? JsonField)
/** What the author typed and is not stored: the field keeps it, whatever happens to the document. */
const draft = shallowRef<{ text: string; value: unknown } | null>(null)
/** Why the draft cannot be stored. */
const refused = ref<string | null>(null)
const problem = computed(() => refused.value ?? storedProblem(props.descriptor, props.value, props.nodeType))

function change(value: unknown): void {
  const same = sameValue(value, props.value)
  refused.value = same ? null : props.check(value)
  if (refused.value !== null) return
  draft.value = null
  if (!same) emit('change', value)
}

function type(text: string, value: unknown): void {
  draft.value = { text, value }
  refused.value = null
}

/** Stores what was typed, without waiting for the author to leave the field. */
function flush(): void {
  if (draft.value) change(draft.value.value)
}
defineExpose({ flush })
</script>

<template>
  <div
    class="luz-field"
    :class="{ 'luz-field--toggle': descriptor.control === 'toggle' }"
    data-testid="luz-inspector-field"
    :data-property="`${descriptor.namespace}:${descriptor.key}`"
  >
    <label
      :for="id"
      :title="descriptor.description"
    >{{ descriptor.label }}</label>
    <component
      :is="field"
      :id="id"
      :descriptor="descriptor"
      :value="draft ? draft.text : value"
      :options="optionsFor(descriptor, nodeType)"
      :invalid="problem !== null"
      :describedby="problem ? `${id}-problem` : undefined"
      @change="change"
      @draft="type"
    />
    <p
      v-if="problem"
      :id="`${id}-problem`"
      class="luz-field__problem"
      role="alert"
      data-testid="luz-inspector-problem"
    >
      {{ problem }}
    </p>
  </div>
</template>

<style scoped>
.luz-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-bottom: 10px;
}

.luz-field--toggle {
  flex-flow: row-reverse wrap;
  align-items: center;
  justify-content: flex-end;
}

.luz-field label {
  color: var(--luz-fg-muted);
}

.luz-field :deep(.luz-field__input) {
  box-sizing: border-box;
  width: 100%;
  min-width: 0;
  height: 26px;
  padding: 0 6px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-field :deep([aria-invalid='true']) {
  border-color: var(--luz-danger);
}

.luz-field :deep(:focus-visible) {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: -1px;
}

.luz-field__problem {
  flex: 1 0 100%;
  margin: 0;
  color: var(--luz-danger);
  font-size: 12px;
}
</style>
