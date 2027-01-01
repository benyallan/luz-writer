<script setup lang="ts">
// A dialog of a pane (or of the app: AboutDialog), in front of the whole window (which is inert meanwhile: lifecycle/modals.ts).
// Escape closes it, and it starts at its [data-autofocus] control.
import { onBeforeUnmount, onMounted, useId, useTemplateRef } from 'vue'
import { modalsCovered, openModals } from '../../lifecycle/modals'

defineProps<{ title: string; wide?: boolean }>()
const emit = defineEmits<{ close: [] }>()
defineSlots<{ default?: () => unknown }>()

const box = useTemplateRef<HTMLElement>('box')
const titleId = useId()

function onKeydown(e: KeyboardEvent): void {
  if (e.key !== 'Escape' || modalsCovered.value) return
  e.preventDefault()
  emit('close')
}

onMounted(() => {
  openModals.value += 1
  // On the window: a click beside the fields takes the focus out of the dialog.
  window.addEventListener('keydown', onKeydown)
  box.value?.querySelector<HTMLElement>('[data-autofocus]')?.focus()
})
onBeforeUnmount(() => {
  openModals.value -= 1
  window.removeEventListener('keydown', onKeydown)
})
</script>

<template>
  <Teleport to="body">
    <div
      class="luz-modal"
      :inert="modalsCovered || undefined"
    >
      <div
        ref="box"
        class="luz-modal__box"
        :class="{ 'luz-modal__box--wide': wide }"
        role="dialog"
        aria-modal="true"
        :aria-labelledby="titleId"
        data-testid="luz-modal"
      >
        <h2 :id="titleId">
          {{ title }}
        </h2>
        <slot />
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.luz-modal {
  position: fixed;
  inset: 0;
  z-index: 900;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: rgb(0 0 0 / 45%);
}

.luz-modal__box {
  box-sizing: border-box;
  display: flex;
  flex-direction: column;
  width: 520px;
  max-width: 100%;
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

.luz-modal__box--wide {
  width: 760px;
}

.luz-modal__box h2 {
  margin: 0 0 12px;
  font-size: 15px;
}

.luz-modal__box :deep(form) {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-height: 0;
}

.luz-modal__box :deep(.luz-modal__field) {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.luz-modal__box :deep(:is(input[type='text'], input[type='search'], select)) {
  box-sizing: border-box;
  width: 100%;
  padding: 5px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  font: inherit;
}

.luz-modal__box :deep(.luz-modal__problem) {
  margin: 0;
  color: var(--luz-danger);
}

.luz-modal__box :deep(.luz-modal__hint) {
  margin: 0;
  color: var(--luz-fg-muted);
}

.luz-modal__box :deep(.luz-modal__buttons) {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
}

.luz-modal__box :deep(button) {
  padding: 4px 12px;
  border: 1px solid var(--luz-border);
  border-radius: 3px;
  background: var(--luz-bg-subtle);
  color: inherit;
  font: inherit;
  cursor: pointer;
}

.luz-modal__box :deep(button:disabled) {
  opacity: 0.5;
  cursor: default;
}

.luz-modal__box :deep(:is(button, input, select):focus-visible) {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: 1px;
}
</style>
