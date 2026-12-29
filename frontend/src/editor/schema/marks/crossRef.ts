import { Mark, mergeAttributes } from '@tiptap/core'
import { Plugin, PluginKey } from '@tiptap/pm/state'
import { markAtModClick, recordPress } from './markAtClick'

/** crossRef.displayMode values (02-ast.min.md §INLINE MARKS). */
export const CROSS_REF_DISPLAY_MODES = [
  'selection',
  'target-title',
  'page-number',
  'section-number',
] as const
export type CrossRefDisplayMode = (typeof CROSS_REF_DISPLAY_MODES)[number]

/** What a Ctrl/Cmd+Click on a crossRef asks the host to open. */
export interface CrossRefNavigation {
  nodeId: string
  anchorId: string
}

export interface CrossRefOptions {
  /**
   * Called on Ctrl/Cmd+Click on a crossRef. The editor does not navigate by
   * itself: the host (the node editor tab) opens the node and scrolls to the
   * anchor. No callback means the click only places the cursor.
   */
  onNavigate: ((target: CrossRefNavigation) => void) | null
}

function isDisplayMode(v: unknown): v is CrossRefDisplayMode {
  return typeof v === 'string' && (CROSS_REF_DISPLAY_MODES as readonly string[]).includes(v)
}

/**
 * crossRef{targetNodeId, targetAnchorId, displayMode}: a reference to an anchor
 * of any node of the project. It is not inclusive: typing right after it does
 * not extend the reference.
 */
export const CrossRef = Mark.create<CrossRefOptions>({
  name: 'crossRef',
  inclusive: false,

  addOptions() {
    return { onNavigate: null }
  },

  addAttributes() {
    return {
      targetNodeId: {
        default: null,
        parseHTML: (el) => el.getAttribute('data-target-node-id'),
        renderHTML: (a) =>
          typeof a.targetNodeId === 'string' ? { 'data-target-node-id': a.targetNodeId } : {},
      },
      targetAnchorId: {
        default: null,
        parseHTML: (el) => el.getAttribute('data-target-anchor-id'),
        renderHTML: (a) =>
          typeof a.targetAnchorId === 'string' ? { 'data-target-anchor-id': a.targetAnchorId } : {},
      },
      displayMode: {
        default: 'selection' satisfies CrossRefDisplayMode,
        parseHTML: (el) => {
          const v = el.getAttribute('data-display-mode')
          return isDisplayMode(v) ? v : 'selection'
        },
        renderHTML: (a) =>
          typeof a.displayMode === 'string' ? { 'data-display-mode': a.displayMode } : {},
      },
    }
  },

  parseHTML() {
    return [{ tag: 'span[data-type="cross-ref"]' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['span', mergeAttributes({ 'data-type': 'cross-ref' }, HTMLAttributes), 0]
  },

  addProseMirrorPlugins() {
    const options = this.options
    return [
      new Plugin({
        key: new PluginKey('crossRefNavigate'),
        props: {
          handleDOMEvents: {
            pointerdown: recordPress,
            click(view, event) {
              if (!options.onNavigate) return false
              const mark = markAtModClick(view, event, 'crossRef', '[data-type="cross-ref"]')
              if (!mark) return false
              const { targetNodeId, targetAnchorId } = mark.attrs as Record<string, unknown>
              if (typeof targetNodeId !== 'string' || typeof targetAnchorId !== 'string') return false
              event.preventDefault()
              options.onNavigate({ nodeId: targetNodeId, anchorId: targetAnchorId })
              return true
            },
          },
        },
      }),
    ]
  },
})
