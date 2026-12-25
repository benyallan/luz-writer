<script setup lang="ts">
// `export-profiles` tab (LW-100): the project's export profiles (list, create, duplicate,
// delete, edit, save) and, in a second section, its compositions (LW-098 CompositionsEditor),
// since every profile builds one composition; a third section runs the batch export (LW-101);
// a fourth edits the project's typesetting defaults, which seed new profiles (LW-206).
import { computed, ref, watch } from 'vue'
import CompositionsEditor from '../compositions/CompositionsEditor.vue'
import BatchExportPanel from './BatchExportPanel.vue'
import EngineConfigEditor from '../preamble/EngineConfigEditor.vue'
import ProfileEditor from './ProfileEditor.vue'
import PresetGallery from './PresetGallery.vue'
import { useExportProfilesStore, TARGET_FORMATS, type ExportProfile } from '../../stores/exportProfiles'
import { useCompositionsStore } from '../../stores/compositions'
import { useLayoutStore } from '../../stores/layout'
import type { TabComponentProps } from '../layout/tabRegistry'

defineProps<Partial<TabComponentProps>>()

const store = useExportProfilesStore()
const compositions = useCompositionsStore()
const layout = useLayoutStore()
const section = ref<'profiles' | 'compositions' | 'export' | 'defaults'>('profiles')
const selectedId = ref<string | null>(null)
const pendingDelete = ref<string | null>(null)

watch(
  () => store.draft.map((p) => p.id),
  (ids) => {
    if (!selectedId.value || !ids.includes(selectedId.value)) selectedId.value = ids[0] ?? null
  },
  { immediate: true },
)

const selected = computed(() => (selectedId.value ? (store.get(selectedId.value) ?? null) : null))
const formatLabel = (f: string) => TARGET_FORMATS.find((t) => t.value === f)?.label ?? f
const hasProblems = (id: string) => Object.keys(store.problems.get(id) ?? {}).length > 0

function add(): void {
  selectedId.value = store.create().id
}

function duplicate(): void {
  if (selected.value) selectedId.value = store.duplicate(selected.value.id)?.id ?? selectedId.value
}

function remove(id: string): void {
  if (pendingDelete.value !== id) {
    pendingDelete.value = id
    return
  }
  pendingDelete.value = null
  store.remove(id)
}

function onEdit(next: ExportProfile): void {
  store.update(next.id, next)
}

function toggleEnabled(p: ExportProfile, enabled: boolean): void {
  store.update(p.id, { ...p, enabledInBatch: enabled })
}

function openPreamble(p: ExportProfile): void {
  layout.open({ id: `preamble-form-${p.id}-${Date.now().toString(36)}`, kind: 'preamble-form', targetId: p.id, title: `Typesetting: ${p.name}`, pinned: false })
}
</script>

<template>
  <section
    class="luz-export"
    data-testid="luz-export-profiles"
    aria-label="Export profiles"
  >
    <header class="luz-export__header">
      <nav
        class="luz-export__sections"
        role="tablist"
      >
        <button
          type="button"
          role="tab"
          :aria-selected="section === 'profiles'"
          data-testid="luz-export-section-profiles"
          @click="section = 'profiles'"
        >
          Profiles
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="section === 'compositions'"
          data-testid="luz-export-section-compositions"
          @click="section = 'compositions'"
        >
          Compositions
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="section === 'export'"
          data-testid="luz-export-section-export"
          @click="section = 'export'"
        >
          Export
        </button>
        <button
          type="button"
          role="tab"
          :aria-selected="section === 'defaults'"
          data-testid="luz-export-section-defaults"
          @click="section = 'defaults'"
        >
          Defaults
        </button>
      </nav>
      <template v-if="section === 'profiles'">
        <span
          v-if="store.dirty"
          class="luz-export__muted"
          data-testid="luz-export-dirty"
        >Unsaved changes</span>
        <span
          v-if="store.invalidCount > 0"
          class="luz-export__problem"
          data-testid="luz-export-invalid"
        >Fix {{ store.invalidCount }} profile(s) to save</span>
        <button
          type="button"
          data-testid="luz-export-revert"
          :disabled="!store.dirty || store.saving"
          @click="store.revert()"
        >
          Revert
        </button>
        <button
          type="button"
          class="luz-export__primary"
          data-testid="luz-export-save"
          :disabled="!store.canSave"
          @click="store.save()"
        >
          {{ store.saving ? 'Saving…' : 'Save' }}
        </button>
      </template>
    </header>

    <CompositionsEditor
      v-if="section === 'compositions'"
      class="luz-export__fill"
    />

    <BatchExportPanel
      v-else-if="section === 'export'"
      class="luz-export__fill"
      :dirty="store.dirty"
      :compositions-dirty="compositions.dirty"
    />

    <EngineConfigEditor
      v-else-if="section === 'defaults'"
      class="luz-export__fill"
    />

    <div
      v-else
      class="luz-export__body"
    >
      <nav
        class="luz-export__list"
        aria-label="Profile list"
      >
        <ul role="listbox">
          <li
            v-for="p in store.draft"
            :key="p.id"
            role="option"
            :aria-selected="p.id === selectedId"
            :class="{ 'is-selected': p.id === selectedId }"
            data-testid="luz-export-profile-item"
            @click="selectedId = p.id"
          >
            <input
              type="checkbox"
              :checked="p.enabledInBatch"
              :aria-label="`Include ${p.name} in Export all`"
              data-testid="luz-export-profile-enabled"
              @click.stop
              @change="toggleEnabled(p, ($event.target as HTMLInputElement).checked)"
            >
            <span class="luz-export__name">{{ p.name || 'Untitled' }}</span>
            <span class="luz-export__muted">{{ formatLabel(p.targetFormat) }}</span>
            <span
              v-if="hasProblems(p.id)"
              aria-label="Has problems"
            >⚠</span>
          </li>
        </ul>
        <button
          type="button"
          data-testid="luz-export-add"
          @click="add"
        >
          + New profile
        </button>
        <PresetGallery />
      </nav>

      <div
        v-if="selected"
        class="luz-export__editor"
      >
        <ProfileEditor
          :key="selected.id"
          :model-value="selected"
          :compositions="store.compositions"
          :problems="store.problems.get(selected.id) ?? {}"
          :taken-slugs="store.takenSlugs(selected)"
          :saved-slug="store.savedSlug(selected.id)"
          @update:model-value="onEdit"
          @open-preamble="openPreamble(selected)"
        />
        <footer class="luz-export__footer">
          <button
            type="button"
            data-testid="luz-export-duplicate"
            @click="duplicate"
          >
            Duplicate
          </button>
          <button
            type="button"
            data-testid="luz-export-delete"
            @click="remove(selected.id)"
          >
            {{ pendingDelete === selected.id ? 'Click again to delete' : 'Delete' }}
          </button>
        </footer>
      </div>
      <p
        v-else
        class="luz-export__empty"
        data-testid="luz-export-empty"
      >
        No export profiles yet. Create one to export your book.
      </p>
    </div>
  </section>
</template>

<style scoped>
.luz-export {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  color: var(--luz-fg);
  font-size: 13px;
}

.luz-export__header {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 12px;
  border-bottom: 1px solid var(--luz-border);
}

.luz-export__sections {
  display: flex;
  gap: 2px;
  margin-right: auto;
}

.luz-export__sections button[aria-selected='true'] {
  background: var(--luz-bg-activity);
  font-weight: 600;
}

.luz-export button {
  padding: 3px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-export button:disabled {
  opacity: 0.4;
}

.luz-export__primary:not(:disabled) {
  border-color: var(--luz-focus-ring);
}

.luz-export__fill {
  flex: 1 1 auto;
  min-height: 0;
}

.luz-export__body {
  display: flex;
  flex: 1 1 auto;
  min-height: 0;
}

.luz-export__list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  width: 230px;
  padding: 8px;
  border-right: 1px solid var(--luz-border);
  overflow: auto;
}

.luz-export__list ul {
  margin: 0;
  padding: 0;
  list-style: none;
}

.luz-export__list li {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 4px 6px;
  border-radius: 4px;
  cursor: pointer;
}

.luz-export__list li.is-selected {
  background: var(--luz-bg-activity);
}

.luz-export__name {
  flex: 1 1 auto;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.luz-export__editor {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: 16px;
  padding: 12px 16px;
  overflow: auto;
}

.luz-export__footer {
  display: flex;
  gap: 8px;
}

.luz-export__muted,
.luz-export__empty {
  color: var(--luz-fg-muted);
}

.luz-export__empty {
  padding: 16px;
}

.luz-export__problem {
  color: #e5534b;
}
</style>
