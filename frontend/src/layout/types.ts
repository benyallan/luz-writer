// Layout tree types — contract: luz-context/references/01-workspace.min.md §LAYOUT L1.
// Persisted inside .luz-workspace.json (I-WS-02); the JSON shape is discriminated by `type`.

export type LayoutNode = SplitPaneNode | TabGroupNode

export interface SplitPaneNode {
  type: 'split'
  id: string
  /** horizontal = side-by-side, vertical = stacked. */
  direction: 'horizontal' | 'vertical'
  /** Percentages of the two children; always sum to 100. */
  sizes: [number, number]
  first: LayoutNode
  second: LayoutNode
}

export interface TabGroupNode {
  type: 'tabGroup'
  id: string
  tabs: WorkspaceTab[]
  activeTabId: string | null
  syncGroupId: string | null
}

export interface WorkspaceTab {
  id: string
  kind: 'node-editor' | 'preamble-form' | 'export-profiles' | 'plugin-panel'
  targetId: string
  title: string
  pinned: boolean
}
