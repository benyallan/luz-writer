<script setup lang="ts">
// A swatch and the color as text. The swatch alone could not choose black: without a color it is
// black already.
import type { FieldProps } from './types'

defineProps<FieldProps>()
const emit = defineEmits<{ change: [value: unknown]; draft: [text: string, value: unknown] }>()

function parse(text: string): unknown {
  const t = text.trim().toUpperCase()
  return t === '' ? null : t
}

function draft(text: string): void {
  emit('draft', text, parse(text))
}
</script>

<template>
  <span class="luz-field__color">
    <input
      type="color"
      :value="typeof value === 'string' ? value.toLowerCase() : '#000000'"
      :aria-label="`${descriptor.label}: choose`"
      @change="emit('change', parse(($event.target as HTMLInputElement).value))"
    >
    <input
      :id="id"
      type="text"
      class="luz-field__input"
      autocomplete="off"
      spellcheck="false"
      placeholder="Default"
      :value="value ?? ''"
      :aria-invalid="invalid || undefined"
      :aria-describedby="describedby"
      @input="draft(($event.target as HTMLInputElement).value)"
      @change="emit('change', parse(($event.target as HTMLInputElement).value))"
    >
    <button
      v-if="value !== null"
      type="button"
      @click="emit('change', null)"
    >Clear</button>
  </span>
</template>

<style scoped>
.luz-field__color {
  display: flex;
  align-items: center;
  gap: 4px;
}

.luz-field__color input[type='color'] {
  flex: 0 0 28px;
  height: 26px;
  padding: 0;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
}

.luz-field__color button {
  height: 26px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  cursor: pointer;
}
</style>
