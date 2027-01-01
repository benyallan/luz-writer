<script setup lang="ts">
// The text of a comment being written or changed (LW-344).
import { onMounted, ref, useTemplateRef } from 'vue'

const props = defineProps<{ text: string }>()
/** `done`: the author asked for it, and goes back to the text. */
const emit = defineEmits<{ save: [text: string, done: boolean]; cancel: [] }>()

const text = ref(props.text)
const field = useTemplateRef<HTMLTextAreaElement>('field')
onMounted(() => field.value?.focus())

const isNew = (): boolean => text.value.trim() !== '' && text.value !== props.text

function save(): void {
  if (isNew()) emit('save', text.value, true)
  else if (text.value === props.text) emit('cancel')
}

/** Stores what is written here, before the form goes away. */
function flush(): void {
  if (isNew()) emit('save', text.value, false)
}
defineExpose({ flush })

function onEscape(): void {
  if (!isNew()) emit('cancel')
}
</script>

<template>
  <form
    class="luz-comment-form"
    data-testid="luz-comment-form"
    @submit.prevent="save"
  >
    <textarea
      ref="field"
      v-model="text"
      rows="4"
      aria-label="Comment"
      data-testid="luz-comment-text"
      @keydown.ctrl.enter.prevent="save"
      @keydown.meta.enter.prevent="save"
      @keydown.esc.stop="onEscape"
    />
    <div class="luz-comment-form__actions">
      <button
        type="submit"
        title="Save (Ctrl+Enter)"
        data-testid="luz-comment-save"
        :disabled="text.trim() === ''"
      >
        Save
      </button>
      <button
        type="button"
        data-testid="luz-comment-cancel"
        @click="emit('cancel')"
      >
        Cancel
      </button>
    </div>
  </form>
</template>

<style scoped>
.luz-comment-form textarea {
  box-sizing: border-box;
  width: 100%;
  margin: 4px 0;
  padding: 4px 6px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  font: inherit;
  resize: vertical;
}

.luz-comment-form__actions {
  display: flex;
  gap: 6px;
}

.luz-comment-form__actions button {
  padding: 2px 10px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  cursor: pointer;
}

.luz-comment-form__actions button:disabled {
  opacity: 0.5;
  cursor: default;
}
</style>
