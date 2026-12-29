<script setup lang="ts">
// The last bridge error, until it is dismissed.
import { useWorkspaceStore } from '../../stores/workspace'

const workspace = useWorkspaceStore()
</script>

<template>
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
