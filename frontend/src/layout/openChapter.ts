// Opens a chapter in the focused pane, with the cursor in its text when asked (LW-334). The text may
// come later, so the request waits here, by tab id, until the tab can take the focus.
import { shallowReactive, watch } from 'vue'
import type { NodeItem } from '../types/manifest'
import { requestAnchor } from '../editor/revealAnchor'
import { useLayoutStore } from '../stores/layout'
import { allGroups, findGroup } from './ops'

/** By tab id: what had the focus when the text was asked for. */
const wanted = shallowReactive(new Map<string, Element | null>())

let seq = 0

/** Returns the id of the tab that shows the chapter. */
export function openChapter(node: Pick<NodeItem, 'id' | 'title'>, focus = false): string {
  const layout = useLayoutStore()
  seq += 1
  const id = `node-editor-${node.id}-${Date.now().toString(36)}-${seq}`
  layout.open({ id, kind: 'node-editor', targetId: node.id, title: node.title, pinned: false })
  // The pane may have shown the chapter already, in a tab with another id.
  const active = findGroup(layout.root, layout.focusedGroupId)?.activeTabId ?? id
  if (focus) {
    wanted.set(active, document.activeElement)
    const waits = () => wanted.has(active) && allGroups(layout.root).some((g) => g.tabs.some((t) => t.id === active))
    // A tab that is closed before its text comes takes the request with it.
    watch(waits, () => wanted.delete(active), { once: true })
  }
  return active
}

/** Opens a chapter at an anchor, with the cursor there. */
export function openAt(node: Pick<NodeItem, 'id' | 'title'>, anchorId: string): void {
  requestAnchor(openChapter(node), anchorId)
}

export function findChapter(tree: readonly NodeItem[], id: string): NodeItem | null {
  for (const node of tree) {
    const found = node.id === id ? node : findChapter(node.children, id)
    if (found) return found
  }
  return null
}

export function wantsFocus(tabId: string): boolean {
  return wanted.has(tabId)
}

/** Ends the request; true when the author has not gone to another field since. */
export function takeFocus(tabId: string): boolean {
  if (!wanted.has(tabId)) return false
  const before = wanted.get(tabId)
  wanted.delete(tabId)
  const now = document.activeElement
  return now === null || now === document.body || now === before
}

/** The first chapter in reading order. */
export function firstChapter(tree: readonly NodeItem[]): NodeItem | null {
  for (const node of tree) {
    const found = node.hasContent ? node : firstChapter(node.children)
    if (found) return found
  }
  return null
}
