<script setup lang="ts">
// A property with a control this version does not know: its value is shown, not edited.
import type { FieldProps } from './types'

defineProps<FieldProps>()
defineEmits<{ change: [value: unknown] }>()
</script>

<template>
  <output
    :id="id"
    class="luz-field__json"
    :aria-describedby="describedby"
  >{{ JSON.stringify(value) ?? '' }}</output>
</template>

<style scoped>
.luz-field__json {
  font-family: monospace;
  font-size: 12px;
  overflow-wrap: anywhere;
}
</style>
