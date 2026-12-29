<script setup lang="ts">
// App root: theme tokens + shell. With no project open the workspace shows the welcome screen;
// with one open it shows the tab layout. Bridge errors surface as a dismissible toast.
import './styles/theme.css'
import { computed, nextTick, onMounted, onUnmounted, shallowRef, useTemplateRef, watch } from 'vue'
import { wailsAppLifecycle } from './bridge'
import AppShell from './components/shell/AppShell.vue'
import StatusBar from './components/shell/StatusBar.vue'
import ThemeSelect from './components/shell/ThemeSelect.vue'
import QuitDialog from './components/shell/QuitDialog.vue'
import LayoutRenderer from './components/layout/LayoutRenderer.vue'
import WelcomeScreen from './components/welcome/WelcomeScreen.vue'
import ProjectTree from './components/tree/ProjectTree.vue'
import NodeEditorTab from './components/editor/NodeEditorTab.vue'
import ExportProfilesManager from './components/export/ExportProfilesManager.vue'
import PreambleFormTab from './components/export/PreambleFormTab.vue'
import { registerTabKind } from './components/layout/tabRegistry'
import { useWorkspaceStore } from './stores/workspace'
import { useLayoutStore } from './stores/layout'
import { useDocumentsStore } from './stores/documents'
import { useThemeStore } from './stores/theme'
import { useLayoutPersistence } from './composables/useLayoutPersistence'
import { useLayoutShortcuts } from './composables/useLayoutShortcuts'
import { installCloseGuard, type CloseGuard } from './lifecycle/closeGuard'
import { settingsSaved, unsavedSettings } from './lifecycle/unsavedSettings'

registerTabKind('node-editor', NodeEditorTab)
registerTabKind('export-profiles', ExportProfilesManager)
registerTabKind('preamble-form', PreambleFormTab)

const workspace = useWorkspaceStore()
const layout = useLayoutStore()
useThemeStore() // sets <html data-theme>, also while its selector is not shown

const layoutPersistence = useLayoutPersistence()

/** Opens (or focuses) the project's export profiles tab. */
function openExportProfiles(): void {
  layout.open({ id: `export-profiles-${Date.now().toString(36)}`, kind: 'export-profiles', targetId: 'project', title: 'Export profiles', pinned: false })
}

const welcome = useTemplateRef<InstanceType<typeof WelcomeScreen>>('welcome')

/** Closes the project; its button is gone then, so the welcome screen takes the focus (LW-286). */
async function closeProject(): Promise<void> {
  await workspace.closeProject()
  await nextTick()
  if (document.activeElement === null || document.activeElement === document.body) welcome.value?.focus()
}

// LW-204, LW-278: save pending edits before the app closes, and ask when some could not be, or
// when project settings are not saved (LW-285). Only in the Wails main window (not in tests
// or a companion browser window).
const documents = useDocumentsStore()
const closeGuard = shallowRef<CloseGuard | null>(null)
const closing = computed(() => closeGuard.value?.closing.value ?? false)
useLayoutShortcuts(() => workspace.isOpen && !workspace.busy && !closing.value)
const unsavedTexts = computed(() => closeGuard.value?.asking.value ?? [])

// The inert shell loses the focus: give it back when the author stays.
let focused: Element | null = null
watch(closing, (now) => {
  if (now) focused = document.activeElement
  else if (focused instanceof HTMLElement) void nextTick(() => (focused as HTMLElement).focus())
}, { flush: 'sync' })

onMounted(() => {
  void workspace.init()
  const lifecycle = wailsAppLifecycle()
  if (lifecycle) {
    closeGuard.value = installCloseGuard({
      ...lifecycle,
      flush: async () => {
        await Promise.allSettled([documents.flushAll(), settingsSaved(), layoutPersistence.flush()])
      },
      unsaved: () => [...documents.unsaved(), ...unsavedSettings()],
    })
  }
})

onUnmounted(() => closeGuard.value?.uninstall())
</script>

<template>
  <div id="luz-root">
    <AppShell :inert="closing || undefined">
      <template #sidebar>
        <ProjectTree v-if="workspace.isOpen" />
      </template>
      <template #workspace>
        <LayoutRenderer v-if="workspace.isOpen" />
        <WelcomeScreen
          v-else
          ref="welcome"
        />
      </template>
      <template #status>
        <StatusBar>
          <span
            v-if="workspace.manifest"
            class="luz-status-title"
            :title="workspace.manifest.title"
            data-testid="luz-project-title"
          >{{ workspace.manifest.title }}</span>
          <button
            v-if="workspace.isOpen"
            type="button"
            class="luz-status-button"
            data-testid="luz-open-export-profiles"
            @click="openExportProfiles"
          >
            Export profiles
          </button>
          <template #right>
            <template v-if="workspace.isOpen">
              <ThemeSelect />
              <button
                type="button"
                class="luz-status-button"
                data-testid="luz-open-project"
                :disabled="workspace.busy"
                @click="workspace.openProject()"
              >
                Open project…
              </button>
              <button
                type="button"
                class="luz-status-button"
                data-testid="luz-close-project"
                :disabled="workspace.busy"
                @click="closeProject"
              >
                Close project
              </button>
            </template>
          </template>
        </StatusBar>
      </template>
    </AppShell>

    <div
      v-if="workspace.lastError"
      class="luz-toast"
      :inert="unsavedTexts.length > 0 || undefined"
      role="alert"
      data-testid="luz-toast"
    >
      <code class="luz-toast__code">{{ workspace.lastError.code }}</code>
      <span class="luz-toast__message">{{ workspace.lastError.message }}</span>
      <button
        class="luz-toast__close"
        type="button"
        aria-label="Dismiss"
        data-testid="luz-toast-dismiss"
        @click="workspace.dismissError()"
      >
        ×
      </button>
    </div>

    <QuitDialog
      v-if="closeGuard && unsavedTexts.length > 0"
      :texts="unsavedTexts"
      @stay="closeGuard.stay()"
      @quit="closeGuard.quitAnyway()"
    />
  </div>
</template>

<style scoped>
.luz-status-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.luz-status-button {
  flex: none;
  padding: 0 8px;
  border: 1px solid var(--luz-border);
  border-radius: 3px;
  background: transparent;
  color: inherit;
  font: inherit;
  cursor: pointer;
  white-space: nowrap;
}

.luz-status-button:disabled {
  opacity: 0.5;
  cursor: default;
}

.luz-toast {
  position: fixed;
  right: 16px;
  bottom: calc(var(--luz-status-height) + 12px);
  display: flex;
  align-items: flex-start;
  gap: 8px;
  max-width: 420px;
  padding: 10px 12px;
  border: 1px solid var(--luz-border);
  border-left: 3px solid var(--luz-danger);
  border-radius: 4px;
  background: var(--luz-bg-subtle);
  color: var(--luz-fg);
  font-size: 13px;
  box-shadow: 0 4px 16px rgb(0 0 0 / 30%);
}

.luz-toast__code {
  font-weight: 600;
  white-space: nowrap;
}

.luz-toast__message {
  flex: 1 1 auto;
  overflow-wrap: anywhere;
}

.luz-toast__close {
  border: 0;
  background: transparent;
  color: var(--luz-fg-muted);
  font-size: 16px;
  line-height: 1;
  cursor: pointer;
}
</style>
