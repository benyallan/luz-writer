<script setup lang="ts">
// Makes, changes or removes a crossRef: a place of the project, and what the book shows there (LW-095).
import { computed, ref } from 'vue'
import type { LinkTarget } from '../../editor/links'
import type { CrossRefDisplayMode } from '../../editor/schema'
import { useAnchorsStore } from '../../stores/anchors'
import AnchorPicker, { type AnchorTarget } from './AnchorPicker.vue'
import { DISPLAY_MODES } from './displayModes'
import ModalBox from './ModalBox.vue'

const props = defineProps<{ target: LinkTarget }>()
const emit = defineEmits<{
  save: [attrs: { targetNodeId: string; targetAnchorId: string; displayMode: CrossRefDisplayMode }, text: string]
  remove: []
  close: []
}>()

const anchors = useAnchorsStore()
void anchors.refresh()

const old = props.target.attrs
const place = ref<AnchorTarget | null>(old ? { nodeId: String(old.targetNodeId), anchorId: String(old.targetAnchorId) } : null)
const mode = ref((old?.displayMode as CrossRefDisplayMode | undefined) ?? 'selection')
const text = ref('')

const broken = computed(() => place.value !== null && anchors.isBroken(place.value.nodeId, place.value.anchorId))

function save(): void {
  if (!place.value || broken.value) return
  const { nodeId, anchorId } = place.value
  const preview = anchors.find(nodeId, anchorId)?.previewText.trim()
  emit('save', { targetNodeId: nodeId, targetAnchorId: anchorId, displayMode: mode.value }, text.value.trim() || preview || anchorId)
}
</script>

<template>
  <ModalBox
    :title="old ? 'Edit cross-reference' : 'Insert cross-reference'"
    @close="emit('close')"
  >
    <form
      data-testid="luz-crossref-dialog"
      @submit.prevent="save"
    >
      <p
        v-if="broken"
        class="luz-modal__problem"
        role="alert"
        data-testid="luz-crossref-broken"
      >
        The place of this reference no longer exists. Choose another one.
      </p>
      <AnchorPicker v-model="place" />
      <label class="luz-modal__field">
        The book shows
        <select
          v-model="mode"
          data-testid="luz-crossref-mode"
        >
          <option
            v-for="(label, value) in DISPLAY_MODES"
            :key="value"
            :value="value"
          >
            {{ label }}
          </option>
        </select>
      </label>
      <label
        v-if="target.ranges.length === 0"
        class="luz-modal__field"
      >
        Text
        <input
          v-model="text"
          type="text"
          data-testid="luz-crossref-text"
          placeholder="Same as the text of the place"
          autocomplete="off"
        >
      </label>
      <div class="luz-modal__buttons">
        <button
          v-if="old"
          type="button"
          data-testid="luz-crossref-remove"
          @click="emit('remove')"
        >
          Remove reference
        </button>
        <button
          type="button"
          @click="emit('close')"
        >
          Cancel
        </button>
        <button
          type="submit"
          data-testid="luz-crossref-save"
          :disabled="!place || broken"
        >
          Save
        </button>
      </div>
    </form>
  </ModalBox>
</template>
