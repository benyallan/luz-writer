// Panes that follow each other (LW-097, 01-workspace §LAYOUT L1 syncGroupId): when the cursor enters
// a block or an anchor in one pane, the other panes of its sync group scroll there. Panes with the
// same chapter use the position, since most blocks have no anchor; others need an equal anchor.
import { onScopeDispose } from 'vue'
import { findGroup } from '../layout/ops'
import type { TextPlace } from '../editor/revealAnchor'
import { useLayoutStore } from '../stores/layout'

export interface SyncPlace extends TextPlace {
  /** The chapter. */
  nodeId: string
}

interface SyncMessage {
  syncGroupId: string
  sourceGroupId: string
  place: SyncPlace
}

const receivers = new Set<(message: SyncMessage) => void>()

function samePlace(a: SyncPlace, b: SyncPlace): boolean {
  return a.nodeId === b.nodeId ? a.pos === b.pos : a.anchorId !== null && a.anchorId === b.anchorId
}

export interface SyncGroup {
  /** The cursor of this pane is in `place`; sent once per place, and at most once per frame. */
  enter: (place: SyncPlace) => void
}

/** `show` scrolls the pane of the tab group `groupId` to a place, if its text has it. */
export function useSyncGroup(groupId: string, show: (place: SyncPlace) => void): SyncGroup {
  const layout = useLayoutStore()
  const syncGroupId = () => findGroup(layout.root, groupId)?.syncGroupId ?? null

  /** Where the sync group is now, sent or received by this pane. */
  let current: SyncPlace | null = null
  let next: SyncPlace | null = null
  let frame: number | undefined

  function send(): void {
    frame = undefined
    const to = syncGroupId()
    if (to === null || next === null || (current && samePlace(next, current))) return
    current = next
    for (const receive of [...receivers]) receive({ syncGroupId: to, sourceGroupId: groupId, place: next })
  }

  function receive(message: SyncMessage): void {
    if (message.sourceGroupId === groupId || message.syncGroupId !== syncGroupId()) return
    current = message.place
    show(message.place)
  }

  receivers.add(receive)
  onScopeDispose(() => {
    receivers.delete(receive)
    if (frame !== undefined) cancelAnimationFrame(frame)
  })

  return {
    enter: (place) => {
      next = place
      if (syncGroupId() !== null) frame ??= requestAnimationFrame(send)
    },
  }
}
