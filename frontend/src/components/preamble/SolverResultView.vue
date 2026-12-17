<script setup lang="ts">
// Read-only view of a SolvePreamble result: issues (conflicts, errors, warnings), the packages
// the preamble will load in the solver's order (with auto-activation badges) and the generated
// preamble.generated.tex.
import { computed } from 'vue'
import type { BridgeError, solver } from '../../bridge'

const props = defineProps<{
  result: solver.SolveResult | null
  optionById: ReadonlyMap<string, solver.PreambleOption>
  solving: boolean
  error: BridgeError | null
}>()

const label = (id: string) => props.optionById.get(id)?.label ?? id

const active = computed(() => {
  const res = props.result
  if (!res) return []
  const states = new Map(res.options.map((s) => [s.id, s]))
  return res.orderedIds
    .map((id) => states.get(id))
    .filter((s): s is solver.OptionState => !!s && s.active)
    .map((s) => ({ id: s.id, label: label(s.id), autoBy: s.autoActivatedBy ? label(s.autoActivatedBy) : null }))
})

const issues = computed(() => {
  const rank: Record<string, number> = { conflict: 0, error: 1, warning: 2 }
  return [...(props.result?.issues ?? [])].sort((a, b) => (rank[a.severity] ?? 3) - (rank[b.severity] ?? 3))
})

function issueText(i: solver.ValidationIssue): string {
  if (i.severity === 'conflict' && i.optionA && i.optionB) return `${label(i.optionA)} conflicts with ${label(i.optionB)}. ${i.message}`
  return i.message
}
</script>

<template>
  <section
    class="luz-solver"
    data-testid="luz-solver-result"
    aria-label="Preamble result"
    :aria-busy="solving"
  >
    <h3>
      Result
      <span
        v-if="solving"
        class="luz-solver__muted"
        data-testid="luz-solver-solving"
      >updating…</span>
    </h3>

    <p
      v-if="error"
      class="luz-solver__issue luz-solver__issue--error"
      role="alert"
      data-testid="luz-solver-error"
    >
      <code>{{ error.code }}</code> {{ error.message }}
    </p>

    <ul
      v-if="issues.length > 0"
      class="luz-solver__issues"
    >
      <li
        v-for="(i, n) in issues"
        :key="n"
        class="luz-solver__issue"
        :class="`luz-solver__issue--${i.severity}`"
        data-testid="luz-solver-issue"
        :data-severity="i.severity"
      >
        <strong>{{ i.severity }}</strong> {{ issueText(i) }}
      </li>
    </ul>
    <p
      v-else-if="result && !error"
      class="luz-solver__muted"
      data-testid="luz-solver-ok"
    >
      No conflicts.
    </p>

    <template v-if="result">
      <h4>Loaded, in order</h4>
      <ol class="luz-solver__packages">
        <li
          v-for="a in active"
          :key="a.id"
          data-testid="luz-solver-package"
        >
          {{ a.label }}
          <span
            v-if="a.autoBy"
            class="luz-solver__badge"
            data-testid="luz-solver-auto"
          >needed by {{ a.autoBy }}</span>
        </li>
      </ol>
      <details>
        <summary>Generated preamble</summary>
        <pre
          class="luz-solver__tex"
          data-testid="luz-solver-tex"
        >{{ result.preambleTex }}</pre>
      </details>
    </template>
  </section>
</template>

<style scoped>
.luz-solver {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 13px;
}

.luz-solver h3,
.luz-solver h4 {
  margin: 0;
  font-size: 13px;
}

.luz-solver__muted {
  color: var(--luz-fg-muted);
  font-weight: normal;
}

.luz-solver__issues,
.luz-solver__packages {
  margin: 0;
  padding-left: 20px;
}

.luz-solver__issue {
  margin: 0;
}

.luz-solver__issue strong {
  text-transform: capitalize;
}

.luz-solver__issue--conflict,
.luz-solver__issue--error {
  color: #e5534b;
}

.luz-solver__issue--warning {
  color: var(--luz-accent);
}

.luz-solver__badge {
  margin-left: 6px;
  padding: 0 6px;
  border-radius: 8px;
  background: var(--luz-bg-activity);
  color: var(--luz-fg-muted);
  font-size: 11px;
}

.luz-solver__tex {
  max-height: 240px;
  margin: 4px 0 0;
  padding: 8px;
  overflow: auto;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg-subtle);
  font-size: 12px;
  white-space: pre;
}
</style>
