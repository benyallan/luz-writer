import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope, nextTick, type EffectScope } from 'vue'
import type { LayoutNode } from '../../layout/types'
import { useLayoutStore } from '../../stores/layout'
import { neighbourGroupId, useLayoutShortcuts, type Side } from '../useLayoutShortcuts'

const leaf = (id: string): LayoutNode => ({
  type: 'tabGroup', id, tabs: [{ id: `tab-${id}`, kind: 'node-editor', targetId: id, title: id, pinned: false }], activeTabId: `tab-${id}`, syncGroupId: null,
})
const split = (id: string, direction: 'horizontal' | 'vertical', size: number, first: LayoutNode, second: LayoutNode): LayoutNode => ({
  type: 'split', id, direction, sizes: [size, 100 - size], first, second,
})
// a | b
//   |---
//   | c     (b is 30 %, c is 70 % of the height)
const root = split('s1', 'horizontal', 50, leaf('a'), split('s2', 'vertical', 30, leaf('b'), leaf('c')))

describe('neighbourGroupId (LW-089)', () => {
  it.each<[string, Side, string | null]>([
    ['a', 'right', 'c'],
    ['a', 'left', null],
    ['a', 'up', null],
    ['b', 'left', 'a'],
    ['b', 'down', 'c'],
    ['b', 'up', null],
    ['c', 'up', 'b'],
    ['c', 'left', 'a'],
    ['c', 'right', null],
    ['nope', 'left', null],
  ])('from %s to the %s: %s', (from, side, want) => {
    expect(neighbourGroupId(root, from, side)).toBe(want)
  })

  it('takes the longest shared edge, whichever comes first', () => {
    const tall = split('s1', 'horizontal', 50, leaf('a'), split('s2', 'vertical', 70, leaf('b'), leaf('c')))
    expect(neighbourGroupId(tall, 'a', 'right')).toBe('b')
  })

  it('takes only a group that touches it', () => {
    const row = split('s1', 'horizontal', 33.33, leaf('a'), split('s2', 'horizontal', 50, leaf('b'), leaf('c')))
    expect(neighbourGroupId(row, 'a', 'right')).toBe('b')
    expect(neighbourGroupId(row, 'c', 'left')).toBe('b')
  })
})

describe('useLayoutShortcuts (LW-089)', () => {
  let scope: EffectScope
  let enabled: boolean

  beforeEach(() => {
    setActivePinia(createPinia())
    enabled = true
    useLayoutStore().setRoot(root)
    useLayoutStore().focus('a')
    scope = effectScope()
    scope.run(() => useLayoutShortcuts(() => enabled))
  })
  afterEach(() => {
    scope.stop()
    vi.restoreAllMocks()
    document.body.innerHTML = ''
  })

  /** Presses a key; true when a shortcut took it. */
  function press(key: string, init: KeyboardEventInit = {}, target: EventTarget = document.body): boolean {
    return !target.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...init }))
  }
  const ctrl = { ctrlKey: true }

  it('Ctrl+K, then Ctrl+Arrow, focuses the pane on that side', () => {
    const layout = useLayoutStore()
    expect(press('k', ctrl)).toBe(true)
    press('Control', ctrl)
    expect(press('ArrowRight', ctrl)).toBe(true)
    expect(layout.focusedGroupId).toBe('c')
    press('k', ctrl)
    press('ArrowRight', ctrl) // nothing there
    expect(layout.focusedGroupId).toBe('c')
  })

  it('Ctrl+Arrow alone, or after another key, stays with the editor', () => {
    expect(press('ArrowRight', ctrl)).toBe(false)
    press('k', ctrl)
    expect(press('x')).toBe(false)
    expect(press('ArrowRight', ctrl)).toBe(false)
    press('k', ctrl)
    expect(press('ArrowRight')).toBe(false)
    expect(useLayoutStore().focusedGroupId).toBe('a')
  })

  it('leaves keys with Alt alone, and keeps its own from the editor', () => {
    const seen: string[] = []
    const listen = (e: Event) => seen.push((e as KeyboardEvent).key)
    document.body.addEventListener('keydown', listen)
    try {
      expect(press('M', { ctrlKey: true, shiftKey: true, altKey: true })).toBe(false)
      expect(press('M', { ctrlKey: true, shiftKey: true })).toBe(true)
      expect(press('Tab', { ctrlKey: true, altKey: true })).toBe(false)
      expect(press('Tab', ctrl)).toBe(true)
    } finally {
      document.body.removeEventListener('keydown', listen)
    }
    expect(seen).toEqual(['M', 'Tab']) // only those with Alt
  })

  it('Ctrl+Tab goes through the panes', () => {
    const seen: string[] = []
    for (let i = 0; i < 3; i++) {
      expect(press('Tab', ctrl)).toBe(true)
      seen.push(useLayoutStore().focusedGroupId)
    }
    expect(seen).toEqual(['b', 'c', 'a'])
    expect(press('Tab')).toBe(false)
  })

  it('Ctrl+Shift+M maximizes and restores, and a maximized pane gives its place to the one focused', () => {
    const layout = useLayoutStore()
    press('M', { ctrlKey: true, shiftKey: true })
    expect(layout.maximizedGroupId).toBe('a')
    press('M', { ctrlKey: true, shiftKey: true, repeat: true })
    expect(layout.maximizedGroupId).toBe('a')
    press('k', ctrl)
    press('ArrowRight', ctrl)
    expect(layout.maximizedGroupId).toBe('c')
    press('Tab', ctrl)
    expect(layout.maximizedGroupId).toBe('a')
    press('M', { ctrlKey: true, shiftKey: true })
    expect(layout.maximizedGroupId).toBeNull()
  })

  it('puts the keyboard focus in the text of the pane, or on its tab', async () => {
    document.body.innerHTML = `
      <section data-group-id="b"><div role="tab" tabindex="0" aria-selected="false"></div><div role="tab" tabindex="0" aria-selected="true" id="tab"></div></section>
      <section data-group-id="c"><div role="tab" tabindex="0" aria-selected="true"></div><div role="tabpanel"><div contenteditable="true" tabindex="0" id="text"></div></div></section>`
    press('Tab', ctrl)
    await nextTick()
    expect(document.activeElement?.id).toBe('tab')
    press('Tab', ctrl)
    await nextTick()
    expect(document.activeElement?.id).toBe('text')
  })

  describe('a pane whose text comes later (LW-330)', () => {
    const el = (id: string) => document.getElementById(id)!
    const show = async (id: string) => {
      el('panel').innerHTML = `<div contenteditable="true" tabindex="0" id="${id}"></div>`
      await nextTick()
    }
    beforeEach(async () => {
      document.body.innerHTML = `<input id="other">
        <section data-group-id="b"><div role="tab" tabindex="0" aria-selected="true" id="tab"></div><div role="tabpanel" id="panel"></div></section>`
      press('Tab', ctrl)
      await nextTick()
      expect(document.activeElement).toBe(el('tab'))
    })

    it('gives it the focus when it is there, once', async () => {
      await show('text')
      expect(document.activeElement).toBe(el('text'))
      el('tab').focus()
      await show('again')
      expect(document.activeElement).toBe(el('tab'))
    })

    it('leaves the focus where the author put it meanwhile', async () => {
      el('other').focus()
      await show('text')
      expect(document.activeElement).toBe(el('other'))
      el('tab').focus()
      await show('again')
      expect(document.activeElement).toBe(el('tab'))
    })

    it('ends the wait with its scope', async () => {
      scope.stop()
      await show('text')
      expect(document.activeElement).toBe(el('tab'))
    })
  })

  it('does nothing while it is not enabled, in a dialog, or after its scope ended', () => {
    document.body.innerHTML = '<div role="alertdialog"><button></button></div>'
    expect(press('Tab', ctrl, document.querySelector('button')!)).toBe(false)
    enabled = false
    expect(press('Tab', ctrl)).toBe(false)
    enabled = true
    scope.stop()
    expect(press('Tab', ctrl)).toBe(false)
    expect(useLayoutStore().focusedGroupId).toBe('a')
  })

  it('uses Cmd on macOS, where Ctrl+K belongs to the text', () => {
    scope.stop()
    vi.spyOn(navigator, 'platform', 'get').mockReturnValue('MacIntel')
    scope = effectScope()
    scope.run(() => useLayoutShortcuts(() => true))
    expect(press('k', ctrl)).toBe(false)
    expect(press('k', { metaKey: true })).toBe(true)
    expect(press('ArrowRight', { metaKey: true })).toBe(true)
    expect(press('Tab', ctrl)).toBe(true)
  })
})
