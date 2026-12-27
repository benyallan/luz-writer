<script setup lang="ts">
// Batch export panel (LW-101): "Export all enabled" with a preflight check, per-profile
// progress and results, cancellation, and the diagnostics of each profile. Clicking a
// diagnostic that points at a chapter opens it in a node-editor tab, at the exact place when the
// diagnostic names an anchor. "Show in folder" reveals an output through Go.
import { onMounted } from 'vue'
import DiagnosticsList from './DiagnosticsList.vue'
import { requestAnchor } from '../../editor/revealAnchor'
import { isBlocking, runProgress, stageLabel, useBatchExportStore, type ProfileRun } from '../../stores/batchExport'
import { useLayoutStore } from '../../stores/layout'

const props = defineProps<{
  /** Unsaved profile changes: Go exports the saved profiles, so the run waits for a save. */
  dirty?: boolean
  /** The same for unsaved composition changes. */
  compositionsDirty?: boolean
}>()

const store = useBatchExportStore()
const layout = useLayoutStore()

const STATUS_LABELS: Record<string, string> = {
  queued: 'Queued',
  running: 'Running',
  completed: 'Done',
  failed: 'Failed',
  cancelled: 'Cancelled',
}

const BATCH_LABELS: Record<string, string> = {
  running: 'Exporting…',
  completed: 'All exports finished.',
  failed: 'Some exports failed.',
  cancelled: 'Export cancelled.',
}

let openSeq = 0
function openNode(nodeId: string, anchorId?: string): void {
  openSeq += 1
  const title = store.nodeTitle(nodeId) ?? 'Chapter'
  const id = `node-editor-${nodeId}-${Date.now().toString(36)}-d${openSeq}`
  if (anchorId) requestAnchor(id, anchorId)
  layout.open({ id, kind: 'node-editor', targetId: nodeId, title, pinned: false })
}

function errorCount(id: string): number {
  return (store.diagnostics[id] ?? []).filter((d) => d.severity === 'error').length
}

function runLine(r: ProfileRun): string {
  if (r.status === 'running') return r.stage ? stageLabel(r.stage) : 'Starting'
  return STATUS_LABELS[r.status] ?? r.status
}

/** The end of the TeX log of a failed run, without absolute paths (Go redacts them), or ''. */
function logTail(r: ProfileRun | undefined): string {
  const details = r?.status === 'failed' ? (r.error?.details as { logTail?: unknown } | null | undefined) : null
  return typeof details?.logTail === 'string' ? details.logTail : ''
}

function exportAll(): void {
  if (!props.dirty && !props.compositionsDirty) void store.run()
}

onMounted(() => {
  if (!store.running && store.enabledProfiles.length > 0) void store.check()
})
</script>

<template>
  <section
    class="luz-batch"
    data-testid="luz-batch-export"
    aria-label="Export"
  >
    <header class="luz-batch__header">
      <button
        type="button"
        class="luz-batch__primary"
        data-testid="luz-batch-run"
        :disabled="!store.canRun || props.dirty || props.compositionsDirty"
        @click="exportAll"
      >
        Export all enabled
      </button>
      <button
        v-if="store.running"
        type="button"
        data-testid="luz-batch-cancel"
        :disabled="store.cancelRequested"
        @click="store.cancel()"
      >
        {{ store.cancelRequested ? 'Cancelling…' : 'Cancel' }}
      </button>
      <button
        v-else
        type="button"
        data-testid="luz-batch-check"
        :disabled="store.checking || store.enabledProfiles.length === 0"
        @click="store.check()"
      >
        {{ store.checking ? 'Checking…' : 'Check again' }}
      </button>
      <span
        v-if="store.status !== 'idle'"
        class="luz-batch__status"
        :class="`is-${store.status}`"
        data-testid="luz-batch-status"
        role="status"
      >{{ BATCH_LABELS[store.status] }}</span>
    </header>

    <p
      v-if="props.dirty"
      class="luz-batch__warn"
      data-testid="luz-batch-dirty"
    >
      Save your profile changes first: the export uses the saved profiles.
    </p>
    <p
      v-if="props.compositionsDirty"
      class="luz-batch__warn"
      data-testid="luz-batch-compositions-dirty"
    >
      Save your composition changes first: the export uses the saved compositions.
    </p>
    <p
      v-if="store.enabledProfiles.length === 0"
      class="luz-batch__muted"
      data-testid="luz-batch-none"
    >
      No profile is enabled for “Export all”. Tick a profile in the Profiles section and save.
    </p>
    <p
      v-else-if="store.runnableIds.length === 0 && !store.checking"
      class="luz-batch__warn"
      data-testid="luz-batch-all-blocked"
    >
      Every enabled profile has preflight errors. Fix them, then check again.
    </p>
    <p
      v-if="store.checkError"
      class="luz-batch__error"
      data-testid="luz-batch-check-error"
    >
      Preflight check failed: {{ store.checkError.message }}
    </p>
    <p
      v-if="store.startError"
      class="luz-batch__error"
      data-testid="luz-batch-start-error"
    >
      {{ store.startError.message }}
    </p>
    <p
      v-if="store.revealError"
      class="luz-batch__error"
      role="alert"
      data-testid="luz-batch-reveal-error"
    >
      Could not show the file: {{ store.revealError.message }}
    </p>

    <ul class="luz-batch__profiles">
      <li
        v-for="p in store.enabledProfiles"
        :key="p.id"
        class="luz-batch__profile"
        data-testid="luz-batch-profile"
        :data-profile-id="p.id"
      >
        <div class="luz-batch__row">
          <strong>{{ p.name }}</strong>
          <span class="luz-batch__muted">{{ p.targetFormat.toUpperCase() }}</span>
          <template v-if="store.runOf(p.id)">
            <span
              class="luz-batch__badge"
              :class="`is-${store.runOf(p.id)!.status}`"
              data-testid="luz-batch-profile-status"
            >{{ runLine(store.runOf(p.id)!) }}</span>
          </template>
          <span
            v-if="isBlocking(store.diagnostics[p.id]) && store.runOf(p.id)?.status !== 'running'"
            class="luz-batch__badge is-failed"
            data-testid="luz-batch-profile-blocked"
          >Blocked by {{ errorCount(p.id) }} preflight error(s): it will not be exported until they are fixed</span>
        </div>
        <progress
          v-if="store.runOf(p.id)?.status === 'running'"
          max="1"
          :value="runProgress(store.runOf(p.id)!)"
          data-testid="luz-batch-progress"
        />
        <ul
          v-if="store.runOf(p.id)?.outputs.length"
          class="luz-batch__outputs"
        >
          <li
            v-for="(o, i) in store.runOf(p.id)!.outputs"
            :key="i"
            data-testid="luz-batch-output"
          >
            📄 {{ o.fileName }}<template v-if="o.pageCount > 0">
              · {{ o.pageCount }} page(s)
            </template> · {{ (o.durationMs / 1000).toFixed(1) }} s
            <button
              type="button"
              data-testid="luz-batch-reveal"
              :aria-label="`Show ${o.fileName} in folder`"
              @click="store.reveal(o)"
            >
              Show in folder
            </button>
          </li>
        </ul>
        <p
          v-if="store.runOf(p.id)?.error && store.runOf(p.id)!.status === 'failed'"
          class="luz-batch__error"
          data-testid="luz-batch-profile-error"
        >
          {{ store.runOf(p.id)!.error!.message }}
        </p>
        <details
          v-if="logTail(store.runOf(p.id))"
          data-testid="luz-batch-log"
        >
          <summary :aria-label="`Show log of ${p.name}`">
            Show log
          </summary>
          <pre
            class="luz-batch__log"
            tabindex="0"
            role="region"
            :aria-label="`End of the TeX log of ${p.name}`"
          >{{ logTail(store.runOf(p.id)) }}</pre>
        </details>
        <DiagnosticsList
          v-if="store.diagnostics[p.id]"
          :diagnostics="store.diagnostics[p.id] ?? []"
          :node-title="store.nodeTitle"
          @open="openNode"
        />
      </li>
    </ul>
  </section>
</template>

<style scoped>
.luz-batch {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 16px;
  overflow: auto;
  color: var(--luz-fg);
  font-size: 13px;
}

.luz-batch__header {
  display: flex;
  align-items: center;
  gap: 8px;
}

.luz-batch button {
  padding: 3px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-batch button:disabled {
  opacity: 0.4;
}

.luz-batch__primary:not(:disabled) {
  border-color: var(--luz-focus-ring);
  font-weight: 600;
}

.luz-batch__profiles {
  display: flex;
  flex-direction: column;
  gap: 12px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.luz-batch__profile {
  padding: 8px 10px;
  border: 1px solid var(--luz-border);
  border-radius: 6px;
}

.luz-batch__row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.luz-batch__outputs {
  margin: 6px 0 0;
  padding: 0;
  list-style: none;
}

.luz-batch__log {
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

.luz-batch progress {
  width: 100%;
}

.luz-batch__muted {
  color: var(--luz-fg-muted);
}

.luz-batch__badge {
  font-size: 12px;
}

.is-completed {
  color: #3fb950;
}

.is-failed,
.luz-batch__error {
  color: #e5534b;
}

.is-cancelled,
.luz-batch__warn {
  color: #c69026;
}
</style>
