<script setup lang="ts">
// Text, a link address or an anchor id. Written on Enter, or when the author leaves the field.
import type { FieldProps } from './types'

const props = defineProps<FieldProps>()
const emit = defineEmits<{ change: [value: unknown] }>()

function commit(text: string): void {
  const value = props.descriptor.control === 'text' && props.descriptor.key !== 'anchorId' ? text : text.trim()
  // No text is the default, unless that is a text itself.
  emit('change', value === '' && typeof props.descriptor.defaultValue !== 'string' ? null : value)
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
    @change="commit(($event.target as HTMLInputElement).value)"
  >
</template>
