<script setup lang="ts">
// Asks before quitting loses text that could not be saved (LW-278) or project settings that were
// not (LW-285). The rest of the window is
// inert while it shows (App.vue), so the focus stays between its two buttons.
import { onBeforeUnmount, onMounted, ref } from 'vue'
import type { UnsavedText } from '../../lifecycle/closeGuard'

defineProps<{ texts: UnsavedText[] }>()
const emit = defineEmits<{ stay: []; quit: [] }>()

const stayButton = ref<HTMLButtonElement | null>(null)

function onKeydown(e: KeyboardEvent): void {
  if (e.key !== 'Escape') return
  e.preventDefault()
  emit('stay')
}

onMounted(() => {
  // On the window: a click beside the buttons takes the focus out of the dialog.
  window.addEventListener('keydown', onKeydown)
  stayButton.value?.focus()
})
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))
</script>

<template>
  <div class="luz-quit">
    <div
      class="luz-quit__box"
      role="alertdialog"
      aria-modal="true"
      aria-labelledby="luz-quit-title"
      aria-describedby="luz-quit-text"
      data-testid="luz-quit-dialog"
    >
      <h2
        id="luz-quit-title"
        class="luz-quit__title"
      >
        Some changes are not saved
      </h2>
      <div id="luz-quit-text">
        <ul class="luz-quit__list">
          <li
            v-for="t in texts"
            :key="t.nodeId"
          >
            <strong>{{ t.title }}</strong>: {{ t.reason }}
          </li>
        </ul>
        <p>If you quit now, the changes that are not saved are lost.</p>
      </div>
      <div class="luz-quit__buttons">
        <button
          type="button"
          class="luz-quit__button luz-quit__button--danger"
          data-testid="luz-quit-anyway"
          @click="emit('quit')"
        >
          Quit without saving
        </button>
        <button
          ref="stayButton"
          type="button"
          class="luz-quit__button"
          data-testid="luz-quit-stay"
          @click="emit('stay')"
        >
          Stay
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.luz-quit {
  position: fixed;
  inset: 0;
  z-index: 1000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
  background: rgb(0 0 0 / 45%);
}

.luz-quit__box {
  box-sizing: border-box;
  max-width: 480px;
  max-height: 100%;
  overflow: auto;
  padding: 16px 20px;
  border: 1px solid var(--luz-border);
  border-radius: 6px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  font-size: 13px;
  box-shadow: 0 8px 32px rgb(0 0 0 / 40%);
}

.luz-quit__title {
  margin: 0 0 8px;
  font-size: 15px;
}

.luz-quit__list {
  margin: 0;
  padding-left: 20px;
  overflow-wrap: anywhere;
}

.luz-quit__buttons {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
}

.luz-quit__button {
  padding: 4px 12px;
  border: 1px solid var(--luz-border);
  border-radius: 3px;
  background: var(--luz-bg-subtle);
  color: inherit;
  font: inherit;
  cursor: pointer;
}

.luz-quit__button--danger {
  color: var(--luz-danger);
}

.luz-quit__button:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: 1px;
}
</style>
