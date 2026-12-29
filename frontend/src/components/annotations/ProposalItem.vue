<script setup lang="ts">
// A pending suggestion of a plugin (EP-06): the change, why, and what the author does with it.
import { computed } from 'vue'
import type { ast } from '../../bridge'
import { diffOf } from './diff'

const props = defineProps<{
  proposal: ast.Annotation
  /** A decision is on its way to Go. */
  busy: boolean
  /** Why the last decision about it was refused. */
  problem: string | undefined
}>()
const emit = defineEmits<{ resolve: [accept: boolean] }>()

/** Not the second click of a double click: the next suggestion has come under the mouse by then. */
function decide(e: MouseEvent, accept: boolean): void {
  if (e.detail < 2) emit('resolve', accept)
}

const diff = computed(() => diffOf(props.proposal.originalText ?? '', props.proposal.proposedText ?? ''))
</script>

<template>
  <div data-testid="luz-proposal">
    <p
      class="luz-proposal__diff"
      data-testid="luz-proposal-diff"
    >
      {{ diff.before }}<del v-if="diff.removed">{{ diff.removed }}</del><ins v-if="diff.added">{{ diff.added }}</ins>{{ diff.after }}
    </p>
    <p
      v-if="proposal.rationale"
      class="luz-proposal__why"
      data-testid="luz-proposal-rationale"
    >
      {{ proposal.rationale }}
    </p>
    <p
      v-if="problem"
      class="luz-proposal__problem"
      role="alert"
      data-testid="luz-proposal-problem"
    >
      {{ problem }}
    </p>
    <div class="luz-proposal__actions">
      <button
        type="button"
        data-testid="luz-proposal-accept"
        :disabled="busy"
        @click="decide($event, true)"
      >
        Accept
      </button>
      <button
        type="button"
        data-testid="luz-proposal-reject"
        :disabled="busy"
        @click="decide($event, false)"
      >
        Reject
      </button>
    </div>
  </div>
</template>

<style scoped>
.luz-proposal__diff {
  margin: 4px 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.luz-proposal__diff del {
  background: color-mix(in srgb, var(--luz-danger) 20%, transparent);
}

.luz-proposal__diff ins {
  background: color-mix(in srgb, var(--luz-accent) 25%, transparent);
}

.luz-proposal__why {
  margin: 4px 0;
  color: var(--luz-fg-muted);
  overflow-wrap: anywhere;
}

.luz-proposal__problem {
  margin: 4px 0;
  color: var(--luz-danger);
}

.luz-proposal__actions {
  display: flex;
  gap: 6px;
  margin-top: 6px;
}

.luz-proposal__actions button {
  padding: 2px 10px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  cursor: pointer;
}

.luz-proposal__actions button:disabled {
  opacity: 0.5;
  cursor: default;
}
</style>
