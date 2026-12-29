// The anchors of the whole project (LW-095), for the anchor picker and to flag a crossRef whose target
// is gone. The list is what the files hold. It is read when something first asks for it, and again
// after a change that can touch an anchor.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { computed, onScopeDispose, ref, shallowRef, watch } from 'vue'
import type { JSONContent } from '@tiptap/core'
import { DocumentBridge, getTransport, isLuzEnvelope, toBridgeError, type BridgeError, type workspace as models } from '../bridge'
import { docOf, useDocumentsStore } from './documents'
import { useWorkspaceStore } from './workspace'

export type AnchorSummary = models.AnchorSummary

export const RELOAD_DELAY_MS = 300

const key = (nodeId: string, anchorId: string): string => `${nodeId}/${anchorId}`

/** The anchor ids in a document, as Go lists them (internal/workspace/anchors.go). */
export function anchorIdsOf(node: JSONContent, out = new Set<string>()): Set<string> {
  const add = (id: unknown): void => {
    if (typeof id === 'string' && id !== '') out.add(id)
  }
  if (node.type !== 'annotationAnchor') add(node.attrs?.anchorId)
  for (const m of node.marks ?? []) if (m.type === 'semanticSpan') add(m.attrs?.anchorId)
  for (const child of node.content ?? []) anchorIdsOf(child, out)
  return out
}

export const useAnchorsStore = defineStore('anchors', () => {
  const workspace = useWorkspaceStore()
  const documents = useDocumentsStore()

  /** In reading order; null until it was read. */
  const list = shallowRef<AnchorSummary[] | null>(null)
  const error = ref<BridgeError | null>(null)
  const byKey = computed(() => {
    const out = new Map<string, AnchorSummary>()
    // The first one wins, as in Go.
    for (const a of list.value ?? []) if (!out.has(key(a.nodeId, a.anchorId))) out.set(key(a.nodeId, a.anchorId), a)
    return out
  })

  let wanted = false
  let seq = 0
  let timer: ReturnType<typeof setTimeout> | undefined

  async function load(): Promise<void> {
    wanted = true
    clearTimeout(timer)
    const mine = ++seq
    try {
      const next = await DocumentBridge.ListAllAnchors()
      if (mine !== seq) return
      list.value = next
      error.value = null
    } catch (e) {
      if (mine === seq) error.value = toBridgeError(e)
    }
  }

  /** Reads the list again, with the anchors the author has just made. */
  async function refresh(): Promise<void> {
    await documents.flushAll()
    await load()
  }

  function schedule(): void {
    if (!wanted) return
    clearTimeout(timer)
    timer = setTimeout(() => void load(), RELOAD_DELAY_MS)
  }

  function find(nodeId: unknown, anchorId: unknown): AnchorSummary | null {
    return byKey.value.get(key(String(nodeId), String(anchorId))) ?? null
  }

  /** Whether the target is known to be missing; false while the list is not read. */
  function isBroken(nodeId: unknown, anchorId: unknown): boolean {
    if (list.value === null) {
      if (!wanted) {
        wanted = true
        schedule()
      }
      return false
    }
    return find(nodeId, anchorId) === null
  }

  function onSaved(nodeId: string): void {
    const document = documents.get(nodeId)?.document
    if (document && list.value) {
      const now = anchorIdsOf(docOf(document))
      const before = new Set(list.value.filter((a) => a.nodeId === nodeId).map((a) => a.anchorId))
      if (now.size === before.size && [...now].every((id) => before.has(id))) return
    }
    schedule()
  }

  // Not useLuzEvent: the saves of this window count too.
  const off = getTransport().on('document:updated', (e) => {
    const nodeId = isLuzEnvelope(e) ? (e.payload as { nodeId?: unknown } | null)?.nodeId : undefined
    if (typeof nodeId === 'string') onSaved(nodeId)
  })
  watch(() => workspace.manifest?.tree, schedule)
  workspace.onProjectChange(() => {
    seq += 1
    clearTimeout(timer)
    wanted = false
    list.value = null
    error.value = null
  }, 'anchors')
  onScopeDispose(() => {
    clearTimeout(timer)
    off()
  })

  return { list, error, load, refresh, find, isBroken }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useAnchorsStore, import.meta.hot))
