<script setup lang="ts">
// A numeric property has its choices as decimal strings (D-26).
import { computed } from 'vue'
import type { FieldProps } from './types'

const props = defineProps<FieldProps>()
const emit = defineEmits<{ change: [value: unknown] }>()

const current = computed<string>(() => String(props.value ?? ''))
const known = computed<boolean>(() => props.options.some((o) => o.value === current.value))

function choose(value: string): void {
  if (value === '') emit('change', null)
  else emit('change', typeof props.descriptor.defaultValue === 'number' ? Number(value) : value)
}
</script>

<template>
  <select
    :id="id"
    class="luz-field__input"
    :value="current"
    :aria-invalid="invalid || undefined"
    :aria-describedby="describedby"
    @change="choose(($event.target as HTMLSelectElement).value)"
  >
    <option
      v-if="descriptor.defaultValue === null"
      value=""
    >
      Default
    </option>
    <option
      v-if="current !== '' && !known"
      :value="current"
      disabled
    >
      {{ current }} (not available here)
    </option>
    <option
      v-for="o in options"
      :key="o.value"
      :value="o.value"
    >
      {{ o.label }}
    </option>
  </select>
</template>
