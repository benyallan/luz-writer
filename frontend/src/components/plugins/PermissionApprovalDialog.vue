<script setup lang="ts">
// The question before a plugin is turned on: what it may do (LW-102). It takes the place of the list in
// the plugins dialog.
import { computed, onMounted, useTemplateRef, watch } from 'vue'
import { permissionText } from './permissions'

const props = defineProps<{ name: string; publisher: string; permissions: readonly string[]; busy?: boolean }>()
const emit = defineEmits<{ approve: []; cancel: [] }>()

const items = computed(() => props.permissions.map((id) => ({ id, ...permissionText(id) })))
const cancel = useTemplateRef<HTMLButtonElement>('cancel')
onMounted(() => cancel.value?.focus())
// A second question shows while the answer to the first is still on the way, with its buttons disabled.
watch(() => props.busy, (busy) => {
  if (!busy) cancel.value?.focus()
}, { flush: 'post' })
</script>

<template>
  <section
    class="luz-approval"
    data-testid="luz-approval"
  >
    <p>
      <strong>{{ name }}</strong>, from {{ publisher }}, asks for your permission to:
    </p>
    <ul>
      <li
        v-for="p in items"
        :key="p.id"
        :class="{ 'luz-approval__sensitive': p.sensitive }"
        :data-testid="`luz-permission-${p.id}`"
      >
        <strong v-if="p.sensitive">Take care: </strong>{{ p.text }}.
      </li>
    </ul>
    <p class="luz-modal__hint">
      Allow this only if you trust the publisher. You can turn the plugin off at any time.
    </p>
    <div class="luz-modal__buttons">
      <button
        ref="cancel"
        type="button"
        data-testid="luz-approval-cancel"
        :disabled="busy"
        @click="emit('cancel')"
      >
        Cancel
      </button>
      <button
        type="button"
        data-testid="luz-approval-allow"
        :disabled="busy"
        @click="emit('approve')"
      >
        Allow and turn on
      </button>
    </div>
  </section>
</template>

<style scoped>
.luz-approval ul {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0 0 12px;
  padding: 0;
  list-style: none;
}

.luz-approval li {
  padding: 6px 10px;
  border-left: 3px solid var(--luz-border);
}

.luz-approval__sensitive {
  border-left-color: var(--luz-danger) !important;
  background: var(--luz-bg-subtle);
}

.luz-approval p {
  margin: 0 0 12px;
  overflow-wrap: anywhere;
}
</style>
