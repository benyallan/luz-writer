<script setup lang="ts">
import type { FieldProps } from './types'

const props = defineProps<FieldProps>()
const emit = defineEmits<{ change: [value: unknown] }>()

function commit(text: string): void {
  const t = text.trim()
  const n = Number(t.replace(',', '.'))
  // What is not a number goes on as it is, to be refused and stay in the field.
  emit('change', t === '' ? props.descriptor.defaultValue : Number.isFinite(n) ? n : t)
}
</script>

<template>
  <input
    :id="id"
    type="text"
    inputmode="decimal"
    class="luz-field__input"
    autocomplete="off"
    :value="value ?? ''"
    :aria-invalid="invalid || undefined"
    :aria-describedby="describedby"
    @change="commit(($event.target as HTMLInputElement).value)"
  >
</template>
