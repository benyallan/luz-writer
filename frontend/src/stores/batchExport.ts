// Batch export store (LW-101): "Export all enabled" with per-profile progress, cancellation,
// results and preflight diagnostics.
//
// - Preflight check: RunPreFlightAllEnabled fills `diagnostics` per profile. A profile with an
//   error-severity diagnostic is blocked: it is left out of the run, and the panel says why.
// - Run: RunBatchExport(runnable ids) returns the batch (build) id and works in the
//   background. The state machine idle ⇒ running ⇒ completed | failed | cancelled is driven
//   only by export:* events (references/06 §EVENTHUB):
//     export:started    profile queued ⇒ running
//     export:progress   current stage
//     export:preflight  that profile's diagnostics (replace the checked ones)
//     export:completed  one per produced file (BuildCompletedEvent)
//     export:failed     the profile failed (a pre-start failure has no export:started)
//   Every started profile ends with export:failed or export:completed (LW-207). A profile can
//   get export:completed and then export:failed (files written, then a cleanup failure): the
//   failure wins. A split_per_node profile gets one export:completed per file.
//     export:batch-finished  the batch ended, once, after all the others (D-45)
//   The batch ends when it came and every requested profile has a terminal event. Profiles
//   that still have none after FINISH_GRACE_MS (the batch broke in Go) are then failed.
// - Events may reach the window in any order across topics, and before RunBatchExport
//   resolves: while the batch id is unknown, events of the requested profiles are accepted
//   and the first one fixes the id (never the id of an earlier batch); later, events of another
//   build are ignored.
// - Cancel ⇒ CancelActiveBatchExport. The profiles still running or queued then fail with a
//   cancelled error (details.cancelled), shown as "cancelled".
// - I-01: export:completed carries the output's project-relative path. Its file name is shown;
//   the path only goes back to Go, in RevealExport ("Show in folder").
import { acceptHMRUpdate, defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { ExportBridge, toBridgeError, useLuzEvent, type BridgeError } from '../bridge'
import { useWorkspaceStore } from './workspace'
import type { ExportProfile, NodeItem } from '../types/manifest'

export type Severity = 'error' | 'warning' | 'hint'

/** preflight.PreFlightDiagnostic (references/04 §PREFLIGHT). filePath is project-relative. */
export interface Diagnostic {
  ruleCode: string
  severity: Severity
  filePath: string
  line?: number
  column?: number
  message: string
  suggestion?: string
  /** Anchor to open in the node of filePath (D-45); absent when the place has none. */
  anchorId?: string
}

export type BatchStatus = 'idle' | 'running' | 'completed' | 'failed' | 'cancelled'
export type RunStatus = 'queued' | 'running' | 'completed' | 'failed' | 'cancelled'

export interface RunOutput {
  /** Project-relative, as RevealExport takes it. */
  path: string
  fileName: string
  pageCount: number
  durationMs: number
}

export interface ProfileRun {
  profileId: string
  name: string
  status: RunStatus
  stage: string | null
  outputs: RunOutput[]
  error: BridgeError | null
}

interface StartedPayload { buildId: string, profileId: string }
interface ProgressPayload { buildId: string, profileId: string, stage: string }
interface PreflightPayload { buildId: string, profileId: string, blocked: boolean, diagnostics: Diagnostic[] | null }
interface CompletedPayload { buildId: string, profileId: string, outputPath: string, pageCount: number, durationMs: number }
interface FailedPayload { buildId: string, profileId: string, error: unknown }
interface BatchFinishedPayload { buildId: string, cancelled: boolean }
type Topic = 'started' | 'progress' | 'preflight' | 'completed' | 'failed' | 'batch-finished'

/** After export:batch-finished, how long the store waits for profiles that still have no
 *  terminal event before it fails them: events of other topics may arrive a little later. */
export const FINISH_GRACE_MS = 1000
/** After Cancel returns (Go waited for the batch), how long the store waits for the batch's
 *  terminal events before it ends the batch as cancelled by itself (LW-217). */
export const CANCEL_GRACE_MS = 3000

/** Pipeline stages in order (internal/exporter/pipeline.go). */
export const STAGES = ['preflight', 'preamble', 'body', 'tex', 'metrics', 'copy'] as const
const STAGE_LABELS: Record<string, string> = {
  preflight: 'Checking',
  preamble: 'Preamble',
  body: 'Text',
  tex: 'Typesetting',
  metrics: 'Measuring',
  copy: 'Saving',
}
export const stageLabel = (stage: string): string => STAGE_LABELS[stage] ?? stage

/** Progress 0..1 of a run, from its last stage. */
export function runProgress(run: ProfileRun): number {
  if (run.status === 'completed') return 1
  if (run.stage === null) return 0
  const i = (STAGES as readonly string[]).indexOf(run.stage)
  return i < 0 ? 0 : (i + 1) / STAGES.length
}

const SEVERITY_ORDER: readonly Severity[] = ['error', 'warning', 'hint']
export const SEVERITIES = SEVERITY_ORDER

/** Diagnostics grouped by severity, errors first; empty groups are left out. */
export function groupBySeverity(diags: readonly Diagnostic[]): { severity: Severity, items: Diagnostic[] }[] {
  return SEVERITY_ORDER.map((severity) => ({ severity, items: diags.filter((d) => d.severity === severity) }))
    .filter((g) => g.items.length > 0)
}

/** Diagnostics that say the same about one file: one entry, however many places it has. */
export interface DiagnosticEntry {
  /** Identifies the entry within its severity. */
  key: string
  items: Diagnostic[]
}

/** One entry per rule, file, message and suggestion, in order of first appearance (LW-320).
 *  Errors are never merged: each one must be fixed before the export. */
export function groupRepeated(diags: readonly Diagnostic[]): DiagnosticEntry[] {
  const entries = new Map<string, DiagnosticEntry>()
  diags.forEach((d, i) => {
    const key = JSON.stringify([d.severity, d.ruleCode, d.filePath, d.message, d.suggestion ?? '', d.severity === 'error' ? i : 0])
    const entry = entries.get(key)
    if (entry) entry.items.push(d)
    else entries.set(key, { key, items: [d] })
  })
  return [...entries.values()]
}

const NODE_FILE = /^nodes\/([0-9A-HJKMNP-TV-Z]{26})\.ast\.json$/

/** The node a diagnostic points at: its filePath is nodes/<nodeId>.ast.json. */
export function diagnosticNodeId(d: Diagnostic): string | null {
  return NODE_FILE.exec(d.filePath)?.[1] ?? null
}

export function isBlocking(diags: readonly Diagnostic[] | undefined): boolean {
  return (diags ?? []).some((d) => d.severity === 'error')
}

/** File name of a path, whatever its separator (I-01: the directory is never shown). */
export function baseName(path: string): string {
  const parts = path.split(/[\\/]/)
  return parts[parts.length - 1] ?? ''
}

function isCancelled(e: BridgeError): boolean {
  const d = e.details as { cancelled?: unknown } | undefined
  return d?.cancelled === true
}

function findNode(nodes: readonly NodeItem[], id: string): NodeItem | null {
  for (const n of nodes) {
    if (n.id === id) return n
    const hit = findNode(n.children ?? [], id)
    if (hit) return hit
  }
  return null
}

const TERMINAL: ReadonlySet<RunStatus> = new Set(['completed', 'failed', 'cancelled'])

export const useBatchExportStore = defineStore('batchExport', () => {
  const workspace = useWorkspaceStore()

  const status = ref<BatchStatus>('idle')
  const buildId = ref<string | null>(null)
  const runs = ref<ProfileRun[]>([])
  const diagnostics = shallowRef<Record<string, Diagnostic[]>>({})
  const checking = ref(false)
  const checkError = ref<BridgeError | null>(null)
  const startError = ref<BridgeError | null>(null)
  const cancelRequested = ref(false)
  let checkSeq = 0
  /** Build ids of earlier batches: their late events never belong to the current one. */
  const pastBuildIds = new Set<string>()
  /** Events received while RunBatchExport has not returned this batch's id yet (LW-213):
   *  replayed once the id is known, so a foreign build can never claim the batch. */
  let pending: [Topic, { buildId?: string }][] = []
  /** export:batch-finished of the current batch, once it arrived. */
  let finished: BatchFinishedPayload | null = null
  const revealError = ref<BridgeError | null>(null)
  let finishTimer: ReturnType<typeof setTimeout> | null = null
  let cancelGraceTimer: ReturnType<typeof setTimeout> | null = null

  /** Forgets how the last batch ended. */
  function clearFinished(): void {
    finished = null
    revealError.value = null
    if (finishTimer !== null) {
      clearTimeout(finishTimer)
      finishTimer = null
    }
  }

  function clearCancelGrace(): void {
    if (cancelGraceTimer !== null) {
      clearTimeout(cancelGraceTimer)
      cancelGraceTimer = null
    }
  }

  /** Saved profiles with enabledInBatch (Go exports the saved manifest, not a draft). */
  const enabledProfiles = computed<ExportProfile[]>(() =>
    (workspace.manifest?.exportProfiles ?? []).filter((p) => p.enabledInBatch))

  const blockedIds = computed<Set<string>>(() =>
    new Set(enabledProfiles.value.filter((p) => isBlocking(diagnostics.value[p.id])).map((p) => p.id)))

  const runnableIds = computed<string[]>(() =>
    enabledProfiles.value.filter((p) => !blockedIds.value.has(p.id)).map((p) => p.id))

  const running = computed(() => status.value === 'running')
  const canRun = computed(() => !running.value && !checking.value && runnableIds.value.length > 0)

  function runOf(profileId: string): ProfileRun | undefined {
    return runs.value.find((r) => r.profileId === profileId)
  }

  function nodeTitle(nodeId: string): string | null {
    return findNode(workspace.manifest?.tree ?? [], nodeId)?.title ?? null
  }

  function setDiagnostics(profileId: string, diags: Diagnostic[] | null | undefined): void {
    diagnostics.value = { ...diagnostics.value, [profileId]: diags ?? [] }
  }

  /** Runs preflight for every enabled profile; a newer check wins over an older one. */
  async function check(): Promise<void> {
    const seq = ++checkSeq
    checking.value = true
    checkError.value = null
    try {
      const res = await ExportBridge.RunPreFlightAllEnabled()
      if (seq !== checkSeq) return
      const next: Record<string, Diagnostic[]> = {}
      for (const [id, diags] of Object.entries(res ?? {})) next[id] = (diags ?? []) as unknown as Diagnostic[]
      diagnostics.value = next
    } catch (e) {
      if (seq === checkSeq) checkError.value = toBridgeError(e)
    } finally {
      if (seq === checkSeq) checking.value = false
    }
  }

  /** Starts a batch with every enabled profile that preflight does not block. */
  async function run(): Promise<void> {
    if (!canRun.value) return
    const ids = runnableIds.value
    const names = new Map(enabledProfiles.value.map((p) => [p.id, p.name]))
    runs.value = ids.map((id) => ({ profileId: id, name: names.get(id) ?? id, status: 'queued', stage: null, outputs: [], error: null }))
    clearFinished()
    clearCancelGrace()
    if (buildId.value !== null) pastBuildIds.add(buildId.value)
    buildId.value = null
    pending = []
    startError.value = null
    cancelRequested.value = false
    status.value = 'running'
    const batch = runs.value
    try {
      const id = await ExportBridge.RunBatchExport(ids)
      if (runs.value !== batch || status.value !== 'running') return
      // The returned id decides which build this batch is; replay what it already sent.
      buildId.value = id
      const early = pending
      pending = []
      for (const [topic, p] of early) {
        if (p.buildId === id) handlers[topic](p as never)
      }
    } catch (e) {
      pending = []
      if (runs.value !== batch) return
      startError.value = toBridgeError(e)
      status.value = 'failed'
      for (const r of runs.value) {
        if (!TERMINAL.has(r.status)) r.status = 'failed'
      }
    }
  }

  async function cancel(): Promise<void> {
    if (!running.value) return
    cancelRequested.value = true
    const batch = runs.value
    try {
      await ExportBridge.CancelActiveBatchExport()
    } catch (e) {
      startError.value = toBridgeError(e)
      return
    }
    // Go waited for the batch, so its events are on their way. If they never come (a batch
    // that ended without terminal events), end it here: a running batch blocks switching
    // project and starting another batch (LW-217).
    if (runs.value !== batch || !running.value) return
    clearCancelGrace()
    cancelGraceTimer = setTimeout(() => {
      cancelGraceTimer = null
      if (runs.value !== batch || !running.value) return
      for (const r of runs.value) {
        if (!TERMINAL.has(r.status)) {
          r.status = 'cancelled'
          r.stage = null
        }
      }
      status.value = 'cancelled'
    }, CANCEL_GRACE_MS)
  }

  /** The run an event belongs to, or undefined when the event is for another build. */
  function accept(p: { buildId?: string, profileId?: string }): ProfileRun | undefined {
    if (!p || typeof p.profileId !== 'string' || buildId.value === null) return undefined
    if (p.buildId !== buildId.value) return undefined
    return runOf(p.profileId)
  }

  /** Routes an export event: held back while this batch's build id is not known yet. */
  function receive<T extends { buildId?: string }>(topic: Topic, p: T): void {
    if (!p) return
    if (buildId.value === null) {
      if (status.value === 'running' && !(typeof p.buildId === 'string' && pastBuildIds.has(p.buildId))) pending.push([topic, p])
      return
    }
    handlers[topic](p as never)
  }

  /** Called after every accepted event: reports the batch once it finished and every run is
   *  terminal. A late failure after the batch was reported updates it again. */
  function settle(): void {
    if (finished === null && status.value === 'running') return
    if (runs.value.some((r) => !TERMINAL.has(r.status))) return
    if (finishTimer !== null) {
      clearTimeout(finishTimer)
      finishTimer = null
    }
    if (finished?.cancelled || runs.value.some((r) => r.status === 'cancelled')) status.value = 'cancelled'
    else if (runs.value.some((r) => r.status === 'failed')) status.value = 'failed'
    else status.value = 'completed'
  }

  function batchFinished(p: BatchFinishedPayload): void {
    if (p.buildId !== buildId.value || finished !== null) return
    finished = p
    settle()
    if (status.value !== 'running') return
    finishTimer = setTimeout(() => {
      finishTimer = null
      for (const r of runs.value) {
        if (TERMINAL.has(r.status)) continue
        r.status = p.cancelled ? 'cancelled' : 'failed'
        r.stage = null
        if (!p.cancelled) r.error = { code: 'ERR_INTERNAL', message: 'the export stopped unexpectedly' }
      }
      settle()
    }, FINISH_GRACE_MS)
  }

  /** Event handlers by topic (export:<topic>); events reach them through receive(). */
  const handlers = {
    started: (p: StartedPayload) => {
      const r = accept(p)
      if (r && r.status === 'queued') r.status = 'running'
      if (r) settle()
    },
    progress: (p: ProgressPayload) => {
      const r = accept(p)
      if (!r || TERMINAL.has(r.status)) return
      r.status = 'running'
      r.stage = p.stage
      settle()
    },
    preflight: (p: PreflightPayload) => {
      if (!accept(p)) return
      setDiagnostics(p.profileId, p.diagnostics)
      settle()
    },
    completed: (p: CompletedPayload) => {
      const r = accept(p)
      if (!r) return
      r.outputs.push({ path: p.outputPath ?? '', fileName: baseName(p.outputPath ?? ''), pageCount: p.pageCount ?? 0, durationMs: p.durationMs ?? 0 })
      if (r.status !== 'failed' && r.status !== 'cancelled') {
        r.status = 'completed'
        r.stage = null
      }
      settle()
    },
    failed: (p: FailedPayload) => {
      const r = accept(p)
      if (!r) return
      const err = toBridgeError(p.error)
      r.error = err
      r.status = isCancelled(err) ? 'cancelled' : 'failed'
      r.stage = null
      settle()
    },
    'batch-finished': batchFinished,
  }

  for (const topic of Object.keys(handlers) as Topic[]) {
    useLuzEvent<{ buildId?: string }>(`export:${topic}`, (p) => receive(topic, p))
  }

  /** Shows an output in the file manager of the system. */
  async function reveal(output: RunOutput): Promise<void> {
    revealError.value = null
    try {
      await ExportBridge.RevealExport(output.path)
    } catch (e) {
      revealError.value = toBridgeError(e)
    }
  }

  /** Back to idle (keeps the diagnostics). Not while a batch runs. */
  function reset(): void {
    if (running.value) return
    clearFinished()
    clearCancelGrace()
    if (buildId.value !== null) pastBuildIds.add(buildId.value)
    status.value = 'idle'
    runs.value = []
    buildId.value = null
    startError.value = null
    cancelRequested.value = false
  }

  // Go does not stop a running batch when the project closes: wait for it or cancel it first.
  workspace.onBeforeProjectSwitch(() =>
    running.value ? 'An export is running: wait for it to finish or cancel it before switching project.' : null, 'batchExport')

  /** Forgets the diagnostics and the last batch. */
  function clear(): void {
    clearFinished()
    clearCancelGrace()
    checkSeq += 1
    checking.value = false
    checkError.value = null
    if (buildId.value !== null) pastBuildIds.add(buildId.value)
    pending = []
    status.value = 'idle'
    runs.value = []
    buildId.value = null
    startError.value = null
    cancelRequested.value = false
    diagnostics.value = {}
  }

  // Another project: the old one's diagnostics and batch results mean nothing there.
  workspace.onProjectChange(clear, 'batchExport')

  // The same project opened again (LW-288): its files may have changed, or it may be a copy in
  // another folder. What was checked is checked again; the reopen does not wait for it.
  workspace.onProjectReopened(async () => {
    const checked = checking.value || checkError.value !== null || Object.keys(diagnostics.value).length > 0
    clear()
    if (checked) void check()
  }, 'batchExport')

  return {
    status, buildId, runs, diagnostics, checking, checkError, startError, revealError, cancelRequested,
    enabledProfiles, blockedIds, runnableIds, running, canRun,
    runOf, nodeTitle, check, run, cancel, reveal, reset,
  }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useBatchExportStore, import.meta.hot))
