// Repairs a layout tree read from .luz-workspace.json before the layout ops run on it
// (01-workspace.min.md §LAYOUT L1). The ops match nodes by id regardless of type, so a tree from
// disk must have unique ids and well-formed nodes first (LW-108).

import { defaultLayoutIdGenerator, normalizeSizes, type LayoutIdGenerator, type LayoutIdKind } from './ops'
import type { LayoutNode, SplitPaneNode, TabGroupNode, WorkspaceTab } from './types'

/** Deepest split nesting kept; deeper subtrees are dropped (Go: workspace.MaxLayoutDepth). */
export const MAX_LAYOUT_DEPTH = 32

/**
 * Returns a repaired copy of `input`, or a single empty tab group when nothing usable is left.
 * A valid tree comes back deep-equal to the input. Repairs:
 * - a node that is not an object of type split or tabGroup is dropped; a split left with fewer
 *   than two children collapses to the remaining child; splits nested deeper than
 *   MAX_LAYOUT_DEPTH are dropped;
 * - a split's direction defaults to horizontal; its sizes are normalised to sum 100 with the
 *   first pane clamped to 10..90 (as `resize` does), or 50/50 when unusable;
 * - a tab that is not an object with a non-empty string kind and a string targetId is dropped; a
 *   kind outside the contract union is kept (the renderer shows a placeholder for it); a
 *   missing title becomes "" and a missing pinned false;
 * - empty or duplicate ids (one namespace across splits, groups and tabs, first occurrence in
 *   depth-first order wins) get new ids from `generateId`;
 * - activeTabId must name a tab of its group, else it becomes the first tab or null;
 *   syncGroupId must be a string or null.
 */
export function validateLayout(input: unknown, generateId: LayoutIdGenerator = defaultLayoutIdGenerator): LayoutNode {
  const parsed = parseNode(input, 0)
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

  const first = parseNode(v.first, depth + 1)
  const second = parseNode(v.second, depth + 1)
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
      if (!isRecord(t) || typeof t.kind !== 'string' || t.kind === '' || typeof t.targetId !== 'string') continue
      tabs.push({
        id: str(t.id),
        // Kept as is: an unknown kind renders as a placeholder rather than losing the tab.
        kind: t.kind as WorkspaceTab['kind'],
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
