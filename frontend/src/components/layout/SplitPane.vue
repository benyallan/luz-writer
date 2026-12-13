<script setup lang="ts">
// One split of the layout tree: two panes and a draggable splitter (Reka UI Splitter).
// The store owns the sizes: the splitter reports its layout to store.resize, and size changes
// coming from the store (normalised, clamped to 10..90) are pushed back into the panels.
import { ref, watch } from 'vue'
import { SplitterGroup, SplitterPanel, SplitterResizeHandle } from 'reka-ui'
import type { SplitPaneNode } from '../../layout/types'
import { useLayoutStore } from '../../stores/layout'

const props = defineProps<{ node: SplitPaneNode }>()

defineSlots<{
  first?: () => unknown
  second?: () => unknown
}>()

const store = useLayoutStore()
const firstPanel = ref<InstanceType<typeof SplitterPanel> | null>(null)

/** Keyboard step (percent) for the arrow keys on the splitter. */
const KEYBOARD_STEP = 5

function onLayout(sizes: number[]): void {
  const [a, b] = sizes
  if (a === undefined || b === undefined) return
  store.resize(props.node.id, [a, b])
}

watch(
  () => props.node.sizes[0],
  (size) => {
    const panel = firstPanel.value
    if (!panel) return
    let current: number
    try {
      current = panel.getSize()
    } catch {
      // The group has not computed its first layout yet; it will start from defaultSize,
      // which is bound to the store's current size.
      return
    }
    if (Math.abs(current - size) > 0.005) panel.resize(size)
  },
)
</script>

<template>
  <SplitterGroup
    :id="node.id"
    class="luz-split"
    :class="`luz-split--${node.direction}`"
    :direction="node.direction"
    :keyboard-resize-by="KEYBOARD_STEP"
    :data-split-id="node.id"
    data-testid="luz-split"
    @layout="onLayout"
  >
    <SplitterPanel
      :id="`${node.id}-first`"
      ref="firstPanel"
      class="luz-split__pane"
      :order="1"
      :default-size="node.sizes[0]"
      :min-size="10"
      :max-size="90"
    >
      <slot name="first" />
    </SplitterPanel>
    <SplitterResizeHandle
      :id="`${node.id}-handle`"
      class="luz-split__handle"
      data-testid="luz-splitter"
    />
    <SplitterPanel
      :id="`${node.id}-second`"
      class="luz-split__pane"
      :order="2"
      :default-size="node.sizes[1]"
      :min-size="10"
      :max-size="90"
    >
      <slot name="second" />
    </SplitterPanel>
  </SplitterGroup>
</template>

<style scoped>
.luz-split {
  width: 100%;
  height: 100%;
}

.luz-split__pane {
  display: flex;
  min-width: 0;
  min-height: 0;
}

.luz-split__handle {
  flex: 0 0 4px;
  background: var(--luz-border);
}

.luz-split__handle[data-state='drag'],
.luz-split__handle[data-state='hover'],
.luz-split__handle:focus-visible {
  background: var(--luz-accent);
  outline: none;
}

.luz-split--horizontal > .luz-split__handle {
  cursor: col-resize;
}

.luz-split--vertical > .luz-split__handle {
  cursor: row-resize;
}
</style>
