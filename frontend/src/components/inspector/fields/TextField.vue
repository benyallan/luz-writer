<script setup lang="ts">
// Text, a link address or an anchor id. Written on Enter, or when the author leaves the field.
import type { FieldProps } from './types'

const props = defineProps<FieldProps>()
const emit = defineEmits<{ change: [value: unknown]; draft: [text: string, value: unknown] }>()

function parse(text: string): unknown {
  const value = props.descriptor.control === 'text' && props.descriptor.key !== 'anchorId' ? text : text.trim()
  // No text is the default, unless that is a text itself.
  return value === '' && typeof props.descriptor.defaultValue !== 'string' ? null : value
}

function draft(text: string): void {
  emit('draft', text, parse(text))
}
</script>

<template>
  <input
    :id="id"
    type="text"
    class="luz-field__input"
    autocomplete="off"
    spellcheck="false"
    :value="value ?? ''"
    :aria-invalid="invalid || undefined"
    :aria-describedby="describedby"
    @input="draft(($event.target as HTMLInputElement).value)"
    @change="emit('change', parse(($event.target as HTMLInputElement).value))"
  >
</template>
