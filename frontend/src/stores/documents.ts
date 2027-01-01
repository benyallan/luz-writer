// Documents store (LW-092): one entry per open node document, shared by every pane that shows the
// node (single source of truth), with debounced saves and echo-safe remote sync.
//
// - acquire(nodeId) / release(nodeId) count the panes using an entry; the first acquire loads
//   the document (DocumentBridge.LoadNodeDocument), the last release saves pending edits and
//   drops the entry.
// - update(nodeId, doc, sourceId) records an edit: the entry becomes dirty and is saved with
//   SaveNodeDocument(doc, baseRevision, windowId) 400 ms after the last edit of a burst. Saves of one node never
//   overlap; edits made while a save runs are saved right after it.
// - document:updated from another window (own echoes are dropped by useLuzEvent) reloads a clean
//   entry, or marks a dirty one as in conflict: autosave stops until the author keeps their
//   version (saved over the remote one) or loads the remote one. "Keep mine" writes over the
//   version known at the click, never over a later one: that one asks again (LW-272).
// - Every save names the revision it was edited from (D-44, LW-195). When another window saved
//   since then, Go writes nothing and answers ERR_REVISION_CONFLICT: the entry is in conflict,
//   even if the document:updated event has not arrived yet. Events for a revision this window
//   already knows are ignored.
// - A suggestion of a plugin never changes the text, so it raises no conflict (LW-343): when a write
//   that may be one meets unsaved edits, the file is read, and annotations that are new in it are
//   taken into the entry. Any other difference from the version the edits started from is a conflict.
// - Conflict edges (LW-203): a conflict raised while our save runs keeps the entry dirty, so
//   "Keep mine" saves again over the remote write; edits typed while a reload runs raise a
//   conflict instead of being replaced; closing the last pane of an entry in conflict keeps
//   the entry (and its local edits), so reopening the node shows the conflict again.
// - No autosave while a reload runs (LW-213): an edit typed then is either a conflict (the reload
//   saw it) or saved once the reload fails.
// - Project switch (LW-213): before it, pending edits are saved while the old project is still
//   open, and unresolved conflicts with local edits veto the switch; after it, every entry is
//   dropped without saving.
// - The same project opened again (LW-282): entries without unsaved edits are loaded again.
// - A save that fails loses nothing (LW-277): the text vetoes the switch too, and closing the last
//   pane keeps the entry. Opening the node again shows the text and tries to save it.
// - Every content change bumps `rev` and records its `source`, so each editor applies changes
//   that came from elsewhere (another pane, a reload) and ignores its own.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { reactive, toRaw } from 'vue'
import { DocumentBridge, toBridgeError, useLuzEvent, windowId, type ast, type BridgeError } from '../bridge'
import type { UnsavedText } from '../lifecycle/closeGuard'
import type { NodeItem } from '../types/manifest'
import { useWorkspaceStore } from './workspace'

/** Debounce between the last edit of a burst and its save. */
export const SAVE_DELAY_MS = 400
/** How long saving waits for a running remote reload to decide before giving up (LW-227). */
export const RELOAD_WAIT_MS = 5000
/** As the edit counter of a load: no text may be replaced. */
const MERGE = -1

/** TipTap/ProseMirror JSON of a node's `doc` (02-ast §FILE: Block is TipTap JSON). */
export interface DocJSON {
  type: string
  attrs?: Record<string, unknown>
  content?: DocJSON[]
  marks?: { type: string; attrs?: Record<string, unknown> }[]
  text?: string
}

export type EntryStatus = 'loading' | 'ready' | 'error'

export interface DocumentEntry {
  nodeId: string
  status: EntryStatus
  /** The whole NodeDocument as Go stores it; `doc` holds the latest local content. */
  document: ast.NodeDocument | null
  dirty: boolean
  saving: boolean
  /** A remote change arrived while this entry had unsaved edits. */
  conflict: boolean
  /** The conflict is a newer one: the node was saved elsewhere again after "Keep mine". */
  conflictAgain: boolean
  error: BridgeError | null
  /** Bumped on every content change; `source` says who made it ('' = loaded from Go). */
  rev: number
  source: string
}

interface Internal {
  refs: number
  timer: ReturnType<typeof setTimeout> | null
  /** Edit counter, to tell whether edits happened while a save was running. */
  edits: number
  /** Revision the local content was edited from, or the one that "Keep mine" replaces. */
  base: number
  /** The document the local content was edited from: the last one loaded or saved. */
  baseDocument: ast.NodeDocument | null
  /** Newest revision this window knows of: events up to it bring nothing new. */
  known: number
  /** Newest revision a document:updated named while a load was running (LW-256). */
  announced: number
  /** Running save, if any. */
  inflight: Promise<void> | null
  /** Bumped by every load, so a late load result never overwrites a newer one. */
  loadSeq: number
  /** A load of a ready entry (remote reload) is running: autosave waits for it. */
  reloading: boolean
  /** The running load, so release() can wait for a reload to decide (LW-217). */
  loading: Promise<void> | null
  /** Counts the clicks on Keep mine and Load theirs: the last one wins (LW-268). */
  choice: number
}

interface DocumentUpdatedPayload {
  nodeId: string
  originWindowId?: string
  revision: number
}

function isDocumentUpdated(p: unknown): p is DocumentUpdatedPayload {
  return typeof p === 'object' && p !== null && typeof (p as { nodeId?: unknown }).nodeId === 'string'
}

/** The node's current revision in the details of an ERR_REVISION_CONFLICT; 0 when missing. */
function currentRevision(e: BridgeError): number {
  const r = (e.details as { currentRevision?: unknown } | undefined)?.currentRevision
  return typeof r === 'number' ? r : 0
}

/**
 * The `doc` of a NodeDocument as TipTap JSON, without Vue's reactive proxy: a proxy answers its own
 * function for a key named "hasOwnProperty", so an attr with that name would be lost.
 */
export function docOf(document: ast.NodeDocument): DocJSON {
  return toRaw(document).doc as unknown as DocJSON
}

function isEmpty(v: unknown): boolean {
  return v === undefined || v === null || v === '' || (typeof v === 'object' && Object.keys(v).length === 0)
}

/**
 * Whether two parts of a document are the same. Go leaves out some empty fields of a node or an
 * annotation, so there an empty one is a missing one (`fields`); inside attrs and pluginData it is not.
 */
function sameJson(a: unknown, b: unknown, fields = true): boolean {
  if (a === b) return true
  if (typeof a !== 'object' || typeof b !== 'object' || a === null || b === null) return false
  if (Array.isArray(a) !== Array.isArray(b)) return false
  const [x, y] = [a as Record<string, unknown>, b as Record<string, unknown>]
  return [...new Set([...Object.keys(x), ...Object.keys(y)])].every((k) =>
    (fields && isEmpty(x[k]) && isEmpty(y[k])) || sameJson(x[k], y[k], fields && k !== 'attrs' && k !== 'pluginData'))
}

/** The annotations that `now` has and `before` has not; null when anything else differs (LW-343). */
function onlyAdded(before: ast.NodeDocument | null, now: ast.NodeDocument): ast.Annotation[] | null {
  if (!before) return null
  const left = new Map((now.annotations ?? []).map((a) => [a.id, a]))
  for (const a of before.annotations ?? []) {
    if (!sameJson(a, left.get(a.id))) return null
    left.delete(a.id)
  }
  const rest = (d: ast.NodeDocument) => ({ ...d, annotations: null })
  return sameJson(rest(before), rest(now)) ? [...left.values()] : null
}

/**
 * The annotations whose anchor is in the text. The others stay in the entry, where Undo may bring
 * their anchor back, but are not saved: Go refuses a document that has one (LW-344).
 */
export function placedAnnotations(document: ast.NodeDocument): ast.Annotation[] {
  const { annotations } = toRaw(document)
  if (!annotations?.length) return annotations ?? []
  const anchors = new Set<unknown>()
  const walk = (node: DocJSON): void => {
    if (node.type === 'annotationAnchor') anchors.add(node.attrs?.id)
    node.content?.forEach(walk)
  }
  walk(docOf(document))
  return annotations.filter((a) => anchors.has(a.anchorId))
}

export const useDocumentsStore = defineStore('documents', () => {
  const entries = reactive(new Map<string, DocumentEntry>())
  const internals = new Map<string, Internal>()

  useLuzEvent<unknown>('document:updated', (payload) => {
    if (!isDocumentUpdated(payload)) return
    // A same-window echo reaching here (e.g. relayed) is ignored too.
    if (payload.originWindowId !== undefined && payload.originWindowId === windowId) return
    changedElsewhere(payload)
  })

  /** The file of a node was changed, not by a save of this store. */
  function changedElsewhere(payload: DocumentUpdatedPayload): void {
    const entry = entries.get(payload.nodeId)
    if (!entry) return
    const i = internal(payload.nodeId)
    // The running load may have read the file before this write: it checks when it ends.
    if (i.loading) i.announced = Math.max(i.announced, payload.revision)
    if (entry.status === 'loading') return
    if (payload.revision <= i.known) return
    if (entry.dirty || entry.saving) {
      // Not written by a window: a plugin's suggestion, unless the file says otherwise (LW-343).
      if (!payload.originWindowId && !entry.conflict) {
        cancelTimer(payload.nodeId)
        void load(payload.nodeId, MERGE)
        return
      }
      i.known = payload.revision
      entry.conflict = true
      cancelTimer(payload.nodeId)
      return
    }
    void load(payload.nodeId)
  }

  function internal(nodeId: string): Internal {
    let i = internals.get(nodeId)
    if (!i) {
      i = { refs: 0, timer: null, edits: 0, base: 0, baseDocument: null, known: 0, announced: 0, inflight: null, loadSeq: 0, reloading: false, loading: null, choice: 0 }
      internals.set(nodeId, i)
    }
    return i
  }

  function cancelTimer(nodeId: string): void {
    const i = internals.get(nodeId)
    if (i?.timer) {
      clearTimeout(i.timer)
      i.timer = null
    }
  }

  function report(entry: DocumentEntry, e: unknown): void {
    const err = toBridgeError(e)
    entry.error = err
    useWorkspaceStore().lastError = err
  }

  /**
   * `edits`: the edit counter whose text the load may replace. Text typed later is kept: with the new
   * annotations of the file when nothing else changed in it, or else as a conflict.
   */
  function load(nodeId: string, edits = internal(nodeId).edits): Promise<void> {
    const run = loadNow(nodeId, edits)
    const i = internals.get(nodeId)
    if (i) {
      i.loading = run
      void run.finally(() => {
        if (i.loading === run) i.loading = null
      })
    }
    return run
  }

  async function loadNow(nodeId: string, edits: number): Promise<void> {
    const entry = entries.get(nodeId)
    if (!entry) return
    const i = internal(nodeId)
    const seq = ++i.loadSeq
    i.announced = 0
    i.reloading = entry.status === 'ready'
    try {
      // A running save decides which version the edits start from.
      if (i.inflight) await i.inflight
      if (i.loadSeq !== seq || entries.get(nodeId) !== entry) return
      const { document, revision } = await DocumentBridge.LoadNodeDocument(nodeId)
      if (i.loadSeq !== seq || entries.get(nodeId) !== entry) return
      const added = i.edits !== edits ? onlyAdded(i.baseDocument, document) : null
      if (i.edits === edits && i.announced > revision) return await load(nodeId) // already outdated
      i.reloading = false
      i.known = Math.max(revision, i.announced, edits === MERGE ? i.known : 0)
      if (added) {
        i.base = revision
        i.baseDocument = document
        takeIn(entry, added)
        if (entry.dirty) schedule(nodeId, i)
        return
      }
      if (i.edits !== edits) {
        // Edits were typed while this reload ran: replacing would lose them. They may be saved by
        // now, in a version that the file does not have any more: Keep mine saves them again.
        entry.conflict = true
        entry.dirty = true
        cancelTimer(nodeId)
        return
      }
      i.base = revision
      i.baseDocument = document
      entry.document = document
      entry.status = 'ready'
      entry.dirty = false
      entry.conflict = false
      entry.conflictAgain = false
      entry.error = null
      entry.rev += 1
      entry.source = ''
    } catch (e) {
      if (i.loadSeq !== seq || entries.get(nodeId) !== entry) return
      i.reloading = false
      if (entry.status === 'loading') entry.status = 'error'
      report(entry, e)
      // The reload failed: edits typed meanwhile were held back, save them now.
      if (i.edits !== edits && entry.dirty && !entry.conflict) schedule(nodeId, i)
    }
  }

  /** Adds annotations of the file to an entry with unsaved edits. The text stays as it is. */
  function takeIn(entry: DocumentEntry, added: ast.Annotation[]): void {
    if (!entry.document || added.length === 0) return
    const document = toRaw(entry.document)
    entry.document = { ...document, annotations: [...(document.annotations ?? []), ...added] } as ast.NodeDocument
    entry.rev += 1
    entry.source = ''
  }

  /** Starts using nodeId's document (loads it on first use). Returns the shared entry. */
  function acquire(nodeId: string): DocumentEntry {
    const i = internal(nodeId)
    i.refs += 1
    let entry = entries.get(nodeId)
    if (!entry) {
      entries.set(nodeId, {
        nodeId,
        status: 'loading',
        document: null,
        dirty: false,
        saving: false,
        conflict: false,
        conflictAgain: false,
        error: null,
        rev: 0,
        source: '',
      })
      entry = entries.get(nodeId) as DocumentEntry
      void load(nodeId)
    } else if (entry.dirty && !i.reloading) {
      // Kept by release(): try its save again. Nothing is saved while it is in conflict.
      schedule(nodeId, i)
    }
    return entry
  }

  /**
   * Stops using nodeId's document; the last user saves pending edits and drops the entry. An
   * entry with edits that could not be saved is kept: acquiring the node again shows them, and
   * the conflict if that was the reason.
   */
  async function release(nodeId: string): Promise<void> {
    const i = internals.get(nodeId)
    if (!i || i.refs === 0) return
    i.refs -= 1
    if (i.refs > 0) return
    // A remote reload decides first: it replaces the document or raises a conflict. Saving the
    // held-back edits before that would write over the remote version (LW-217).
    // A reload that does not end in time keeps the entry (and its edits) instead (LW-227), until it
    // ends (LW-228).
    if (await reloadSettled(i)) return letGo(nodeId, i)
    void (async () => {
      while (i.reloading && i.loading) await i.loading
      await letGo(nodeId, i)
    })()
  }

  /** Saves and drops the entry of a node that no pane uses, unless its edits could not be saved. */
  async function letGo(nodeId: string, i: Internal): Promise<void> {
    if (i.refs > 0) return
    const entry = entries.get(nodeId)
    if (entry?.conflict) await i.inflight
    // Also the save of a Keep mine that was waiting for that one: Go may refuse it (LW-272).
    if (!entry?.conflict) await flush(nodeId)
    if (entry?.dirty) return
    // Not a new entry of the node, made after a project switch dropped this one.
    if (i.refs === 0 && internals.get(nodeId) === i) {
      cancelTimer(nodeId)
      entries.delete(nodeId)
      internals.delete(nodeId)
    }
  }

  /** Records an edit made by editor `sourceId` and schedules the save. */
  function update(nodeId: string, doc: DocJSON, sourceId: string): void {
    edit(nodeId, { doc: doc as unknown as ast.Node }, sourceId)
  }

  /** Changes the annotations of a node, as an edit made by editor `sourceId` (LW-344). */
  function annotate(nodeId: string, change: (now: ast.Annotation[]) => ast.Annotation[], sourceId: string): void {
    const document = entries.get(nodeId)?.document
    if (document) edit(nodeId, { annotations: change(toRaw(document).annotations ?? []) }, sourceId)
  }

  function edit(nodeId: string, part: Partial<Pick<ast.NodeDocument, 'doc' | 'annotations'>>, sourceId: string): void {
    const entry = entries.get(nodeId)
    if (!entry?.document || entry.status !== 'ready') return
    const i = internal(nodeId)
    entry.document = { ...toRaw(entry.document), ...part } as ast.NodeDocument
    entry.dirty = true
    entry.rev += 1
    entry.source = sourceId
    i.edits += 1
    if (entry.conflict || i.reloading) return
    schedule(nodeId, i)
  }

  function schedule(nodeId: string, i: Internal): void {
    cancelTimer(nodeId)
    i.timer = setTimeout(() => {
      i.timer = null
      void flush(nodeId)
    }, SAVE_DELAY_MS)
  }

  /**
   * Saves nodeId now if it has unsaved edits. Only one save of a node runs at a time: callers
   * that find one running wait for it and check again, and edits made during a save are saved
   * right after it (unless a debounce timer will do it).
   */
  async function flush(nodeId: string): Promise<void> {
    cancelTimer(nodeId)
    const i = internals.get(nodeId)
    const entry = entries.get(nodeId)
    if (!i || !entry) return
    for (;;) {
      if (i.inflight) {
        await i.inflight
        continue
      }
      // Dropped meanwhile, for example because the node was deleted: its load never ends then.
      if (entries.get(nodeId) !== entry) return
      // The load decides what the edits are saved over (LW-343).
      if (i.reloading) {
        if (!(await reloadSettled(i))) return
        continue
      }
      if (!entry.dirty || !entry.document || entry.conflict) return
      const { edits, base } = i
      // Not the reactive proxy, which would lose an attr named "hasOwnProperty" (see docOf).
      const document = { ...toRaw(entry.document), annotations: placedAnnotations(entry.document) } as ast.NodeDocument
      let failed = false
      let refused: BridgeError | null = null
      entry.saving = true
      const run = (async () => {
        try {
          const revision = await DocumentBridge.SaveNodeDocument(document, base, windowId)
          i.base = revision
          i.baseDocument = document
          i.known = Math.max(i.known, revision)
          entry.error = null
          // A conflict raised during this save may be a remote write that landed after ours:
          // stay dirty, so "Keep mine" saves the local version again.
          if (i.edits === edits && !entry.conflict) entry.dirty = false
        } catch (e) {
          failed = true
          // The node was deleted meanwhile: nothing is left to save or to report (LW-228).
          if (entries.get(nodeId) !== entry) return
          const err = toBridgeError(e)
          if (err.code === 'ERR_REVISION_CONFLICT') {
            refused = err
            i.known = Math.max(i.known, currentRevision(err))
            return
          }
          report(entry, err)
        } finally {
          entry.saving = false
        }
      })()
      i.inflight = run
      try {
        await run
      } finally {
        if (i.inflight === run) i.inflight = null
      }
      if (refused) {
        if (!(await mergedAfter(nodeId, entry, i, base, refused))) return
      } else if (failed || i.timer) return
    }
  }

  /**
   * After Go refused a save made from revision `base`: whether what is in the file now could be taken
   * in, so that the save can be tried again. If not, the entry is in conflict.
   */
  async function mergedAfter(nodeId: string, entry: DocumentEntry, i: Internal, base: number, refused: BridgeError): Promise<boolean> {
    if (!entry.conflict) {
      if (!i.reloading) void load(nodeId, MERGE)
      if (!(await reloadSettled(i)) || entries.get(nodeId) !== entry) return false
      if (i.base !== base && !entry.conflict) return true
    }
    entry.conflict = true
    cancelTimer(nodeId)
    // Not an error to show: the conflict notice asks the author. With no pane left to show it, say
    // it in the workspace.
    if (i.refs === 0) report(entry, refused)
    return false
  }

  /**
   * Conflict: overwrite the remote version with the local one. Only the version known at the
   * click: Go refuses the save when the node was saved elsewhere since, and the conflict is back.
   */
  async function keepMine(nodeId: string): Promise<void> {
    const entry = entries.get(nodeId)
    if (!entry?.conflict) return
    const i = internal(nodeId)
    // A save still running started before this choice: its result must not clear the entry or
    // replace the base set below (LW-256).
    const choice = ++i.choice
    const { known } = i
    while (i.inflight) await i.inflight
    if (entries.get(nodeId) !== entry || !entry.conflict || i.choice !== choice) return
    // A running "Load theirs" is called off.
    i.loadSeq += 1
    i.reloading = false
    entry.conflict = false
    i.base = known
    await flush(nodeId)
    entry.conflictAgain = entry.conflict
  }

  /** Conflict: drop local edits and load the remote version. */
  async function loadTheirs(nodeId: string): Promise<void> {
    const entry = entries.get(nodeId)
    if (!entry) return
    cancelTimer(nodeId)
    const i = internal(nodeId)
    // Calls off a Keep mine that waits for the running save: its write would land after this load.
    i.choice += 1
    // The author drops the text there is now, not what they type while the save ends (LW-271).
    const { edits } = i
    await i.inflight
    await load(nodeId, edits)
  }

  /**
   * Accepts or rejects a plugin's suggestion (LW-096); resolves to the error when it was refused. Go
   * changes the file, so the text on screen is saved first, and the new one comes like a change made
   * in another window: the event about it is this window's own echo, which nobody gets.
   */
  async function resolveProposal(nodeId: string, proposalId: string, accept: boolean): Promise<BridgeError | null> {
    await flush(nodeId)
    // The last keys may reach the store while that save runs: it leaves them to the debounce.
    if (entries.get(nodeId)?.dirty) await flush(nodeId)
    await internals.get(nodeId)?.loading
    const entry = entries.get(nodeId)
    if (!entry || entry.dirty || entry.conflict) {
      const message = entry?.conflict
        ? 'This text was changed in another window: choose Keep mine or Load theirs first.'
        : 'This text is not saved yet. Try again when it is.'
      return { code: 'ERR_REVISION_CONFLICT', message }
    }
    try {
      const { revision } = await DocumentBridge.ResolveAnnotationProposal(nodeId, proposalId, accept, windowId)
      changedElsewhere({ nodeId, revision })
      await internals.get(nodeId)?.loading
      return null
    } catch (e) {
      return toBridgeError(e)
    }
  }

  /**
   * Waits, at most RELOAD_WAIT_MS, until no remote reload of the node runs; false when one is
   * still running then. Saving held-back edits before a reload decides (replace, or conflict)
   * would write them over the remote version (LW-217, LW-227).
   */
  async function reloadSettled(i: Internal): Promise<boolean> {
    let timer: ReturnType<typeof setTimeout> | undefined
    const timeout = new Promise<'timeout'>((resolve) => {
      timer = setTimeout(() => resolve('timeout'), RELOAD_WAIT_MS)
    })
    try {
      while (i.reloading && i.loading) {
        if ((await Promise.race([i.loading, timeout])) === 'timeout') return false
      }
      return true
    } finally {
      clearTimeout(timer)
    }
  }

  const beforeFlush = new Set<() => void>()

  /** Registers what flushAll runs first, such as storing a text still in a field of the Inspector.
   *  Returns its removal. */
  function onBeforeFlush(hook: () => void): () => void {
    beforeFlush.add(hook)
    return () => beforeFlush.delete(hook)
  }

  /** Saves every entry with pending edits, each once its running remote reload has decided;
   *  an entry whose reload is still running after RELOAD_WAIT_MS is left unsaved. */
  async function flushAll(): Promise<void> {
    for (const hook of [...beforeFlush]) hook()
    do {
      await Promise.all([...entries.keys()].map(async (id) => {
        const i = internals.get(id)
        if (i && !(await reloadSettled(i))) return
        await flush(id)
      }))
      // Again while a save runs: a Keep mine clicked meanwhile starts its own (LW-272).
    } while ([...internals.values()].some((i) => i.inflight))
  }

  /** The nodes with edits that are not saved, and why (LW-278: asked about before quitting). */
  function unsaved(): UnsavedText[] {
    return [...entries.values()].filter((e) => e.dirty).map((e) => ({
      nodeId: e.nodeId,
      title: nodeTitle(e.nodeId),
      reason: unsavedReason(e),
    }))
  }

  function unsavedReason(e: DocumentEntry): string {
    if (e.conflict) return 'it was also changed in another window: open it and choose Keep mine or Load theirs'
    if (internals.get(e.nodeId)?.reloading) return 'it is still loading'
    if (e.saving) return 'it is still being saved'
    return e.error?.message ?? 'it is not saved yet'
  }

  function get(nodeId: string): DocumentEntry | undefined {
    return entries.get(nodeId)
  }

  const workspace = useWorkspaceStore()

  // Before a project switch: save what can be saved while the old project is still open; local
  // edits that are left cannot be dropped silently, so they veto the switch.
  workspace.onBeforeProjectSwitch(async () => {
    await flushAll()
    const unsaved = [...entries.values()].filter((e) => e.dirty)
    const reloading = unsaved.filter((e) => internals.get(e.nodeId)?.reloading)
    if (reloading.length > 0) {
      const titles = reloading.map((e) => `“${nodeTitle(e.nodeId)}”`).join(', ')
      return `${titles} is still loading: try again in a moment.`
    }
    // Conflicts too: without a project, neither Keep mine nor Load theirs can work (LW-284).
    const lost = (e: DocumentEntry) => !e.conflict && e.error?.code === 'ERR_PROJECT_NOT_OPEN'
    if (unsaved.some(lost) && unsaved.every((e) => e.conflict || lost(e))) return leaveClosedProject(unsaved)
    const blocked = unsaved.filter((e) => e.conflict)
    if (blocked.length > 0) {
      const titles = blocked.map((e) => `“${nodeTitle(e.nodeId)}”`).join(', ')
      return `Unresolved conflicting edits in ${titles}: open it and choose Keep mine or Load theirs before switching project.`
    }
    if (unsaved.length === 0) return null
    const failed = unsaved.map((e) => `“${nodeTitle(e.nodeId)}”${e.error ? ` (${e.error.message})` : ''}`).join(', ')
    return `Could not save ${failed}. The project stays open so that the text is not lost: try again.`
  }, 'documents')

  /**
   * The text the author was last warned about in leaveClosedProject, as the edit counter of each
   * entry; empty when none. By object, not node id: an entry made anew counts from 0 (LW-284).
   */
  let warnedAbout = new Map<Internal, number>()

  /**
   * Go has no project open any more, so these edits can never be saved (LW-279). Refusing every
   * switch would leave only quitting: the first try warns, and the next one goes through, unless
   * the text changed since. Opening the same project again keeps the entries.
   */
  function leaveClosedProject(unsaved: DocumentEntry[]): string | null {
    const text = new Map(unsaved.map((e) => [internal(e.nodeId), internal(e.nodeId).edits]))
    if (warnedAbout.size === text.size && [...text].every(([i, edits]) => warnedAbout.get(i) === edits)) {
      warnedAbout.clear()
      return null
    }
    warnedAbout = text
    const titles = unsaved.map((e) => `“${nodeTitle(e.nodeId)}”`).join(', ')
    return `The project was closed unexpectedly, and ${titles} could not be saved. To keep the text, open the same project again. If you try again and close it or open another project, the text is lost.`
  }

  // Deleted nodes (LW-188): their file is gone, so a save could only fail. Drop their entries
  // without saving; the tabs showing them are closed next (their release then finds nothing).
  workspace.onNodesRemoved((ids) => {
    for (const id of ids) {
      const i = internals.get(id)
      if (i) {
        if (i.timer) clearTimeout(i.timer)
        i.loadSeq += 1
        internals.delete(id)
      }
      entries.delete(id)
    }
  })

  // After the project changed: nothing here belongs to the new project. Drop without saving.
  workspace.onProjectChange(() => {
    for (const i of internals.values()) {
      if (i.timer) clearTimeout(i.timer)
      i.loadSeq += 1
    }
    internals.clear()
    entries.clear()
    warnedAbout.clear()
  }, 'documents')

  // The same project was opened again (LW-282): the revisions known here are void, and the files
  // may have changed. Load what has no unsaved edits; edits are kept and their save decides.
  workspace.onProjectReopened(async () => {
    warnedAbout.clear()
    await Promise.all([...entries.keys()].map(reopened))
  }, 'documents')

  async function reopened(nodeId: string): Promise<void> {
    const entry = entries.get(nodeId)
    const i = internals.get(nodeId)
    if (!entry || !i) return
    // A save still running may have reached the project as it was before.
    while (i.inflight) await i.inflight
    if (entries.get(nodeId) !== entry) return
    if (!entry.dirty) await load(nodeId)
    else if (!entry.conflict && !i.reloading) schedule(nodeId, i)
  }

  function nodeTitle(nodeId: string): string {
    const find = (nodes: NodeItem[]): NodeItem | undefined => {
      for (const n of nodes) {
        if (n.id === nodeId) return n
        const hit = find(n.children)
        if (hit) return hit
      }
      return undefined
    }
    return find(workspace.manifest?.tree ?? [])?.title ?? nodeId
  }

  return { entries, acquire, release, update, annotate, flush, flushAll, onBeforeFlush, unsaved, keepMine, loadTheirs, resolveProposal, get }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useDocumentsStore, import.meta.hot))
