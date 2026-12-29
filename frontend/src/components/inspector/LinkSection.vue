<script setup lang="ts">
// The link and the cross-reference at the cursor, in the Inspector (LW-095).
import { computed } from 'vue'
import type { EditorState } from '@tiptap/pm/state'
import { linkAt, type LinkName } from '../../editor/links'
import type { CrossRefDisplayMode, CrossRefNavigation } from '../../editor/schema'
import { useAnchorsStore } from '../../stores/anchors'
import { DISPLAY_MODES } from '../editor/displayModes'

const props = defineProps<{ state: EditorState }>()
const emit = defineEmits<{ edit: [name: LinkName]; navigate: [target: CrossRefNavigation] }>()

const anchors = useAnchorsStore()
const link = computed(() => linkAt(props.state, 'externalLink')?.attrs ?? null)
const reference = computed(() => {
  const attrs = linkAt(props.state, 'crossRef')?.attrs
  if (!attrs) return null
  const nodeId = String(attrs.targetNodeId)
  const anchorId = String(attrs.targetAnchorId)
  return {
    target: { nodeId, anchorId },
    broken: anchors.isBroken(nodeId, anchorId),
    place: anchors.find(nodeId, anchorId),
    mode: DISPLAY_MODES[attrs.displayMode as CrossRefDisplayMode],
  }
})
</script>

<template>
  <section
    v-if="link"
    class="luz-inspector-link"
    data-testid="luz-inspector-externalLink"
  >
    <h2>Link</h2>
    <p>{{ link.url }}</p>
    <button
      type="button"
      data-testid="luz-inspector-edit-link"
      @click="emit('edit', 'externalLink')"
    >
      Edit…
    </button>
  </section>
  <section
    v-if="reference"
    class="luz-inspector-link"
    data-testid="luz-inspector-crossRef"
  >
    <h2>Cross-reference</h2>
    <p
      v-if="reference.broken"
      class="luz-inspector-link__broken"
      data-testid="luz-inspector-broken"
    >
      Its place “{{ reference.target.anchorId }}” no longer exists. The export reports it as an error.
    </p>
    <p v-else>
      {{ reference.place ? `${reference.place.nodeTitle} › ${reference.place.previewText || reference.target.anchorId}` : reference.target.anchorId }}
    </p>
    <p>The book shows: {{ reference.mode }}</p>
    <button
      type="button"
      data-testid="luz-inspector-go"
      :disabled="reference.broken"
      @click="emit('navigate', reference.target)"
    >
      Go to target
    </button>
    <button
      type="button"
      data-testid="luz-inspector-edit-ref"
      @click="emit('edit', 'crossRef')"
    >
      Edit…
    </button>
  </section>
</template>

<style scoped>
.luz-inspector-link {
  margin-top: 20px;
}

.luz-inspector-link h2 {
  margin: 0 0 4px;
  font-size: 13px;
}

.luz-inspector-link p {
  margin: 0 0 6px;
  color: var(--luz-fg-muted);
  overflow-wrap: anywhere;
}

.luz-inspector-link .luz-inspector-link__broken {
  color: var(--luz-danger);
}

.luz-inspector-link button {
  margin-right: 6px;
  padding: 2px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  font: inherit;
  cursor: pointer;
}

.luz-inspector-link button:disabled {
  opacity: 0.5;
  cursor: default;
}
</style>
