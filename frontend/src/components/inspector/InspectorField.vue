<script setup lang="ts">
// One property: its label, the field for its control, and what is wrong with the value.
import { computed, shallowRef, useId, type Component } from 'vue'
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
/** A value that cannot be stored stays in the field, with the reason. */
const refused = shallowRef<{ value: unknown; reason: string } | null>(null)
const problem = computed(() => refused.value?.reason ?? storedProblem(props.descriptor, props.value, props.nodeType))

function change(value: unknown): void {
  const same = sameValue(value, props.value)
  const reason = same ? null : props.check(value)
  refused.value = reason === null ? null : { value, reason }
  if (!same && reason === null) emit('change', value)
}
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
      :value="refused ? refused.value : value"
      :options="optionsFor(descriptor, nodeType)"
      :invalid="problem !== null"
      :describedby="problem ? `${id}-problem` : undefined"
      @change="change"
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
