<script setup lang="ts">
// App root: theme tokens + shell. Panels (tree, editor, export) plug into the slots.
import './styles/theme.css'
import AppShell from './components/shell/AppShell.vue'
import StatusBar from './components/shell/StatusBar.vue'
</script>

<template>
  <div id="luz-root">
    <AppShell>
      <template #sidebar />
      <template #workspace />
      <template #status>
        <StatusBar />
      </template>
    </AppShell>
  </div>
</template>
