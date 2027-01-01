<script setup lang="ts">
// App root: theme tokens + shell. With no project open the workspace shows the welcome screen;
// with one open it shows the tab layout. Bridge errors surface as a dismissible toast.
import './styles/theme.css'
import { computed, defineAsyncComponent, nextTick, onMounted, onUnmounted, provide, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { wailsAppLifecycle } from './bridge'
import AppShell from './components/shell/AppShell.vue'
import StatusBar from './components/shell/StatusBar.vue'
import SettingsDialog from './components/shell/SettingsDialog.vue'
import PluginManager from './components/plugins/PluginManager.vue'
import QuitDialog from './components/shell/QuitDialog.vue'
import LayoutRenderer from './components/layout/LayoutRenderer.vue'
import WelcomeScreen from './components/welcome/WelcomeScreen.vue'
import ProjectTree from './components/tree/ProjectTree.vue'
import ErrorToast from './components/shell/ErrorToast.vue'
import { registerTabKinds } from './components/layout/tabKinds'
import { POP_OUT } from './components/layout/tabRegistry'
import { usePopOut } from './companion/usePopOut'
import { useWorkspaceStore } from './stores/workspace'
import { useLayoutStore } from './stores/layout'
import { useDocumentsStore } from './stores/documents'
import { useThemeStore } from './stores/theme'
import { useLayoutPersistence } from './composables/useLayoutPersistence'
import { useLayoutShortcuts } from './composables/useLayoutShortcuts'
import { installCloseGuard, type CloseGuard } from './lifecycle/closeGuard'
import { modalOpen, modalsCovered } from './lifecycle/modals'
import { settingsSaved, unsavedSettings } from './lifecycle/unsavedSettings'

registerTabKinds()

const AboutDialog = defineAsyncComponent(() => import('./components/shell/AboutDialog.vue')) // its texts are long

const workspace = useWorkspaceStore()
const layout = useLayoutStore()
useThemeStore() // sets <html data-theme>

// On a project switch these stores act in this order. Before the layout: the detached tabs come back first, and are saved with it.
const documents = useDocumentsStore() // first: text that is not saved stops the switch before that
const popOut = usePopOut()
provide(POP_OUT, (tab) => void popOut.popOut(tab))
const layoutPersistence = useLayoutPersistence(undefined, (session) => {
  void popOut.recover(session.companionWindows.map((w) => w.windowId))
})

/** Opens (or focuses) the project's export profiles tab. */
function openExportProfiles(): void {
  layout.open({ id: `export-profiles-${Date.now().toString(36)}`, kind: 'export-profiles', targetId: 'project', title: 'Export profiles', pinned: false })
}

/** The settings button while the settings show; it gets the focus back. */
const settingsButton = shallowRef<HTMLElement | null>(null)
const settingsOpen = computed(() => settingsButton.value !== null)

function closeSettings(): void {
  const button = settingsButton.value
  settingsButton.value = null
  void nextTick(() => button?.focus()) // no longer inert
}

function openProfilesFromSettings(): void {
  settingsButton.value = null
  openExportProfiles()
}

/** The settings button while the plugins show; it gets the focus back. */
const pluginsButton = shallowRef<HTMLElement | null>(null)

function openPluginsFromSettings(): void {
  pluginsButton.value = settingsButton.value
  settingsButton.value = null
}

function closePlugins(): void {
  const button = pluginsButton.value
  pluginsButton.value = null
  void nextTick(() => button?.focus()) // no longer inert
}

const aboutOpen = ref(false)
const aboutButton = useTemplateRef<HTMLElement>('aboutButton')

function closeAbout(): void {
  aboutOpen.value = false
  void nextTick(() => aboutButton.value?.focus()) // no longer inert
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
const closeGuard = shallowRef<CloseGuard | null>(null)
const closing = computed(() => closeGuard.value?.closing.value ?? false)
useLayoutShortcuts(() => workspace.isOpen && !workspace.busy && !closing.value && !settingsOpen.value && !modalOpen.value)
const unsavedTexts = computed(() => closeGuard.value?.asking.value ?? [])

// Settings belong to a project, and must not stay in front of the question about quitting.
watch(() => closing.value || !workspace.isOpen, (now) => {
  if (now && settingsOpen.value) closeSettings()
})

watch(closing, (now) => (modalsCovered.value = now), { flush: 'sync' })

// The inert shell loses the focus: give it back when the author stays.
let focused: Element | null = null
watch(closing, (now) => {
  // The settings close, and what had the focus there is gone with them.
  if (now) focused = settingsButton.value ?? document.activeElement
  else if (focused instanceof HTMLElement) void nextTick(() => (focused as HTMLElement).focus())
}, { flush: 'sync' })

onMounted(() => {
  void workspace.init()
  const lifecycle = wailsAppLifecycle()
  if (lifecycle) {
    closeGuard.value = installCloseGuard({
      ...lifecycle,
      flush: async () => {
        await Promise.allSettled([documents.flushAll(), settingsSaved(), popOut.closeAll()])
        await layoutPersistence.flush()
      },
      unsaved: () => [...documents.unsaved(), ...unsavedSettings(), ...popOut.unsaved()],
    })
  }
})

onUnmounted(() => closeGuard.value?.uninstall())
</script>

<template>
  <div id="luz-root">
    <AppShell
      :inert="closing || settingsOpen || modalOpen || undefined"
      :companion="false"
      :settings="workspace.isOpen"
      @settings="settingsButton = $event"
    >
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
          <button
            v-if="popOut.windows.length > 0"
            type="button"
            class="luz-status-button"
            data-testid="luz-bring-back"
            :disabled="workspace.busy"
            @click="popOut.bringBack()"
          >
            Bring back detached tabs
          </button>
          <template #right>
            <template v-if="workspace.isOpen">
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
            <button
              ref="aboutButton"
              type="button"
              class="luz-status-button"
              data-testid="luz-open-about"
              @click="aboutOpen = true"
            >
              About
            </button>
          </template>
        </StatusBar>
      </template>
    </AppShell>

    <SettingsDialog
      v-if="settingsOpen"
      @close="closeSettings"
      @profiles="openProfilesFromSettings"
      @plugins="openPluginsFromSettings"
    />

    <PluginManager
      v-if="pluginsButton"
      @close="closePlugins"
    />

    <AboutDialog
      v-if="aboutOpen"
      @close="closeAbout"
    />

    <ErrorToast :inert="unsavedTexts.length > 0 || undefined" />

    <QuitDialog
      v-if="closeGuard && unsavedTexts.length > 0"
      :texts="unsavedTexts"
      @stay="closeGuard.stay()"
      @quit="closeGuard.quitAnyway()"
    />
  </div>
</template>
