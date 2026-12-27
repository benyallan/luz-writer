<script setup lang="ts">
// Welcome screen (no project open): create a project (name, then a folder chosen in Go's native
// dialog) or open an existing one. Buttons are disabled while a call runs, so only one folder
// dialog is ever open.
import { computed, ref, useTemplateRef } from 'vue'
import { useWorkspaceStore } from '../../stores/workspace'

const store = useWorkspaceStore()
const name = ref('')
const nameField = useTemplateRef<HTMLInputElement>('nameField')
const canCreate = computed<boolean>(() => name.value.trim() !== '' && !store.busy)

function create(): void {
  if (!canCreate.value) return
  void store.createProject(name.value)
}

function open(): void {
  void store.openProject()
}

defineExpose({ focus: () => nameField.value?.focus() })
</script>

<template>
  <section
    class="luz-welcome"
    data-testid="luz-welcome"
    aria-labelledby="luz-welcome-title"
  >
    <h1
      id="luz-welcome-title"
      class="luz-welcome__title"
    >
      Luz Writer
    </h1>

    <form
      class="luz-welcome__create"
      data-testid="luz-welcome-create"
      @submit.prevent="create"
    >
      <label
        class="luz-welcome__label"
        for="luz-welcome-name"
      >New project</label>
      <input
        id="luz-welcome-name"
        ref="nameField"
        v-model="name"
        class="luz-welcome__input"
        data-testid="luz-welcome-name"
        type="text"
        placeholder="Project title"
        autocomplete="off"
        :disabled="store.busy"
      >
      <button
        class="luz-welcome__button luz-welcome__button--primary"
        data-testid="luz-welcome-create-button"
        type="submit"
        :disabled="!canCreate"
      >
        Create…
      </button>
    </form>

    <button
      class="luz-welcome__button"
      data-testid="luz-welcome-open-button"
      type="button"
      :disabled="store.busy"
      @click="open"
    >
      Open project…
    </button>
  </section>
</template>

<style scoped>
.luz-welcome {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 16px;
  max-width: 420px;
  margin: 64px auto;
  padding: 0 24px;
}

.luz-welcome__title {
  margin: 0;
  font-size: 24px;
  font-weight: 600;
}

.luz-welcome__create {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  width: 100%;
}

.luz-welcome__label {
  flex: 0 0 100%;
  color: var(--luz-fg-muted);
  font-size: 13px;
}

.luz-welcome__input {
  flex: 1 1 auto;
  min-width: 0;
  padding: 6px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-welcome__button {
  padding: 6px 12px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg-subtle);
  color: var(--luz-fg);
  cursor: pointer;
}

.luz-welcome__button--primary {
  border-color: var(--luz-focus-ring);
}

.luz-welcome__button:disabled,
.luz-welcome__input:disabled {
  opacity: 0.5;
  cursor: default;
}

.luz-welcome__input:focus-visible,
.luz-welcome__button:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: 1px;
}
</style>
