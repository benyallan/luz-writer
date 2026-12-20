<script setup lang="ts">
// Preflight diagnostics grouped by severity (LW-101). A diagnostic whose file is a node
// document (nodes/<id>.ast.json) is a button: it emits `open` with that node id and
// the anchor of the exact place, when it has one.
import { computed } from 'vue'
import { diagnosticNodeId, groupBySeverity, type Diagnostic, type Severity } from '../../stores/batchExport'

const props = defineProps<{
  diagnostics: readonly Diagnostic[]
  /** Title of a node, for the location line; null when unknown. */
  nodeTitle?: (nodeId: string) => string | null
}>()

const emit = defineEmits<{ open: [nodeId: string, anchorId?: string] }>()

const LABELS: Record<Severity, string> = { error: 'Errors', warning: 'Warnings', hint: 'Hints' }
const ICONS: Record<Severity, string> = { error: '⛔', warning: '⚠', hint: 'ℹ' }

const groups = computed(() => groupBySeverity(props.diagnostics))

function location(d: Diagnostic): string {
  const nodeId = diagnosticNodeId(d)
  const where = nodeId ? (props.nodeTitle?.(nodeId) ?? 'a chapter') : d.filePath
  return d.line ? `${where}, line ${d.line}` : where
}
</script>

<template>
  <div
    class="luz-diags"
    data-testid="luz-diagnostics"
  >
    <p
      v-if="groups.length === 0"
      class="luz-diags__none"
      data-testid="luz-diagnostics-none"
    >
      No problems found.
    </p>
    <section
      v-for="g in groups"
      :key="g.severity"
      :class="`luz-diags__group is-${g.severity}`"
      :data-testid="`luz-diagnostics-${g.severity}`"
    >
      <h4>{{ ICONS[g.severity] }} {{ LABELS[g.severity] }} ({{ g.items.length }})</h4>
      <ul>
        <li
          v-for="(d, i) in g.items"
          :key="i"
        >
          <component
            :is="diagnosticNodeId(d) ? 'button' : 'div'"
            :type="diagnosticNodeId(d) ? 'button' : undefined"
            class="luz-diags__item"
            :class="{ 'is-link': diagnosticNodeId(d) }"
            data-testid="luz-diagnostic"
            @click="diagnosticNodeId(d) && emit('open', diagnosticNodeId(d)!, d.anchorId)"
          >
            <span class="luz-diags__msg">{{ d.message }}</span>
            <span class="luz-diags__meta">{{ d.ruleCode }} · {{ location(d) }}</span>
            <span
              v-if="d.suggestion"
              class="luz-diags__hint"
            >{{ d.suggestion }}</span>
          </component>
        </li>
      </ul>
    </section>
  </div>
</template>

<style scoped>
.luz-diags h4 {
  margin: 8px 0 4px;
  font-size: 12px;
}

.luz-diags ul {
  margin: 0;
  padding: 0;
  list-style: none;
}

.luz-diags__item {
  display: flex;
  flex-direction: column;
  gap: 2px;
  width: 100%;
  padding: 4px 6px;
  border: 0;
  border-radius: 4px;
  background: none;
  color: var(--luz-fg);
  font: inherit;
  text-align: left;
}

.luz-diags__item.is-link {
  cursor: pointer;
}

.luz-diags__item.is-link:hover {
  background: var(--luz-bg-activity);
}

.luz-diags__meta,
.luz-diags__hint,
.luz-diags__none {
  color: var(--luz-fg-muted);
  font-size: 12px;
}

.is-error h4 {
  color: #e5534b;
}

.is-warning h4 {
  color: #c69026;
}
</style>
