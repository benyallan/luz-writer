<script setup lang="ts">
// Renders the layout tree recursively: splits become SplitPane, leaves become TabGroup.
// Without a `node` prop it renders the layout store's root (or only the maximized group).
import { computed } from 'vue'
import { findGroup } from '../../layout/ops'
import type { LayoutNode } from '../../layout/types'
import { useLayoutStore } from '../../stores/layout'
import SplitPane from './SplitPane.vue'
import TabGroup from './TabGroup.vue'

const props = defineProps<{
  /** Subtree to render; omitted at the top level, where the store's root is used. */
  node?: LayoutNode
}>()

const store = useLayoutStore()

const current = computed<LayoutNode>(() => {
  if (props.node) return props.node
  const maximized = store.maximizedGroupId === null ? null : findGroup(store.root, store.maximizedGroupId)
  return maximized ?? store.root
})
</script>

<template>
  <div
    class="luz-layout"
    :data-testid="node ? undefined : 'luz-layout'"
  >
    <SplitPane
      v-if="current.type === 'split'"
      :key="current.id"
      :node="current"
    >
      <template #first>
        <LayoutRenderer :node="current.first" />
      </template>
      <template #second>
        <LayoutRenderer :node="current.second" />
      </template>
    </SplitPane>
    <TabGroup
      v-else
      :key="current.id"
      :group="current"
    />
  </div>
</template>

<style scoped>
.luz-layout {
  display: flex;
  width: 100%;
  height: 100%;
  min-width: 0;
  min-height: 0;
}
</style>
