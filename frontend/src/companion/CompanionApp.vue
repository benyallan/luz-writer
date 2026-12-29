<script setup lang="ts">
// The page of a companion window (LW-104): its own tab layout, without the project tree and without
// what belongs to the main window (open, create or close a project, the theme). See usePopOut for
// how such a window begins and ends.
import '../styles/theme.css'
import { computed, onMounted, onUnmounted, shallowRef, watch, watchEffect } from 'vue'
import { CompanionWsTransport, PluginAndWindowBridge, getTransport, toBridgeError, windowId, type LinkStatus } from '../bridge'
import AppShell from '../components/shell/AppShell.vue'
import ErrorToast from '../components/shell/ErrorToast.vue'
import StatusBar from '../components/shell/StatusBar.vue'
import LayoutRenderer from '../components/layout/LayoutRenderer.vue'
import { registerTabKinds } from '../components/layout/tabKinds'
import { useLayoutPersistence, type SessionPart } from '../composables/useLayoutPersistence'
import { useLayoutShortcuts } from '../composables/useLayoutShortcuts'
import { scopeIds, unscopeIds } from '../layout/session'
import type { LayoutNode } from '../layout/types'
import { modalOpen, modalsCovered } from '../lifecycle/modals'
import { settingsSaved, unsavedSettings } from '../lifecycle/unsavedSettings'
import { useDocumentsStore } from '../stores/documents'
import { useLayoutStore } from '../stores/layout'
import { useSessionStore, type WorkspaceSession } from '../stores/session'
import { useThemeStore } from '../stores/theme'
import { useWorkspaceStore } from '../stores/workspace'

/** Less than closeWait of the server (2 s), which closes a window that does not answer. */
const FLUSH_TIMEOUT_MS = 1500

registerTabKinds()
const workspace = useWorkspaceStore()
const documents = useDocumentsStore()
const layout = useLayoutStore()
const session = useSessionStore()
useThemeStore() // sets <html data-theme>

const ownEntry = (s: WorkspaceSession) => s.companionWindows.find((w) => w.windowId === windowId)
const ownPart: SessionPart = {
  read: (s) => {
    const own = ownEntry(s)
    return own && unscopeIds(own.layout as unknown as LayoutNode, windowId)
  },
  write: (s, root) => {
    const own = ownEntry(s)
    if (!own) return
    own.layout = scopeIds(root, windowId) as unknown as typeof own.layout
    own.geometry = {
      x: Math.round(window.screenX),
      y: Math.round(window.screenY),
      width: Math.max(1, Math.round(window.outerWidth)),
      height: Math.max(1, Math.round(window.outerHeight)),
    } as typeof own.geometry
  },
}
const layoutPersistence = useLayoutPersistence(ownPart, () => {
  // The main window does not know where this one is.
  session.update((s) => ownPart.write(s, layout.root)).catch((e: unknown) => {
    workspace.lastError = toBridgeError(e)
  })
})

const link = shallowRef<LinkStatus>('back')
/** From the request to close until the window is closed or stays open: no typing meanwhile. */
const closing = shallowRef(false)
/** Text that was not saved when the connection ended: it stays on screen, to be copied. */
const lost = shallowRef<string[]>([])
const inert = computed(() => link.value === 'lost' || (link.value === 'closed' && lost.value.length === 0) || closing.value)
useLayoutShortcuts(() => workspace.isOpen && !workspace.busy && !inert.value && !modalOpen.value)
watch(inert, (now) => (modalsCovered.value = now))

const unsaved = () => [...documents.unsaved(), ...unsavedSettings()]

/** Saves everything; resolves to why the window must stay open, or null. */
async function prepareToClose(): Promise<string | null> {
  closing.value = true
  let timer: ReturnType<typeof setTimeout> | undefined
  const timeout = new Promise<void>((resolve) => {
    timer = setTimeout(resolve, FLUSH_TIMEOUT_MS)
  })
  await Promise.race([Promise.allSettled([documents.flushAll(), settingsSaved(), layoutPersistence.flush()]), timeout])
  clearTimeout(timer)
  const left = unsaved()
  if (left.length === 0) return null
  closing.value = false
  return left.map((t) => `“${t.title}” is not saved in a detached window: ${t.reason}.`).join(' ')
}

/** Asks Go to close this window; Go then sends the request to close, as it does for the main window. */
async function returnTabs(): Promise<void> {
  try {
    await PluginAndWindowBridge.CloseCompanionWindow(windowId)
  } catch (e) {
    // The connection ends before the answer when the window was closed.
    if (!closing.value) workspace.lastError = toBridgeError(e)
  }
}

function onStatus(status: LinkStatus): void {
  link.value = status
  if (status === 'back') void workspace.refresh()
  if (status !== 'closed') return
  lost.value = unsaved().map((t) => t.title)
  closing.value = false
  if (lost.value.length === 0) window.close() // browsers allow it for some pages only
}

function save(): void {
  void documents.flushAll()
}

function onBeforeUnload(e: BeforeUnloadEvent): void {
  if (unsaved().length === 0) return
  if (link.value !== 'closed') save()
  e.preventDefault()
}

onMounted(() => {
  const transport = getTransport()
  if (transport instanceof CompanionWsTransport) {
    transport.onStatus(onStatus)
    transport.onCloseRequest(prepareToClose)
  }
  window.addEventListener('blur', save)
  window.addEventListener('beforeunload', onBeforeUnload)
  void workspace.init()
})
onUnmounted(() => {
  window.removeEventListener('blur', save)
  window.removeEventListener('beforeunload', onBeforeUnload)
})
watchEffect(() => {
  document.title = workspace.manifest ? `${workspace.manifest.title} – Luz Writer` : 'Luz Writer'
})
</script>

<template>
  <div id="luz-root">
    <div
      v-if="link !== 'back'"
      class="luz-companion-notice"
      role="status"
      data-testid="luz-companion-notice"
    >
      <template v-if="link === 'lost'">
        Connecting to Luz Writer again…
      </template>
      <template v-else-if="lost.length > 0">
        The connection to Luz Writer has ended, and {{ lost.map((t) => `“${t}”`).join(', ') }} could not be saved. Copy the text before you close this page.
      </template>
      <template v-else>
        This window is closed, and its tabs are in the main window. You can close this page.
      </template>
    </div>
    <AppShell
      v-if="link !== 'closed' || lost.length > 0"
      companion
      :inert="inert || modalOpen || undefined"
    >
      <template #workspace>
        <LayoutRenderer v-if="workspace.isOpen" />
      </template>
      <template #status>
        <StatusBar>
          <span
            v-if="workspace.manifest"
            class="luz-status-title"
            :title="workspace.manifest.title"
          >{{ workspace.manifest.title }}</span>
          <template #right>
            <button
              type="button"
              class="luz-status-button"
              data-testid="luz-return-tabs"
              @click="returnTabs"
            >
              Return tabs to the main window
            </button>
          </template>
        </StatusBar>
      </template>
    </AppShell>
    <ErrorToast v-if="link !== 'closed'" />
  </div>
</template>

<style scoped>
#luz-root {
  display: flex;
  flex-direction: column;
}

.luz-companion-notice {
  flex: none;
  padding: 12px 16px;
  border-bottom: 1px solid var(--luz-border);
  background: var(--luz-bg-subtle);
  color: var(--luz-fg);
}
</style>
