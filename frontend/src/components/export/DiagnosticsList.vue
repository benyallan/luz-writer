<script setup lang="ts">
// Preflight diagnostics grouped by severity (LW-101). A diagnostic whose file is a node
// document (nodes/<id>.ast.json) is a button: it emits `open` with that node id and
// the anchor of the exact place, when it has one. Repeated warnings and hints are one closed
// entry with a count, which opens to every place (LW-320).
import { computed } from 'vue'
import { diagnosticNodeId, groupBySeverity, groupRepeated, type Diagnostic, type Severity } from '../../stores/batchExport'

const props = defineProps<{
  diagnostics: readonly Diagnostic[]
  /** Title of a node, for the location line; null when unknown. */
  nodeTitle?: (nodeId: string) => string | null
}>()

const emit = defineEmits<{ open: [nodeId: string, anchorId?: string] }>()

const LABELS: Record<Severity, string> = { error: 'Errors', warning: 'Warnings', hint: 'Hints' }
const ICONS: Record<Severity, string> = { error: '⛔', warning: '⚠', hint: 'ℹ' }

const groups = computed(() =>
  groupBySeverity(props.diagnostics).map((g) => ({ ...g, entries: groupRepeated(g.items) })))

function file(d: Diagnostic): string {
  const nodeId = diagnosticNodeId(d)
  return nodeId ? (props.nodeTitle?.(nodeId) ?? 'a chapter') : d.filePath
}

function location(d: Diagnostic): string {
  return d.line ? `${file(d)}, line ${d.line}` : file(d)
}

/** One place of a repeated diagnostic, whose file its entry already names. */
function place(d: Diagnostic, i: number): string {
  if (!d.line) return `Place ${i + 1}`
  return d.column ? `Line ${d.line}, column ${d.column}` : `Line ${d.line}`
}

function open(d: Diagnostic): void {
  const nodeId = diagnosticNodeId(d)
  if (nodeId) emit('open', nodeId, d.anchorId)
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
          v-for="{ key, items } in g.entries"
          :key="key"
        >
          <details
            v-if="items.length > 1"
            data-testid="luz-diagnostic-repeated"
          >
            <summary class="luz-diags__summary">
              <span class="luz-diags__msg">{{ items[0]!.message }}</span>
              <span class="luz-diags__meta">{{ items[0]!.ruleCode }} · {{ file(items[0]!) }} · {{ items.length }} times</span>
              <span
                v-if="items[0]!.suggestion"
                class="luz-diags__hint"
              >{{ items[0]!.suggestion }}</span>
            </summary>
            <ul class="luz-diags__places">
              <li
                v-for="(d, i) in items"
                :key="i"
              >
                <component
                  :is="diagnosticNodeId(d) ? 'button' : 'div'"
                  :type="diagnosticNodeId(d) ? 'button' : undefined"
                  class="luz-diags__item"
                  :class="{ 'is-link': diagnosticNodeId(d) }"
                  data-testid="luz-diagnostic"
                  @click="open(d)"
                >
                  {{ place(d, i) }}
                </component>
              </li>
            </ul>
          </details>
          <component
            :is="diagnosticNodeId(items[0]!) ? 'button' : 'div'"
            v-else
            :type="diagnosticNodeId(items[0]!) ? 'button' : undefined"
            class="luz-diags__item"
            :class="{ 'is-link': diagnosticNodeId(items[0]!) }"
            data-testid="luz-diagnostic"
            @click="open(items[0]!)"
          >
            <span class="luz-diags__msg">{{ items[0]!.message }}</span>
            <span class="luz-diags__meta">{{ items[0]!.ruleCode }} · {{ location(items[0]!) }}</span>
            <span
              v-if="items[0]!.suggestion"
              class="luz-diags__hint"
            >{{ items[0]!.suggestion }}</span>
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

.luz-diags__summary {
  padding: 4px 6px;
  cursor: pointer;
}

.luz-diags__summary .luz-diags__meta,
.luz-diags__summary .luz-diags__hint {
  display: block;
}

.luz-diags .luz-diags__places {
  margin-left: 16px;
  max-height: 200px;
  overflow: auto;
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
