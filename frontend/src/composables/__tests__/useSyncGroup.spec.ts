import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope, type EffectScope } from 'vue'
import type { LayoutNode } from '../../layout/types'
import { useLayoutStore } from '../../stores/layout'
import { useSyncGroup, type SyncGroup, type SyncPlace } from '../useSyncGroup'

const leaf = (id: string, syncGroupId: string | null): LayoutNode => ({ type: 'tabGroup', id, tabs: [], activeTabId: null, syncGroupId })
const split = (id: string, first: LayoutNode, second: LayoutNode): LayoutNode => ({ type: 'split', id, direction: 'horizontal', sizes: [50, 50], first, second })

describe('useSyncGroup (LW-097)', () => {
  let shown: string[]
  let scopes: Record<string, EffectScope>
  let panes: Record<string, SyncGroup>
  let frames: Map<number, () => void>

  function runFrame(): void {
    const due = [...frames.values()]
    frames.clear()
    due.forEach((f) => f())
  }
  /** A chapter for each pane, so only anchors count. */
  const at = (pane: string, anchorId: string | null, pos = 1): SyncPlace => ({ nodeId: `n-${pane}`, anchorId, pos })
  function enter(pane: string, anchorId: string | null, pos?: number): string[] {
    shown = []
    panes[pane]!.enter(at(pane, anchorId, pos))
    runFrame()
    return shown
  }

  beforeEach(() => {
    setActivePinia(createPinia())
    let id = 0
    frames = new Map()
    vi.stubGlobal('requestAnimationFrame', (f: () => void) => { frames.set(++id, f); return id })
    vi.stubGlobal('cancelAnimationFrame', (n: number) => frames.delete(n))
    // a and b are in sync group A, c is in B, and d and e in none.
    useLayoutStore().setRoot(split('s1', split('s2', leaf('a', 'A'), leaf('b', 'A')), split('s3', leaf('c', 'B'), split('s4', leaf('d', null), leaf('e', null)))))
    shown = []
    scopes = {}
    panes = {}
    for (const pane of ['a', 'b', 'c', 'd', 'e']) {
      scopes[pane] = effectScope()
      panes[pane] = scopes[pane].run(() => useSyncGroup(pane, (place) => shown.push(`${pane}:${place.anchorId}`)))!
    }
  })
  afterEach(() => {
    Object.values(scopes).forEach((s) => s.stop())
    vi.unstubAllGlobals()
  })

  it('shows the anchor in the other panes of the same sync group only', () => {
    expect(enter('a', 'x')).toEqual(['b:x'])
    expect(enter('c', 'x')).toEqual([])
    expect(enter('d', 'x')).toEqual([])
    expect(frames.size).toBe(0)
  })

  it('sends one message per frame, with the last anchor', () => {
    panes.a!.enter(at('a', 'x'))
    panes.a!.enter(at('a', 'y', 2))
    panes.a!.enter(at('a', 'z', 3))
    expect(frames.size).toBe(1)
    expect(shown).toEqual([])
    runFrame()
    expect(shown).toEqual(['b:z'])
  })

  it('sends a place again only when the panes were elsewhere meanwhile', () => {
    enter('a', 'x', 1)
    expect(enter('a', 'x', 1)).toEqual([])
    expect(enter('b', 'x', 9)).toEqual([]) // another chapter, the same anchor
    expect(enter('b', 'y', 1)).toEqual(['a:y'])
    expect(enter('a', 'x', 1)).toEqual(['b:x'])
    expect(enter('a', null, 2)).toEqual(['b:null'])
    expect(enter('b', null, 2)).toEqual(['a:null']) // no anchor says nothing about another chapter
  })

  it('in the same chapter the position counts, with or without an anchor', () => {
    const go = (pane: string, anchorId: string | null, pos: number) => {
      shown = []
      panes[pane]!.enter({ nodeId: 'n', anchorId, pos })
      runFrame()
      return shown.length
    }
    expect(go('a', null, 1)).toBe(1)
    expect(go('a', null, 5)).toBe(1)
    expect(go('b', null, 5)).toBe(0)
    expect(go('a', 'x', 8)).toBe(1)
    expect(go('a', 'x', 12)).toBe(1) // another block inside the one with the anchor
  })

  it('follows the layout, and ends with its scope', () => {
    useLayoutStore().setSyncGroup('c', 'A')
    expect(enter('a', 'x')).toEqual(['b:x', 'c:x'])
    useLayoutStore().setSyncGroup('b', null)
    scopes.c!.stop()
    expect(enter('a', 'y', 2)).toEqual([])
    panes.a!.enter(at('a', 'z', 3))
    scopes.a!.stop()
    expect(frames.size).toBe(0)
  })
})
