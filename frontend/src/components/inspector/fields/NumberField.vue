<script setup lang="ts">
import type { FieldProps } from './types'

const props = defineProps<FieldProps>()
const emit = defineEmits<{ change: [value: unknown]; draft: [text: string, value: unknown] }>()

function parse(text: string): unknown {
  const t = text.trim()
  const n = Number(t.replace(',', '.'))
  // What is not a number goes on as it is, to be refused and stay in the field.
  return t === '' ? props.descriptor.defaultValue : Number.isFinite(n) ? n : t
}

function draft(text: string): void {
  emit('draft', text, parse(text))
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
    @input="draft(($event.target as HTMLInputElement).value)"
    @change="emit('change', parse(($event.target as HTMLInputElement).value))"
  >
</template>
