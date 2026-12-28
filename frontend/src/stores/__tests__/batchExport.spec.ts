import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { setTransport, type Transport } from '../../bridge'
import type { ProjectManifest } from '../../types/manifest'
import {
  baseName,
  diagnosticNodeId,
  groupBySeverity,
  runProgress,
  CANCEL_GRACE_MS,
  FINISH_GRACE_MS,
  useBatchExportStore,
  type Diagnostic,
  type ProfileRun,
} from '../batchExport'
import { useWorkspaceStore } from '../workspace'
import { useLayoutStore } from '../layout'
import { takeAnchor } from '../../editor/revealAnchor'
import BatchExportPanel from '../../components/export/BatchExportPanel.vue'
import DiagnosticsList from '../../components/export/DiagnosticsList.vue'

const NODE = '01JN0DE0000000000000000000'
const A = '01JPROFA000000000000000000'
const B = '01JPROFB000000000000000000'
const C = '01JPROFC000000000000000000'
const BUILD = '01JBUILD000000000000000000'

function prof(id: string, name: string, enabledInBatch = true) {
  return { id, name, slug: name.toLowerCase(), enabledInBatch, compositionId: 'c', targetFormat: 'pdf', outputPattern: 'exports/x.pdf', engineId: 'lualatex', preambleSource: 'solver', pageGeometry: {} }
}

function manifest(): ProjectManifest {
  return {
    schemaVersion: '1.0.0', projectId: 'p', title: 'Book', authors: [],
    tree: [{ id: '01JPART0000000000000000000', title: 'Part', slug: 'part', hasContent: false, excludeFromDefaultBuild: false,
      children: [{ id: NODE, title: 'Chapter One', slug: 'one', hasContent: true, excludeFromDefaultBuild: false, children: [] }] }],
    compositions: [],
    exportProfiles: [prof(A, 'Print'), prof(B, 'Ebook'), prof(C, 'Off', false)],
  } as unknown as ProjectManifest
}

const ERR = (filePath = `nodes/${NODE}.ast.json`): Diagnostic => ({ ruleCode: 'PF-AST-004', severity: 'error', filePath, message: 'missing image', suggestion: 'add it' })
const WARN: Diagnostic = { ruleCode: 'PF-RUN-000', severity: 'warning', filePath: 'project.luz.json', message: 'empty unit' }

class FakeTransport implements Transport {
  calls: [string, unknown[]][] = []
  handlers = new Map<string, ((p: unknown) => void)[]>()
  preflight: Record<string, Diagnostic[]> = {}
  runResult: Promise<string> | null = null
  revealError: unknown = null
  opened: ProjectManifest | null = null
  seq = 0
  call<T>(method: string, args: unknown[]): Promise<T> {
    this.calls.push([method, args])
    if (method === 'ExportBridge.RunPreFlightAllEnabled') return Promise.resolve(this.preflight as T)
    if (method === 'ExportBridge.RunBatchExport') return (this.runResult ?? Promise.resolve(BUILD)) as Promise<T>
    if (method === 'ProjectBridge.OpenProjectInteractive') return Promise.resolve(this.opened as T)
    if (method === 'ExportBridge.RevealExport' && this.revealError) return Promise.reject(this.revealError)
    return Promise.resolve(undefined as T)
  }
  on(topic: string, cb: (p: unknown) => void): () => void {
    this.handlers.set(topic, [...(this.handlers.get(topic) ?? []), cb])
    return () => this.handlers.set(topic, (this.handlers.get(topic) ?? []).filter((h) => h !== cb))
  }
  emit(topic: string, payload: object): void {
    this.seq += 1
    for (const h of this.handlers.get(topic) ?? []) h({ topic, seq: this.seq, payload })
  }
  method(name: string): unknown[][] {
    return this.calls.filter(([m]) => m === `ExportBridge.${name}`).map(([, a]) => a)
  }
}

let t: FakeTransport
const mounted: VueWrapper[] = []

beforeEach(() => {
  t = new FakeTransport()
  setTransport(t)
  setActivePinia(createPinia())
  useWorkspaceStore().manifest = manifest()
})

afterEach(() => {
  for (const w of mounted.splice(0)) w.unmount()
  setTransport(null)
})

const finish = (cancelled = false, buildId = BUILD) => t.emit('export:batch-finished', { buildId, cancelled })
const run = (id: string) => useBatchExportStore().runOf(id)!

describe('helpers', () => {
  it('diagnosticNodeId reads nodes/<ulid>.ast.json only', () => {
    expect(diagnosticNodeId(ERR())).toBe(NODE)
    expect(diagnosticNodeId(WARN)).toBeNull()
    expect(diagnosticNodeId(ERR('nodes/../x.ast.json'))).toBeNull()
  })
  it('groupBySeverity orders errors, warnings, hints and drops empty groups', () => {
    const hint: Diagnostic = { ...WARN, severity: 'hint' }
    expect(groupBySeverity([hint, WARN, ERR()]).map((g) => [g.severity, g.items.length])).toEqual([['error', 1], ['warning', 1], ['hint', 1]])
    expect(groupBySeverity([WARN]).map((g) => g.severity)).toEqual(['warning'])
  })
  it('baseName keeps only the file name (I-01)', () => {
    expect(baseName('/home/x/book/exports/a.pdf')).toBe('a.pdf')
    expect(baseName('C:\\Users\\x\\a.pdf')).toBe('a.pdf')
  })
  it('runProgress follows the stage', () => {
    const r: ProfileRun = { profileId: A, name: 'A', status: 'running', stage: 'tex', outputs: [], error: null }
    expect(runProgress(r)).toBeCloseTo(4 / 6)
    expect(runProgress({ ...r, stage: null })).toBe(0)
    expect(runProgress({ ...r, status: 'completed' })).toBe(1)
  })
})

describe('preflight check', () => {
  it('blocks profiles with error diagnostics and runs only the others', async () => {
    t.preflight = { [A]: [ERR()], [B]: [WARN] }
    const s = useBatchExportStore()
    await s.check()
    expect([...s.blockedIds]).toEqual([A])
    expect(s.runnableIds).toEqual([B])
    await s.run()
    expect(t.method('RunBatchExport')).toEqual([[[B]]])
    expect(s.runs.map((r) => r.profileId)).toEqual([B])
  })
  it('cannot run when every enabled profile is blocked', async () => {
    t.preflight = { [A]: [ERR()], [B]: [ERR()] }
    const s = useBatchExportStore()
    await s.check()
    expect(s.canRun).toBe(false)
    await s.run()
    expect(t.method('RunBatchExport')).toEqual([])
  })
})

describe('state machine driven by export:* events', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => vi.useRealTimers())

  it('idle ⇒ running ⇒ completed, with per-profile progress', async () => {
    const s = useBatchExportStore()
    expect(s.status).toBe('idle')
    await s.run()
    expect(t.method('RunBatchExport')).toEqual([[[A, B]]])
    expect(s.status).toBe('running')
    expect(s.buildId).toBe(BUILD)
    expect(run(A).status).toBe('queued')

    t.emit('export:started', { buildId: BUILD, profileId: A })
    expect(run(A).status).toBe('running')
    t.emit('export:progress', { buildId: BUILD, profileId: A, stage: 'tex' })
    expect(run(A).stage).toBe('tex')
    t.emit('export:preflight', { buildId: BUILD, profileId: A, blocked: false, diagnostics: [WARN] })
    expect(s.diagnostics[A]).toEqual([WARN])
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: 'exports/a.pdf', pageCount: 3, durationMs: 1200 })
    expect(run(A).status).toBe('completed')
    expect(run(A).outputs).toEqual([{ path: 'exports/a.pdf', fileName: 'a.pdf', pageCount: 3, durationMs: 1200 }])
    expect(s.status).toBe('running')

    t.emit('export:started', { buildId: BUILD, profileId: B })
    t.emit('export:completed', { buildId: BUILD, profileId: B, outputPath: '/abs/b.pdf', pageCount: 1, durationMs: 5 })
    expect(s.status).toBe('running')
    finish()
    expect(s.status).toBe('completed')
  })

  it('ends failed when a profile fails; a failure after completed wins', async () => {
    const s = useBatchExportStore()
    await s.run()
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: '/abs/a.pdf', pageCount: 1, durationMs: 1 })
    t.emit('export:failed', { buildId: BUILD, profileId: B, error: { code: 'ERR_VALIDATION_FAILED', message: 'nothing to export' } })
    expect(run(B).status).toBe('failed')
    expect(run(B).error?.message).toBe('nothing to export')
    finish()
    expect(s.status).toBe('failed')

    t.emit('export:failed', { buildId: BUILD, profileId: A, error: { code: 'ERR_INTERNAL', message: 'cleanup' } })
    expect(run(A).status).toBe('failed')
    expect(run(A).outputs).toHaveLength(1)
  })

  it('accepts events that arrive before RunBatchExport resolves, and ignores other builds', async () => {
    let resolve!: (id: string) => void
    t.runResult = new Promise((r) => { resolve = r })
    const s = useBatchExportStore()
    const p = s.run()
    t.emit('export:failed', { buildId: BUILD, profileId: A, error: { code: 'ERR_INTERNAL', message: 'x' } })
    // Held until RunBatchExport says which build this is, then applied.
    expect(s.buildId).toBeNull()
    expect(run(A).status).toBe('queued')
    resolve(BUILD)
    await p
    expect(s.buildId).toBe(BUILD)
    expect(run(A).status).toBe('failed')
    t.emit('export:completed', { buildId: 'OTHER', profileId: B, outputPath: '/b.pdf', pageCount: 1, durationMs: 1 })
    expect(run(B).status).toBe('queued')
    expect(s.status).toBe('running')
  })

  it('an unknown build sending events first never claims the batch (LW-213)', async () => {
    let resolve!: (id: string) => void
    t.runResult = new Promise((r) => { resolve = r })
    const s = useBatchExportStore()
    const p = s.run()
    // e.g. a batch started before a webview reload: this store never saw its id.
    t.emit('export:failed', { buildId: '01JF0RE1GN0000000000000000', profileId: A, error: { code: 'ERR_INTERNAL', message: 'foreign' } })
    t.emit('export:started', { buildId: BUILD, profileId: A })
    resolve(BUILD)
    await p
    expect(s.buildId).toBe(BUILD)
    expect(run(A).status).toBe('running')
    expect(run(A).error).toBeNull()
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: '/a.pdf', pageCount: 1, durationMs: 1 })
    t.emit('export:completed', { buildId: BUILD, profileId: B, outputPath: '/b.pdf', pageCount: 1, durationMs: 1 })
    finish()
    expect(s.status).toBe('completed')
  })

  it('after Cancel, a batch that sends no terminal events ends cancelled and frees the project switch (LW-217)', async () => {
    const s = useBatchExportStore()
    await s.run()
    t.emit('export:started', { buildId: BUILD, profileId: A })
    const closes = () => t.calls.filter(([m]) => m === 'ProjectBridge.CloseProject').length
    await useWorkspaceStore().closeProject()
    expect(closes()).toBe(0)
    await s.cancel()
    // A stray non-terminal event does not disarm the way out.
    t.emit('export:progress', { buildId: BUILD, profileId: A, stage: 'tex' })
    vi.advanceTimersByTime(CANCEL_GRACE_MS - 1)
    expect(s.status).toBe('running')
    vi.advanceTimersByTime(1)
    expect(s.status).toBe('cancelled')
    expect(run(A).status).toBe('cancelled')
    expect(run(B).status).toBe('cancelled')
    await useWorkspaceStore().closeProject()
    expect(closes()).toBe(1)
  })

  it('a batch that ends normally after Cancel is not overwritten by the grace timer (LW-217)', async () => {
    const s = useBatchExportStore()
    await s.run()
    await s.cancel()
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: '/abs/a.pdf', pageCount: 1, durationMs: 1 })
    t.emit('export:completed', { buildId: BUILD, profileId: B, outputPath: '/abs/b.pdf', pageCount: 1, durationMs: 1 })
    // Cancelled while its last files were being written: every profile is done.
    finish(true)
    expect(s.status).toBe('cancelled')
    vi.advanceTimersByTime(CANCEL_GRACE_MS)
    expect(run(A).status).toBe('completed')
    expect(run(B).status).toBe('completed')
  })

  it('Cancel calls CancelActiveBatchExport and ends cancelled', async () => {
    const s = useBatchExportStore()
    await s.run()
    await s.cancel()
    expect(t.method('CancelActiveBatchExport')).toEqual([[]])
    const cancelled = { code: 'ERR_INTERNAL', message: 'the export was cancelled', details: { cancelled: true } }
    t.emit('export:failed', { buildId: BUILD, profileId: A, error: cancelled })
    t.emit('export:failed', { buildId: BUILD, profileId: B, error: cancelled })
    expect(run(A).status).toBe('cancelled')
    finish(true)
    expect(s.status).toBe('cancelled')
  })

  it('a split profile with several files is reported only when the batch finished (D-45)', async () => {
    const s = useBatchExportStore()
    await s.run()
    t.emit('export:failed', { buildId: BUILD, profileId: B, error: { code: 'ERR_INTERNAL', message: 'x' } })
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: 'a-ch1.pdf', pageCount: 1, durationMs: 1 })
    vi.advanceTimersByTime(60_000)
    expect(s.status).toBe('running')
    finish(false, 'OTHER')
    expect(s.status).toBe('running')
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: 'a-ch2.pdf', pageCount: 2, durationMs: 1 })
    finish()
    expect(s.status).toBe('failed')
    expect(run(A).outputs.map((o) => o.fileName)).toEqual(['a-ch1.pdf', 'a-ch2.pdf'])
  })

  it('a batch-finished that overtakes the last events waits for them', async () => {
    const s = useBatchExportStore()
    await s.run()
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: 'a.pdf', pageCount: 1, durationMs: 1 })
    finish()
    expect(s.status).toBe('running')
    t.emit('export:completed', { buildId: BUILD, profileId: B, outputPath: 'b.pdf', pageCount: 1, durationMs: 1 })
    expect(s.status).toBe('completed')
    vi.advanceTimersByTime(FINISH_GRACE_MS)
    expect(s.status).toBe('completed')
  })

  it('a batch that broke in Go fails the profiles with no result', async () => {
    const s = useBatchExportStore()
    await s.run()
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: 'a.pdf', pageCount: 1, durationMs: 1 })
    finish()
    vi.advanceTimersByTime(FINISH_GRACE_MS)
    expect(s.status).toBe('failed')
    expect(run(A).status).toBe('completed')
    expect(run(B).error?.message).toContain('stopped unexpectedly')
  })

  it('a batch-finished that arrives before RunBatchExport resolves is kept', async () => {
    let resolve!: (id: string) => void
    t.runResult = new Promise((r) => { resolve = r })
    const s = useBatchExportStore()
    const p = s.run()
    for (const id of [A, B]) t.emit('export:failed', { buildId: BUILD, profileId: id, error: { code: 'ERR_INTERNAL', message: 'x' } })
    finish()
    expect(s.status).toBe('running')
    resolve(BUILD)
    await p
    expect(s.status).toBe('failed')
  })

  it('a late event of the previous batch never claims the next one', async () => {
    const s = useBatchExportStore()
    await s.run()
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: '/a.pdf', pageCount: 1, durationMs: 1 })
    t.emit('export:completed', { buildId: BUILD, profileId: B, outputPath: '/b.pdf', pageCount: 1, durationMs: 1 })
    finish()
    expect(s.status).toBe('completed')

    let resolve!: (id: string) => void
    t.runResult = new Promise((r) => { resolve = r })
    const next = s.run()
    t.emit('export:failed', { buildId: BUILD, profileId: A, error: { code: 'ERR_INTERNAL', message: 'late' } })
    expect(s.buildId).toBeNull()
    expect(run(A).status).toBe('queued')
    resolve('01JBUILD200000000000000000')
    await next
    expect(s.buildId).toBe('01JBUILD200000000000000000')
    t.emit('export:completed', { buildId: '01JBUILD200000000000000000', profileId: A, outputPath: '/a.pdf', pageCount: 1, durationMs: 1 })
    expect(run(A).status).toBe('completed')
  })

  it('a RunBatchExport rejection fails the batch', async () => {
    t.runResult = Promise.reject({ code: 'ERR_PROJECT_NOT_OPEN', message: 'no project is open' })
    const s = useBatchExportStore()
    await s.run()
    expect(s.status).toBe('failed')
    expect(s.startError?.code).toBe('ERR_PROJECT_NOT_OPEN')
  })
})

describe('project switch (LW-213)', () => {
  it('a running batch refuses the switch; after a switch the store is back to idle', async () => {
    const s = useBatchExportStore()
    const ws = useWorkspaceStore()
    await s.check()
    await s.run()
    await ws.closeProject()
    expect(t.calls.map(([m]) => m)).not.toContain('ProjectBridge.CloseProject')
    expect(ws.lastError?.message).toContain('An export is running')

    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: '/a.pdf', pageCount: 1, durationMs: 1 })
    t.emit('export:completed', { buildId: BUILD, profileId: B, outputPath: '/b.pdf', pageCount: 1, durationMs: 1 })
    finish()
    expect(s.status).toBe('completed')
    await ws.closeProject()
    expect(t.calls.map(([m]) => m)).toContain('ProjectBridge.CloseProject')
    expect(s.status).toBe('idle')
    expect(s.runs).toEqual([])
    expect(s.diagnostics).toEqual({})
  })

  it('the same project opened again drops the old results and checks again what was checked (LW-288)', async () => {
    const s = useBatchExportStore()
    const ws = useWorkspaceStore()
    t.opened = manifest()
    await ws.openProject()
    expect(t.method('RunPreFlightAllEnabled')).toHaveLength(0) // nothing was checked

    t.preflight = { [A]: [ERR()] }
    await s.check()
    await s.run()
    t.emit('export:completed', { buildId: BUILD, profileId: B, outputPath: 'exports/b.pdf', pageCount: 1, durationMs: 1 })
    finish()
    expect(s.status).toBe('completed')

    t.preflight = { [A]: [] }
    const opening = ws.openProject()
    await vi.waitFor(() => expect(s.status).toBe('idle'))
    await opening
    await flushPromises()
    expect(s.runs).toEqual([])
    expect(s.diagnostics).toEqual({ [A]: [] })
    expect(t.method('RunPreFlightAllEnabled')).toHaveLength(2)
  })
})

describe('BatchExportPanel and DiagnosticsList', () => {
  async function mountPanel(dirty = false): Promise<VueWrapper> {
    const w = mount(BatchExportPanel, { props: { dirty } })
    mounted.push(w)
    await flushPromises()
    return w
  }

  it('checks on mount, shows the blocked profile and opens the node of a diagnostic', async () => {
    t.preflight = { [A]: [ERR(), WARN] }
    const layout = useLayoutStore()
    const open = vi.spyOn(layout, 'open')
    const w = await mountPanel()
    expect(t.method('RunPreFlightAllEnabled')).toHaveLength(1)
    expect(w.find('[data-testid="luz-batch-profile-blocked"]').text()).toContain('1 preflight error')
    expect(w.find('[data-testid="luz-diagnostics-error"]').text()).toContain('Chapter One')

    const links = w.findAll('button[data-testid="luz-diagnostic"]')
    expect(links).toHaveLength(1)
    await links[0]!.trigger('click')
    expect(open).toHaveBeenCalledWith(expect.objectContaining({ kind: 'node-editor', targetId: NODE, title: 'Chapter One' }))

    await w.find('[data-testid="luz-batch-run"]').trigger('click')
    await flushPromises()
    expect(t.method('RunBatchExport')).toEqual([[[B]]])
  })

  it('shows the end of the TeX log of a failed run in a closed section, only when there is one', async () => {
    const w = await mountPanel()
    await w.find('[data-testid="luz-batch-run"]').trigger('click')
    await flushPromises()
    const log = '! Undefined control sequence.\nl.4 \\foo'
    t.emit('export:failed', { buildId: BUILD, profileId: A, error: { code: 'ERR_INTERNAL', message: 'the TeX run failed', details: { pass: 1, logTail: log } } })
    t.emit('export:failed', { buildId: BUILD, profileId: B, error: { code: 'ERR_INTERNAL', message: 'x', details: { pass: 1 } } })
    await flushPromises()

    const sections = w.findAll('[data-testid="luz-batch-log"]')
    expect(sections).toHaveLength(1)
    const details = sections[0]!
    expect(details.element.tagName).toBe('DETAILS')
    expect(details.attributes('open')).toBeUndefined()
    expect(details.find('summary').text()).toBe('Show log')
    expect(details.find('summary').attributes('aria-label')).toMatch(/^Show log of \S/)
    expect(details.find('pre').element.textContent).toBe(log)
    expect(details.find('pre').attributes('tabindex')).toBe('0')
  })

  it('shows progress, the output file name only, and a Cancel button while running', async () => {
    const w = await mountPanel()
    await w.find('[data-testid="luz-batch-run"]').trigger('click')
    await flushPromises()
    t.emit('export:progress', { buildId: BUILD, profileId: A, stage: 'body' })
    await flushPromises()
    expect(w.find('[data-testid="luz-batch-progress"]').exists()).toBe(true)
    await w.find('[data-testid="luz-batch-cancel"]').trigger('click')
    await flushPromises()
    expect(t.method('CancelActiveBatchExport')).toHaveLength(1)

    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: '/home/someone/book/exports/livro.pdf', pageCount: 2, durationMs: 900 })
    await flushPromises()
    const out = w.find('[data-testid="luz-batch-output"]').text()
    expect(out).toContain('livro.pdf')
    expect(out).not.toContain('/home')
  })

  it('shows Blocked after a new check even when the profile has an earlier result', async () => {
    const w = await mountPanel()
    await w.find('[data-testid="luz-batch-run"]').trigger('click')
    await flushPromises()
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: '/a.pdf', pageCount: 1, durationMs: 1 })
    t.emit('export:completed', { buildId: BUILD, profileId: B, outputPath: '/b.pdf', pageCount: 1, durationMs: 1 })
    t.preflight = { [A]: [ERR()] }
    finish()
    await flushPromises()
    await w.find('[data-testid="luz-batch-check"]').trigger('click')
    await flushPromises()
    const rowA = w.find(`[data-profile-id="${A}"]`)
    expect(rowA.find('[data-testid="luz-batch-profile-status"]').text()).toBe('Done')
    expect(rowA.find('[data-testid="luz-batch-profile-blocked"]').exists()).toBe(true)
  })

  it('lists every output, even two with the same file name', async () => {
    const w = await mountPanel()
    await w.find('[data-testid="luz-batch-run"]').trigger('click')
    await flushPromises()
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: '/x/book.pdf', pageCount: 1, durationMs: 1 })
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: '/y/book.pdf', pageCount: 2, durationMs: 1 })
    await flushPromises()
    expect(w.findAll('[data-testid="luz-batch-output"]')).toHaveLength(2)
  })

  it('Show in folder sends the relative path to Go and reports a failure', async () => {
    const w = await mountPanel()
    await w.find('[data-testid="luz-batch-run"]').trigger('click')
    await flushPromises()
    t.emit('export:completed', { buildId: BUILD, profileId: A, outputPath: 'exports/livro.pdf', pageCount: 1, durationMs: 1 })
    await flushPromises()
    const button = w.find('[data-testid="luz-batch-reveal"]')
    await button.trigger('click')
    await flushPromises()
    expect(t.method('RevealExport')).toEqual([['exports/livro.pdf']])
    expect(w.find('[data-testid="luz-batch-reveal-error"]').exists()).toBe(false)

    t.revealError = { code: 'ERR_VALIDATION_FAILED', message: 'the exported file no longer exists' }
    await button.trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="luz-batch-reveal-error"]').text()).toContain('no longer exists')
  })

  it('opens a diagnostic at its anchor, and asks for none when it has none', async () => {
    t.preflight = { [A]: [{ ...ERR(), anchorId: 'fig-1' }, ERR()] }
    const open = vi.spyOn(useLayoutStore(), 'open')
    const w = await mountPanel()
    const links = w.findAll('button[data-testid="luz-diagnostic"]')
    for (const l of links) await l.trigger('click')
    expect(open.mock.calls.map(([tab]) => takeAnchor(tab.id))).toEqual(['fig-1', undefined])
  })

  it('does not run with unsaved profile changes', async () => {
    const w = await mountPanel(true)
    expect(w.find('[data-testid="luz-batch-dirty"]').exists()).toBe(true)
    expect(w.find('[data-testid="luz-batch-run"]').attributes('disabled')).toBeDefined()
  })

  it('DiagnosticsList groups by severity and says when there is nothing', () => {
    const w = mount(DiagnosticsList, { props: { diagnostics: [WARN, ERR()] } })
    expect(w.findAll('section h4').map((h) => h.text())).toEqual(['⛔ Errors (1)', '⚠ Warnings (1)'])
    const empty = mount(DiagnosticsList, { props: { diagnostics: [] } })
    expect(empty.find('[data-testid="luz-diagnostics-none"]').exists()).toBe(true)
  })

  describe('repeated diagnostics (LW-320)', () => {
    const TEX = (line: number, over: Partial<Diagnostic> = {}): Diagnostic => ({
      ruleCode: 'PF-DOC-006', severity: 'warning', filePath: 'preambles/custom.tex', line, column: 3, message: '`\\the` computes a value', suggestion: 'write it', ...over,
    })
    const NO_COLUMN: Diagnostic = { ...TEX(9) }
    delete NO_COLUMN.column
    const show = (diagnostics: Diagnostic[]) =>
      mount(DiagnosticsList, { props: { diagnostics, nodeTitle: () => 'Chapter One' } })

    it('shows repeated warnings as one closed entry with a count and every line', () => {
      const w = show([TEX(1), WARN, TEX(4), NO_COLUMN])
      expect(w.find('h4').text()).toBe('⚠ Warnings (4)')
      const repeated = w.findAll('[data-testid="luz-diagnostic-repeated"]')
      expect(repeated).toHaveLength(1)
      expect(repeated[0]!.attributes('open')).toBeUndefined()
      expect(repeated[0]!.find('summary').text()).toContain('PF-DOC-006 · preambles/custom.tex · 3 times')
      expect(repeated[0]!.find('summary').text()).toContain('write it')
      expect(repeated[0]!.findAll('[data-testid="luz-diagnostic"]').map((d) => d.text()))
        .toEqual(['Line 1, column 3', 'Line 4, column 3', 'Line 9'])
      // The single one keeps its place after the first of the repeated ones.
      expect(w.findAll('section > ul > li')).toHaveLength(2)
      expect(w.findAll('section > ul > li')[1]!.text()).toContain('empty unit')
    })

    it('merges two equal warnings', () => {
      expect(show([TEX(1), TEX(2)]).find('summary').text()).toContain('2 times')
    })

    it.each<[string, Partial<Diagnostic>]>([
      ['rule', { ruleCode: 'PF-SYN-003' }],
      ['file', { filePath: 'preambles/other.tex' }],
      ['message', { message: 'other' }],
      ['suggestion', { suggestion: 'other' }],
      ['severity', { severity: 'hint' }],
    ])('keeps warnings with another %s apart', (_, over) => {
      const w = show([TEX(1), TEX(2, over)])
      expect(w.find('[data-testid="luz-diagnostic-repeated"]').exists()).toBe(false)
      expect(w.findAll('[data-testid="luz-diagnostic"]')).toHaveLength(2)
    })

    it('never merges errors, and keeps them first', () => {
      const w = show([TEX(1), TEX(2), TEX(3, { severity: 'error' }), TEX(4, { severity: 'error' })])
      expect(w.findAll('h4').map((h) => h.text())).toEqual(['⛔ Errors (2)', '⚠ Warnings (2)'])
      const errors = w.find('[data-testid="luz-diagnostics-error"]')
      expect(errors.find('details').exists()).toBe(false)
      expect(errors.findAll('[data-testid="luz-diagnostic"]')).toHaveLength(2)
    })

    it('opens the exact place of a repeated warning in a chapter', async () => {
      const warn = (anchorId?: string): Diagnostic => ({ ...ERR(), severity: 'warning', ...(anchorId ? { anchorId } : {}) })
      const w = show([warn('fig-1'), warn(), warn('fig-3')])
      expect(w.find('summary').text()).toContain('Chapter One · 3 times')
      const places = w.findAll('details button')
      expect(places.map((p) => p.text())).toEqual(['Place 1', 'Place 2', 'Place 3'])
      for (const p of places) await p.trigger('click')
      expect(w.emitted('open')).toEqual([[NODE, 'fig-1'], [NODE, undefined], [NODE, 'fig-3']])
    })
  })
})
