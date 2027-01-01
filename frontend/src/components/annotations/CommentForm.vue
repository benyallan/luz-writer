<script setup lang="ts">
// The text of a comment being written or changed (LW-344). What is typed is never lost: it is stored
// before the form goes away, whatever the reason, and when everything is saved (LW-345).
import { onBeforeUnmount, onMounted, ref, useTemplateRef, watch } from 'vue'

const props = defineProps<{ text: string }>()
const emit = defineEmits<{
  /** `done`: the author asked for it, and goes back to the text. Otherwise the form stays. */
  save: [text: string, done: boolean]
  /** `original`: the text from before the form opened; it may have been stored since. */
  cancel: [original: string]
}>()

const typed = ref(props.text)
const field = useTemplateRef<HTMLTextAreaElement>('field')
onMounted(() => field.value?.focus())

/** What Cancel goes back to. */
let original = props.text
/** Something was typed that is not stored yet. */
let unsaved = false

// Changed elsewhere, such as in another pane: that is the text now, unless the author is changing it too.
watch(() => props.text, (now) => {
  if (now === typed.value) return
  original = now
  if (!unsaved) typed.value = now
})

function save(): void {
  if (typed.value.trim() === '') return
  unsaved = false
  emit('save', typed.value, true)
}

function cancel(): void {
  unsaved = false
  emit('cancel', original)
}

function flush(): void {
  if (!unsaved || typed.value.trim() === '') return
  // A new comment may have no place yet: it is tried again.
  unsaved = props.text === ''
  emit('save', typed.value, false)
}
defineExpose({ flush })
onBeforeUnmount(flush)

function onEscape(): void {
  if (typed.value === original || typed.value.trim() === '') cancel()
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
      v-model="typed"
      rows="4"
      aria-label="Comment"
      data-testid="luz-comment-text"
      @keydown.ctrl.enter.prevent="save"
      @keydown.meta.enter.prevent="save"
      @input="unsaved = true"
      @keydown.esc.stop="onEscape"
    />
    <div class="luz-comment-form__actions">
      <button
        type="submit"
        title="Save (Ctrl+Enter)"
        data-testid="luz-comment-save"
        :disabled="typed.trim() === ''"
      >
        Save
      </button>
      <button
        type="button"
        data-testid="luz-comment-cancel"
        @click="cancel"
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
