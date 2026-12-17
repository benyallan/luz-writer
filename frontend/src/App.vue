<script setup lang="ts">
// App root: theme tokens + shell. With no project open the workspace shows the welcome screen;
// with one open it shows the tab layout. Bridge errors surface as a dismissible toast.
import './styles/theme.css'
import { onMounted } from 'vue'
import AppShell from './components/shell/AppShell.vue'
import StatusBar from './components/shell/StatusBar.vue'
import LayoutRenderer from './components/layout/LayoutRenderer.vue'
import WelcomeScreen from './components/welcome/WelcomeScreen.vue'
import ProjectTree from './components/tree/ProjectTree.vue'
import NodeEditorTab from './components/editor/NodeEditorTab.vue'
import { registerTabKind } from './components/layout/tabRegistry'
import { useWorkspaceStore } from './stores/workspace'

registerTabKind('node-editor', NodeEditorTab)

const workspace = useWorkspaceStore()

onMounted(() => {
  void workspace.init()
})
</script>

<template>
  <div id="luz-root">
    <AppShell>
      <template #sidebar>
        <ProjectTree v-if="workspace.isOpen" />
      </template>
      <template #workspace>
        <LayoutRenderer v-if="workspace.isOpen" />
        <WelcomeScreen v-else />
      </template>
      <template #status>
        <StatusBar>
          <span
            v-if="workspace.manifest"
            data-testid="luz-project-title"
          >{{ workspace.manifest.title }}</span>
        </StatusBar>
      </template>
    </AppShell>

    <div
      v-if="workspace.lastError"
      class="luz-toast"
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
  </div>
</template>

<style scoped>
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
  border-left: 3px solid #d9534f;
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
