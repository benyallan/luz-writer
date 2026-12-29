<script setup lang="ts">
import type { FieldProps } from './types'

defineProps<FieldProps>()
defineEmits<{ change: [value: unknown] }>()
</script>

<template>
  <input
    :id="id"
    type="checkbox"
    :checked="value === true"
    :aria-describedby="describedby"
    @change="$emit('change', ($event.target as HTMLInputElement).checked)"
  >
</template>
