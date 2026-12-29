// The layout as it is kept in .luz-workspace.json (LW-089). Reading it back repairs the tree and
// leaves out the tabs whose chapter or export profile the project no longer has.
import type { NodeItem, ProjectManifest } from '../types/manifest'
import { allGroups, closeTab } from './ops'
import type { LayoutNode, WorkspaceTab } from './types'
import { validateLayout } from './validate'

type Known = Pick<ProjectManifest, 'tree' | 'exportProfiles'>

/** The titles of the chapters with text, by id. */
function chapterTitles(tree: readonly NodeItem[] | undefined, out = new Map<string, string>()): Map<string, string> {
  for (const n of tree ?? []) {
    if (n.hasContent) out.set(n.id, n.title)
    chapterTitles(n.children, out)
  }
  return out
}

function withTitles(node: LayoutNode, titles: ReadonlyMap<string, string>): LayoutNode {
  if (node.type === 'split') {
    return { ...node, first: withTitles(node.first, titles), second: withTitles(node.second, titles) }
  }
  const title = (t: WorkspaceTab) => (t.kind === 'node-editor' ? titles.get(t.targetId) : undefined) ?? t.title
  return { ...node, tabs: node.tabs.map((t) => ({ ...t, title: title(t) })) }
}

/**
 * The layout to show for a saved one, which may be any JSON. Tabs of an unknown kind, of a chapter
 * that is gone or of an export profile that is gone are dropped, and a group left empty by that
 * goes with them. Nothing usable gives one empty group. Chapter tabs get the chapter's title of now.
 */
export function restoreLayout(saved: unknown, project: Known): LayoutNode {
  const titles = chapterTitles(project.tree)
  const profiles = new Set((project.exportProfiles ?? []).map((p) => p.id))
  const gone = (t: WorkspaceTab) =>
    (t.kind === 'node-editor' && !titles.has(t.targetId)) || (t.kind === 'preamble-form' && !profiles.has(t.targetId))
  let root = validateLayout(saved)
  for (const group of allGroups(root)) {
    for (const tab of group.tabs) if (gone(tab)) root = closeTab(root, group.id, tab.id)
  }
  return withTitles(root, titles)
}

function mapIds(node: LayoutNode, id: (id: string) => string): LayoutNode {
  if (node.type === 'split') return { ...node, id: id(node.id), first: mapIds(node.first, id), second: mapIds(node.second, id) }
  return {
    ...node,
    id: id(node.id),
    tabs: node.tabs.map((t) => ({ ...t, id: id(t.id) })),
    activeTabId: node.activeTabId === null ? null : id(node.activeTabId),
  }
}

/** The layout of a companion window for the session file, where ids are unique across all windows. */
export function scopeIds(root: LayoutNode, windowId: string): LayoutNode {
  const scope = `${windowId}:`
  return mapIds(root, (id) => (id.startsWith(scope) ? id : scope + id))
}

/** The layout that scopeIds was given. The window works with these ids: new ones are made without the
 *  prefix, and must not equal one that has it. */
export function unscopeIds(root: LayoutNode, windowId: string): LayoutNode {
  return mapIds(root, (id) => unscopedId(id, windowId))
}

/** The id that scopeIds was given. */
export function unscopedId(id: string, windowId: string): string {
  return id.startsWith(`${windowId}:`) ? id.slice(windowId.length + 1) : id
}
