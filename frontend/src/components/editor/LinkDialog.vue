<script setup lang="ts">
// Makes, changes or removes an externalLink (LW-095). Only http, https and mailto addresses (D-17).
import { ref } from 'vue'
import { completeUrl, type LinkTarget } from '../../editor/links'
import { isAllowedLinkUrl } from '../../editor/schema'
import ModalBox from './ModalBox.vue'

const props = defineProps<{ target: LinkTarget }>()
const emit = defineEmits<{ save: [attrs: { url: string }, text: string]; remove: []; close: [] }>()

const url = ref(typeof props.target.attrs?.url === 'string' ? props.target.attrs.url : '')
const text = ref('')
const refused = ref(false)

function save(): void {
  const full = completeUrl(url.value)
  refused.value = !isAllowedLinkUrl(full)
  if (!refused.value) emit('save', { url: full }, text.value.trim() || url.value.trim())
}
</script>

<template>
  <ModalBox
    :title="target.attrs ? 'Edit link' : 'Insert link'"
    @close="emit('close')"
  >
    <form
      data-testid="luz-link-dialog"
      @submit.prevent="save"
    >
      <label class="luz-modal__field">
        Address
        <input
          v-model="url"
          type="text"
          data-autofocus
          data-testid="luz-link-url"
          placeholder="https://"
          autocomplete="off"
          spellcheck="false"
          :aria-invalid="refused || undefined"
          @input="refused = false"
        >
      </label>
      <p
        v-if="refused"
        class="luz-modal__problem"
        role="alert"
        data-testid="luz-link-problem"
      >
        Write an address that starts with https://, http:// or mailto:.
      </p>
      <label
        v-if="target.ranges.length === 0"
        class="luz-modal__field"
      >
        Text
        <input
          v-model="text"
          type="text"
          data-testid="luz-link-text"
          placeholder="Same as the address"
          autocomplete="off"
        >
      </label>
      <div class="luz-modal__buttons">
        <button
          v-if="target.attrs"
          type="button"
          data-testid="luz-link-remove"
          @click="emit('remove')"
        >
          Remove link
        </button>
        <button
          type="button"
          @click="emit('close')"
        >
          Cancel
        </button>
        <button
          type="submit"
          data-testid="luz-link-save"
        >
          Save
        </button>
      </div>
    </form>
  </ModalBox>
</template>
