<script setup lang="ts">
// The settings of the open project in one place (LW-334): theme, typesetting defaults (TeX engine,
// fonts, paper) and the way to the export profiles and the plugins. The rest of the window is inert while it shows
// (App.vue). Typesetting changes that are not saved stay in their store when it closes.
import { onBeforeUnmount, onMounted, ref } from 'vue'
import EngineConfigEditor from '../preamble/EngineConfigEditor.vue'
import ThemeSelect from './ThemeSelect.vue'

const emit = defineEmits<{ close: []; profiles: []; plugins: [] }>()

const closeButton = ref<HTMLButtonElement | null>(null)

function onKeydown(e: KeyboardEvent): void {
  if (e.key !== 'Escape') return
  e.preventDefault()
  emit('close')
}

onMounted(() => {
  // On the window: a click beside the fields takes the focus out of the dialog.
  window.addEventListener('keydown', onKeydown)
  closeButton.value?.focus()
})
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))
</script>

<template>
  <div class="luz-settings">
    <div
      class="luz-settings__box"
      role="dialog"
      aria-modal="true"
      aria-labelledby="luz-settings-title"
      data-testid="luz-settings"
    >
      <header class="luz-settings__header">
        <h1
          id="luz-settings-title"
          class="luz-settings__title"
        >
          Settings
        </h1>
        <button
          ref="closeButton"
          type="button"
          class="luz-settings__button"
          data-testid="luz-settings-close"
          @click="emit('close')"
        >
          Close
        </button>
      </header>

      <section class="luz-settings__row">
        <h2>Appearance</h2>
        <ThemeSelect />
      </section>

      <section class="luz-settings__row">
        <h2>Export profiles</h2>
        <span class="luz-settings__hint">Format, engine and typography of each version of the book.</span>
        <button
          type="button"
          class="luz-settings__button"
          data-testid="luz-settings-profiles"
          @click="emit('profiles')"
        >
          Open export profiles
        </button>
      </section>

      <section class="luz-settings__row">
        <h2>Plugins</h2>
        <span class="luz-settings__hint">For every project on this computer.</span>
        <button
          type="button"
          class="luz-settings__button"
          data-testid="luz-settings-plugins"
          @click="emit('plugins')"
        >
          Manage plugins
        </button>
      </section>

      <EngineConfigEditor class="luz-settings__fill" />
    </div>
  </div>
</template>

<style scoped>
.luz-settings {
  position: fixed;
  inset: 0;
  z-index: 900;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: rgb(0 0 0 / 45%);
}

.luz-settings__box {
  box-sizing: border-box;
  display: flex;
  flex-direction: column;
  width: 760px;
  max-width: 100%;
  height: 100%;
  max-height: 720px;
  overflow: hidden;
  border: 1px solid var(--luz-border);
  border-radius: 6px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  font-size: 13px;
  box-shadow: 0 8px 32px rgb(0 0 0 / 40%);
}

.luz-settings__header,
.luz-settings__row {
  display: flex;
  flex: none;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-bottom: 1px solid var(--luz-border);
}

.luz-settings__title {
  margin: 0 auto 0 0;
  font-size: 16px;
}

.luz-settings__row h2 {
  margin: 0 auto 0 0;
  font-size: 14px;
}

.luz-settings__hint {
  color: var(--luz-fg-muted);
  font-size: 12px;
}

.luz-settings__fill {
  flex: 1 1 0;
}

.luz-settings__button {
  padding: 4px 12px;
  border: 1px solid var(--luz-border);
  border-radius: 3px;
  background: var(--luz-bg-subtle);
  color: inherit;
  font: inherit;
  cursor: pointer;
}

.luz-settings__button:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: 1px;
}
</style>
