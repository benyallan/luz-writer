// Keyboard control of the panes (LW-089):
// - Ctrl+K, then Ctrl+Arrow: focus the pane on that side;
// - Ctrl+Tab: focus the next pane;
// - Ctrl+Shift+M: maximize the focused pane, or restore the layout.
// On macOS Cmd takes the place of Ctrl, except for Ctrl+Tab. While a pane is maximized, the pane
// that gets the focus takes its place.
import type { Editor } from '@tiptap/vue-3'
import { nextTick, onScopeDispose } from 'vue'
import { allGroups } from '../layout/ops'
import type { LayoutNode } from '../layout/types'
import { useLayoutStore } from '../stores/layout'

export type Side = 'left' | 'right' | 'up' | 'down'

const ARROWS: Readonly<Record<string, Side>> = {
  ArrowLeft: 'left',
  ArrowRight: 'right',
  ArrowUp: 'up',
  ArrowDown: 'down',
}

interface Box {
  id: string
  left: number
  top: number
  right: number
  bottom: number
}

/** Where each group is, in a workspace of 1 by 1. */
function boxes(node: LayoutNode, left = 0, top = 0, right = 1, bottom = 1): Box[] {
  if (node.type === 'tabGroup') return [{ id: node.id, left, top, right, bottom }]
  const share = node.sizes[0] / 100
  if (node.direction === 'horizontal') {
    const x = left + (right - left) * share
    return [...boxes(node.first, left, top, x, bottom), ...boxes(node.second, x, top, right, bottom)]
  }
  const y = top + (bottom - top) * share
  return [...boxes(node.first, left, top, right, y), ...boxes(node.second, left, y, right, bottom)]
}

/** The group next to `groupId` on `side`: of those that touch it, the one with the longest shared edge. */
export function neighbourGroupId(root: LayoutNode, groupId: string, side: Side): string | null {
  const all = boxes(root)
  const from = all.find((b) => b.id === groupId)
  if (!from) return null
  const horizontal = side === 'left' || side === 'right'
  const gap = (b: Box): number => {
    if (side === 'left') return from.left - b.right
    if (side === 'right') return b.left - from.right
    if (side === 'up') return from.top - b.bottom
    return b.top - from.bottom
  }
  const shared = (b: Box): number =>
    horizontal
      ? Math.min(from.bottom, b.bottom) - Math.max(from.top, b.top)
      : Math.min(from.right, b.right) - Math.max(from.left, b.left)
  let best: string | null = null
  let longest = 1e-9
  for (const b of all) {
    if (b.id === groupId || Math.abs(gap(b)) > 1e-9 || shared(b) <= longest) continue
    best = b.id
    longest = shared(b)
  }
  return best
}

/** How long the focus waits for the text of a pane that is still loading. */
const TEXT_WAIT_MS = 5000

/** Ends the wait of the last focusContent. */
let stopWaiting = (): void => {}

/**
 * Puts the keyboard focus in a group: in its text, where the cursor was, else on its active tab. The
 * text of a pane that was just mounted comes later: it then gets the focus, unless the author has
 * gone elsewhere (LW-330).
 */
function focusContent(groupId: string): void {
  stopWaiting()
  const group = [...document.querySelectorAll<HTMLElement>('[data-group-id]')].find((el) => el.dataset.groupId === groupId)
  if (!group || focusText(group)) return
  const tab = group.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]')
  tab?.focus()
  const observer = new MutationObserver(() => {
    const now = document.activeElement
    if ((now !== tab && now !== null && now !== document.body) || focusText(group)) stopWaiting()
  })
  const timer = setTimeout(() => stopWaiting(), TEXT_WAIT_MS)
  stopWaiting = () => {
    observer.disconnect()
    clearTimeout(timer)
  }
  observer.observe(group, { childList: true, subtree: true })
}

/** False when the group shows no text (yet). */
function focusText(group: HTMLElement): boolean {
  const text = group.querySelector<HTMLElement & { editor?: Editor }>('[role="tabpanel"] [contenteditable="true"]')
  if (!text) return false
  const view = text.editor?.view
  if (view) {
    view.focus() // text.focus() would lose the place of the cursor
    view.dispatch(view.state.tr.scrollIntoView())
  } else {
    text.focus()
  }
  return true
}

/** Installs the shortcuts on the window for as long as the scope lives; they work while `enabled()`. */
export function useLayoutShortcuts(enabled: () => boolean): void {
  const layout = useLayoutStore()
  const mac = navigator.platform.startsWith('Mac')
  /** Ctrl+K was pressed, and the next key decides. */
  let chord = false

  function go(groupId: string | null): void {
    if (groupId === null) return
    layout.focus(groupId)
    if (layout.maximizedGroupId !== null) layout.maximizedGroupId = groupId
    void nextTick(() => focusContent(groupId))
  }

  function onKeydown(e: KeyboardEvent): void {
    if (['Control', 'Meta', 'Shift', 'Alt'].includes(e.key)) return
    const second = chord
    chord = false
    if (!enabled() || e.altKey) return
    // A dialog keeps the focus until it is answered.
    if (e.target instanceof Element && e.target.closest('[role="dialog"], [role="alertdialog"]')) return

    const mod = mac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey
    const side = ARROWS[e.key]
    if (second && mod && !e.shiftKey && side) {
      go(neighbourGroupId(layout.root, layout.focusedGroupId, side))
    } else if (mod && !e.shiftKey && e.key.toLowerCase() === 'k') {
      chord = true
    } else if (mod && e.shiftKey && e.key.toLowerCase() === 'm') {
      if (!e.repeat) {
        layout.toggleMaximize()
        const id = layout.focusedGroupId
        void nextTick(() => focusContent(id))
      }
    } else if (e.ctrlKey && !e.metaKey && !e.shiftKey && e.key === 'Tab') {
      if (allGroups(layout.root).length > 1) {
        layout.focusNext()
        go(layout.focusedGroupId)
      }
    } else {
      return
    }
    e.preventDefault()
    e.stopPropagation()
  }

  // Before the editor and the tree, which have uses of their own for the arrows and Tab.
  window.addEventListener('keydown', onKeydown, true)
  onScopeDispose(() => {
    window.removeEventListener('keydown', onKeydown, true)
    stopWaiting()
  })
}
