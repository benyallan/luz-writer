<script setup lang="ts">
// Plugin export presets (EP-02). Cloning needs ExportBridge.ClonePluginExportPreset and the
// plugin preset registry, which arrive with plugin support (LW-069); until then the gallery
// says so instead of offering presets it cannot clone.
</script>

<template>
  <section
    class="luz-presets"
    data-testid="luz-preset-gallery"
    aria-label="Plugin presets"
  >
    <h3>Plugin presets</h3>
    <p
      class="luz-presets__empty"
      data-testid="luz-preset-empty"
    >
      Ready-made profiles from plugins will appear here once plugins are supported.
    </p>
  </section>
</template>

<style scoped>
.luz-presets h3 {
  margin: 0 0 4px;
  font-size: 13px;
}

.luz-presets__empty {
  margin: 0;
  color: var(--luz-fg-muted);
  font-size: 12px;
}
</style>
