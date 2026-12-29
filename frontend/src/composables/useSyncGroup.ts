// Panes that follow each other (LW-097, 01-workspace §LAYOUT L1 syncGroupId): when the cursor enters
// an anchor in one pane, the other panes of its sync group scroll to the same anchor.
import { onScopeDispose } from 'vue'
import { findGroup } from '../layout/ops'
import { useLayoutStore } from '../stores/layout'

interface AnchorMessage {
  syncGroupId: string
  anchorId: string
  sourceGroupId: string
}

const receivers = new Set<(message: AnchorMessage) => void>()

export interface SyncGroup {
  /** The cursor of this pane is in `anchorId`; sent once per anchor, and at most once per frame. */
  enter: (anchorId: string | null) => void
}

/** `show` scrolls the pane of the tab group `groupId` to an anchor, if its text has it. */
export function useSyncGroup(groupId: string, show: (anchorId: string) => void): SyncGroup {
  const layout = useLayoutStore()
  const syncGroupId = () => findGroup(layout.root, groupId)?.syncGroupId ?? null

  /** Where the sync group is now, sent or received by this pane. */
  let current: string | null = null
  let next: string | null = null
  let frame: number | undefined

  function send(): void {
    frame = undefined
    const to = syncGroupId()
    if (to === null || next === null || next === current) return
    current = next
    for (const receive of [...receivers]) receive({ syncGroupId: to, anchorId: next, sourceGroupId: groupId })
  }

  function receive(message: AnchorMessage): void {
    if (message.sourceGroupId === groupId || message.syncGroupId !== syncGroupId()) return
    current = message.anchorId
    show(message.anchorId)
  }

  receivers.add(receive)
  onScopeDispose(() => {
    receivers.delete(receive)
    if (frame !== undefined) cancelAnimationFrame(frame)
  })

  return {
    enter: (anchorId) => {
      next = anchorId
      if (syncGroupId() !== null) frame ??= requestAnimationFrame(send)
    },
  }
}
