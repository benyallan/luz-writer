<script setup lang="ts">
// The license of the app and of the works in it (LW-324). Their licenses ask for the texts in each
// copy of the app, so the build takes the files of the repository in, and no network is needed.
import { ref } from 'vue'
import license from '../../../../LICENSE?raw'
import notice from '../../../../NOTICE?raw'
import thirdParty from '../../../../THIRD_PARTY_NOTICES.md?raw'
import ModalBox from '../editor/ModalBox.vue'

const emit = defineEmits<{ close: [] }>()

const texts = [
  { id: 'notice', label: 'Copyright', text: notice },
  { id: 'license', label: 'License', text: license },
  { id: 'third-party', label: 'Third-party notices', text: thirdParty },
]
const shown = ref(texts[0]!)
</script>

<template>
  <ModalBox
    title="About Luz Writer"
    wide
    @close="emit('close')"
  >
    <div
      class="luz-about__choice"
      role="group"
      aria-label="Text"
    >
      <button
        v-for="item in texts"
        :key="item.id"
        type="button"
        :aria-pressed="item === shown"
        :data-testid="`luz-about-${item.id}`"
        @click="shown = item"
      >
        {{ item.label }}
      </button>
    </div>
    <!-- The key starts each text at its top. The tab stop lets the keyboard scroll it. -->
    <pre
      :key="shown.id"
      class="luz-about__text"
      role="region"
      :aria-label="shown.label"
      tabindex="0"
      data-testid="luz-about-text"
    >{{ shown.text }}</pre>
    <div class="luz-modal__buttons">
      <button
        type="button"
        data-autofocus
        data-testid="luz-about-close"
        @click="emit('close')"
      >
        Close
      </button>
    </div>
  </ModalBox>
</template>

<style scoped>
.luz-about__choice {
  display: flex;
  flex: none;
  flex-wrap: wrap;
  gap: 8px;
}

.luz-about__choice button[aria-pressed='true'] {
  border-color: var(--luz-focus-ring);
  font-weight: 600;
}

.luz-about__text {
  flex: 1 1 auto;
  min-height: 120px;
  margin: 12px 0;
  overflow: auto;
  padding: 8px 12px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  font-family: monospace;
  font-size: 12px;
  overflow-wrap: anywhere;
  user-select: text;
  white-space: pre-wrap;
}

.luz-about__text:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: 1px;
}
</style>
