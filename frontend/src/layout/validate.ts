// Repairs a layout tree read from .luz-workspace.json before the layout ops run on it
// (01-workspace.min.md §LAYOUT L1). The ops match nodes by id regardless of type, so a tree from
// disk must have unique ids and well-formed nodes first (LW-108).

import { defaultLayoutIdGenerator, normalizeSizes, type LayoutIdGenerator, type LayoutIdKind } from './ops'
import type { LayoutNode, SplitPaneNode, TabGroupNode, WorkspaceTab } from './types'

/** Deepest node level kept, counting the root as 1, like Go's workspace.MaxLayoutDepth: a path
 *  holds at most MAX_LAYOUT_DEPTH - 1 splits above its tab group. */
export const MAX_LAYOUT_DEPTH = 32

/**
 * Returns a repaired copy of `input`, or a single empty tab group when nothing usable is left.
 * A valid tree comes back deep-equal to the input. Repairs:
 * - a node that is not an object of type split or tabGroup is dropped; a split left with fewer
 *   than two children collapses to the remaining child; a split
 *   whose children would be below level MAX_LAYOUT_DEPTH is dropped;
 * - a split's direction defaults to horizontal; its sizes are normalised to sum 100 with the
 *   first pane clamped to 10..90 (as `resize` does), or 50/50 when unusable;
 * - a tab that is not an object with a kind of the contract union and a string targetId is
 *   dropped (Go refuses a session with any other kind, D-49); a missing title becomes "" and a
 *   missing pinned false; a group of a split that keeps none of its tabs is dropped too;
 * - empty or duplicate ids (one namespace across splits, groups and tabs, first occurrence in
 *   depth-first order wins) get new ids from `generateId`;
 * - activeTabId must name a tab of its group, else it becomes the first tab or null;
 *   syncGroupId must be a string or null.
 */
export function validateLayout(input: unknown, generateId: LayoutIdGenerator = defaultLayoutIdGenerator): LayoutNode {
  const parsed = parseNode(input, 1)
  if (!parsed) return { type: 'tabGroup', id: generateId('tabGroup', new Set()), tabs: [], activeTabId: null, syncGroupId: null }

  // Every id present in the input is reserved, so a minted id never collides with a later one.
  const taken = new Set<string>()
  collectRawIds(parsed, taken)
  const used = new Set<string>()
  const claim = (id: string, kind: LayoutIdKind): string => {
    if (id !== '' && !used.has(id)) {
      used.add(id)
      return id
    }
    const fresh = generateId(kind, taken)
    taken.add(fresh)
    used.add(fresh)
    return fresh
  }
  return assignIds(parsed, claim)
}

// A Record, so adding a kind to the union without listing it here is a type error.
const TAB_KINDS: Record<WorkspaceTab['kind'], true> = {
  'node-editor': true,
  'preamble-form': true,
  'export-profiles': true,
  'plugin-panel': true,
}

function isTabKind(v: unknown): v is WorkspaceTab['kind'] {
  return typeof v === 'string' && Object.hasOwn(TAB_KINDS, v)
}

type RawRecord = Record<string, unknown>

function isRecord(v: unknown): v is RawRecord {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

function str(v: unknown): string {
  return typeof v === 'string' ? v : ''
}

function parseNode(v: unknown, depth: number): LayoutNode | null {
  if (!isRecord(v)) return null
  if (v.type === 'tabGroup') return parseGroup(v)
  if (v.type !== 'split' || depth >= MAX_LAYOUT_DEPTH) return null

  const first = parseChild(v.first, depth + 1)
  const second = parseChild(v.second, depth + 1)
  if (!first || !second) return first ?? second
  const split: SplitPaneNode = {
    type: 'split',
    id: str(v.id),
    direction: v.direction === 'vertical' ? 'vertical' : 'horizontal',
    sizes: parseSizes(v.sizes),
    first,
    second,
  }
  return split
}

/** Like parseNode, but null for a group that had tabs and keeps none. */
function parseChild(v: unknown, depth: number): LayoutNode | null {
  const node = parseNode(v, depth)
  const emptied = node?.type === 'tabGroup' && node.tabs.length === 0 && isRecord(v) && Array.isArray(v.tabs) && v.tabs.length > 0
  return emptied ? null : node
}

function parseSizes(v: unknown): [number, number] {
  if (Array.isArray(v) && v.length === 2 && typeof v[0] === 'number' && typeof v[1] === 'number') {
    return normalizeSizes([v[0], v[1]]) ?? [50, 50]
  }
  return [50, 50]
}

function parseGroup(v: RawRecord): TabGroupNode {
  const tabs: WorkspaceTab[] = []
  if (Array.isArray(v.tabs)) {
    for (const t of v.tabs) {
      if (!isRecord(t) || !isTabKind(t.kind) || typeof t.targetId !== 'string') continue
      tabs.push({
        id: str(t.id),
        kind: t.kind,
        targetId: t.targetId,
        title: str(t.title),
        pinned: t.pinned === true,
      })
    }
  }
  return {
    type: 'tabGroup',
    id: str(v.id),
    tabs,
    activeTabId: typeof v.activeTabId === 'string' ? v.activeTabId : null,
    syncGroupId: typeof v.syncGroupId === 'string' ? v.syncGroupId : null,
  }
}

function collectRawIds(node: LayoutNode, into: Set<string>): void {
  if (node.id !== '') into.add(node.id)
  if (node.type === 'tabGroup') {
    for (const t of node.tabs) if (t.id !== '') into.add(t.id)
    return
  }
  collectRawIds(node.first, into)
  collectRawIds(node.second, into)
}

// Ids are claimed in depth-first pre-order: a split, then its first and second subtrees; a group,
// then its tabs.
function assignIds(node: LayoutNode, claim: (id: string, kind: LayoutIdKind) => string): LayoutNode {
  if (node.type === 'split') {
    const id = claim(node.id, 'split')
    return { ...node, id, first: assignIds(node.first, claim), second: assignIds(node.second, claim) }
  }
  const id = claim(node.id, 'tabGroup')
  const tabs = node.tabs.map((t) => ({ ...t, id: claim(t.id, 'tab') }))
  const active = node.activeTabId !== null && tabs.some((t) => t.id === node.activeTabId) ? node.activeTabId : null
  return { ...node, id, tabs, activeTabId: active ?? tabs[0]?.id ?? null }
}
