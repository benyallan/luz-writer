<script setup lang="ts">
// Asks for the license of a paid plugin (LW-102), in the place of the list.
import { onMounted, ref, useTemplateRef, watch } from 'vue'

const props = defineProps<{ name: string; problem?: string; busy?: boolean }>()
const emit = defineEmits<{ activate: [token: string]; cancel: [] }>()

const token = ref('')
const input = useTemplateRef<HTMLInputElement>('input')
onMounted(() => input.value?.focus())
// The button that was pressed is disabled meanwhile, and loses the focus.
watch(() => props.busy, (busy) => {
  if (!busy) input.value?.focus()
}, { flush: 'post' })

function submit(): void {
  if (token.value.trim() !== '') emit('activate', token.value.trim())
}
</script>

<template>
  <form
    data-testid="luz-license"
    @submit.prevent="submit"
  >
    <label class="luz-modal__field">
      {{ name }} needs a license. Paste the one you received when you bought it:
      <input
        ref="input"
        v-model="token"
        type="text"
        autocomplete="off"
        spellcheck="false"
        data-testid="luz-license-token"
      >
    </label>
    <p
      v-if="problem"
      class="luz-modal__problem"
      role="alert"
      data-testid="luz-license-problem"
    >
      {{ problem }}
    </p>
    <div class="luz-modal__buttons">
      <button
        type="button"
        data-testid="luz-license-cancel"
        :disabled="busy"
        @click="emit('cancel')"
      >
        Cancel
      </button>
      <button
        type="submit"
        data-testid="luz-license-activate"
        :disabled="busy || token.trim() === ''"
      >
        Activate and turn on
      </button>
    </div>
  </form>
</template>
