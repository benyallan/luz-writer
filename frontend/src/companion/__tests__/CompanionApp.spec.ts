import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia } from 'pinia'
import type { LayoutNode } from '../../layout/types'

const ID = 'w1'
const node = (id: string) => ({ id, title: `Chapter ${id}`, slug: id, hasContent: true, excludeFromDefaultBuild: false, children: [] })
const group = (id: string, targetId: string): LayoutNode => ({
  type: 'tabGroup', id, tabs: [{ id: `${id}-tab`, kind: 'node-editor', targetId, title: targetId, pinned: false }], activeTabId: `${id}-tab`, syncGroupId: null,
})

/** The server end of the page's WebSocket. */
class Socket {
  static last: Socket
  static made: string[] = []
  readyState = 0
  frames: { type: string, reason?: string }[] = []
  onopen: (() => void) | null = null
  onmessage: ((ev: { data: string }) => void) | null = null
  onclose: ((ev: { code: number }) => void) | null = null
  onerror = null
  constructor(url: string) {
    Socket.last = this
    Socket.made.push(url)
    queueMicrotask(() => this.accept())
  }
  accept(): void {
    if (refuse) return this.drop(1006)
    this.readyState = 1
    this.onopen?.()
  }
  send(data: string): void {
    const m = JSON.parse(data) as { type: string, id: number, method: string, args: unknown[] }
    if (m.type !== 'call') return void this.frames.push(m)
    void Promise.resolve().then(() => answer(m.method.split('.')[1]!, m.args)).then(
      (result) => this.receive({ type: 'result', id: m.id, result }),
      (error: unknown) => this.receive({ type: 'error', id: m.id, error }),
    )
  }
  close(): void {}
  receive(m: unknown): void {
    if (this.readyState === 1) this.onmessage?.({ data: JSON.stringify(m) })
  }
  drop(code: number): void {
    this.readyState = 3
    this.onclose?.({ code })
  }
}

let refuse: boolean
let calls: string[]
let saveError: unknown
let saved: { companionWindows: { windowId: string, layout: LayoutNode, geometry: { width: number } }[] } | null
let stored: LayoutNode
let wrapper: VueWrapper
let documents: ReturnType<typeof import('../../stores/documents')['useDocumentsStore']>

function answer(name: string, args: unknown[]): unknown {
  calls.push(name)
  switch (name) {
    case 'GetActiveProject': return { projectId: 'p', title: 'Book', tree: [node('c1'), node('c2')], compositions: [], exportProfiles: [] }
    case 'LoadWorkspaceSession':
      return { schemaVersion: '1.0.0', layout: group('main', 'c1'), companionWindows: [{ windowId: ID, layout: stored, geometry: { x: 0, y: 0, width: 1, height: 1 } }] }
    case 'SaveWorkspaceSession':
      expect(args[0]).toBe('p')
      saved = args[1] as typeof saved
      return void (stored = saved!.companionWindows[0]!.layout)
    case 'LoadNodeDocument': return { document: { nodeId: args[0], doc: { type: 'doc', content: [{ type: 'paragraph' }] } }, revision: 1 }
    case 'SaveNodeDocument':
      if (typeof saveError === 'string') return new Promise(() => {})
      if (saveError) throw saveError
      return 2
    case 'CloseCompanionWindow': return null
    default: throw { code: 'ERR_INTERNAL', message: `unexpected call ${name}` }
  }
}

beforeEach(async () => {
  refuse = false
  calls = []
  saveError = null
  saved = null
  stored = group(`${ID}:g`, 'c2')
  Socket.made = []
  vi.stubGlobal('WebSocket', Socket)
  vi.stubGlobal('close', vi.fn())
  vi.spyOn(console, 'debug').mockImplementation(() => {})
  sessionStorage.clear()
  history.replaceState(null, '', `/?companion=true&windowId=${ID}&token=secret`)
  await load()
})

/** Loads the page. */
async function load(): Promise<void> {
  vi.resetModules() // the window id is read once, when the bridge is loaded
  const { rootComponent } = await import('../bootstrap')
  documents = undefined as never
  wrapper = mount(rootComponent(location.search), { attachTo: document.body, global: { plugins: [createPinia()] } })
  documents = (await import('../../stores/documents')).useDocumentsStore()
  await flushPromises()
}

afterEach(() => {
  wrapper.unmount()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  history.replaceState(null, '', '/')
})

const type = () => documents.update('c2', { type: 'doc', content: [] }, 'me')
const notice = () => wrapper.find('[data-testid="luz-companion-notice"]')
const isInert = () => wrapper.find('[data-testid="luz-shell"]').attributes('inert') !== undefined
const askToClose = async () => {
  Socket.last.receive({ type: 'close-request' })
  await flushPromises()
  return Socket.last.frames.at(-1)
}

describe('CompanionApp (LW-104)', () => {
  it('shows its own layout through the WebSocket, and nothing that belongs to the main window', () => {
    expect(Socket.made).toEqual([`ws://${location.host}/ws?windowId=${ID}&token=secret`])
    expect(wrapper.findAll('[data-testid="luz-tab"]').map((t) => t.text())).toEqual(['Chapter c2 ×'])
    expect(document.title).toBe('Book – Luz Writer')
    for (const id of ['luz-open-project', 'luz-close-project', 'luz-sidebar', 'luz-theme-select']) {
      expect(wrapper.find(`[data-testid="${id}"]`).exists()).toBe(false)
    }
  })

  it('connects with the token of its address once, and then with its own, also after a reload', async () => {
    Socket.last.receive({ type: 'token', token: 'own+1' })
    expect(location.search).toBe(`?companion=true&windowId=${ID}`)
    vi.useFakeTimers()
    Socket.last.drop(1006)
    await vi.advanceTimersByTimeAsync(100)
    vi.useRealTimers()
    wrapper.unmount()
    await load()
    // The address from the history of the browser.
    wrapper.unmount()
    history.replaceState(null, '', `/?companion=true&windowId=${ID}&token=secret`)
    await load()
    const own = `ws://${location.host}/ws?windowId=${ID}&token=own%2B1`
    expect(Socket.made.slice(1)).toEqual([own, own, own])
    expect(wrapper.findAll('[data-testid="luz-tab"]')).toHaveLength(1)
  })

  it('writes where it is on the screen, as the main window does not know', () => {
    expect(saved?.companionWindows[0]).toMatchObject({ windowId: ID, geometry: { width: window.outerWidth, height: window.outerHeight } })
    expect(window.outerWidth).toBeGreaterThan(1)
  })

  it('has no menu item to move a tab to yet another window', async () => {
    await wrapper.get('[data-testid="luz-tab"]').trigger('contextmenu')
    await flushPromises()
    expect(document.querySelector('[data-action="pin"]')).not.toBeNull()
    expect(document.querySelector('[data-action="pop-out"]')).toBeNull()
  })

  it('saves its text and its layout, and then agrees to close', async () => {
    type()
    const { useLayoutStore } = await import('../../stores/layout')
    useLayoutStore().togglePin('g', 'g-tab')
    expect(await askToClose()).toEqual({ type: 'close-ready' })
    expect(calls).toContain('SaveNodeDocument')
    expect(saved?.companionWindows[0]).toMatchObject({ layout: { id: `${ID}:g`, tabs: [{ id: `${ID}:g-tab`, pinned: true }] } })
    expect(isInert()).toBe(true)
    Socket.last.drop(1001)
    await flushPromises()
    expect(notice().text()).toContain('This window is closed')
    expect(wrapper.find('[data-testid="luz-shell"]').exists()).toBe(false)
    expect(Socket.made).toHaveLength(1)
  })

  it('saves only ids that are unique, also when a pane is split again after a reload', async () => {
    const split = async () => {
      const { useLayoutStore } = await import('../../stores/layout')
      const { allGroups } = await import('../../layout/ops')
      const layout = useLayoutStore()
      const from = allGroups(layout.root)[0]!
      layout.split(from.id, 'horizontal', from.tabs[0]!.id, 'duplicate')
      await askToClose()
      return [...JSON.stringify(stored).matchAll(/"id":"([^"]*)"/g)].map((m) => m[1]!)
    }
    await split()
    wrapper.unmount()
    await load()
    const ids = await split()
    expect(ids).toHaveLength(8) // 2 splits, 3 groups and 3 tabs
    expect(new Set(ids).size).toBe(ids.length)
    expect(ids.every((id) => id.startsWith(`${ID}:`) && !id.startsWith(`${ID}:${ID}:`))).toBe(true)
  })

  // internal/domain/workspace/session_test.go validates the file.
  it('can have the same ids as the main window, which do not meet in the session file', async () => {
    const { DEFAULT_GROUP_ID, useLayoutStore } = await import('../../stores/layout')
    const layout = useLayoutStore()
    layout.setRoot(group(DEFAULT_GROUP_ID, 'c1'))
    layout.split(DEFAULT_GROUP_ID, 'horizontal', `${DEFAULT_GROUP_ID}-tab`, 'duplicate')
    await askToClose()
    const path = resolve(import.meta.dirname, '../../../../internal/domain/workspace/testdata/session_companion.json')
    // The main window makes its ids in the same way.
    expect({ ...saved, layout: layout.root }).toEqual(JSON.parse(readFileSync(path, 'utf8')))
  })

  it('is inert behind a dialog, which is inert itself while the window is', async () => {
    const { openModals, modalsCovered } = await import('../../lifecycle/modals')
    expect([isInert(), modalsCovered.value]).toEqual([false, false])
    openModals.value += 1
    await flushPromises()
    expect([isInert(), modalsCovered.value]).toEqual([true, false])
    await askToClose()
    expect([isInert(), modalsCovered.value]).toEqual([true, true])
    openModals.value -= 1
  })

  it('stays open with text that cannot be saved, and says which', async () => {
    saveError = { code: 'ERR_INTERNAL', message: 'disk full' }
    type()
    expect(await askToClose()).toEqual({ type: 'close-held', reason: '“Chapter c2” is not saved in a detached window: disk full.' })
    expect(isInert()).toBe(false)
  })

  it('answers in time when a save does not end', async () => {
    vi.useFakeTimers()
    saveError = 'none, it never ends'
    type()
    Socket.last.receive({ type: 'close-request' })
    await vi.advanceTimersByTimeAsync(1999)
    expect(Socket.last.frames.at(-1)).toMatchObject({ type: 'close-held' })
  })

  it('connects again after a lost connection, loads what it missed and saves what was typed', async () => {
    vi.useFakeTimers()
    calls = []
    Socket.last.drop(1006)
    type()
    await vi.advanceTimersByTimeAsync(0)
    expect(notice().text()).toContain('again')
    expect(isInert()).toBe(true)
    await vi.advanceTimersByTimeAsync(2000)
    expect(Socket.made).toHaveLength(2)
    expect(notice().exists()).toBe(false)
    expect(calls).toContain('GetActiveProject')
    expect(calls).toContain('SaveNodeDocument')
    expect(documents.unsaved()).toEqual([])
  })

  it('gives up within the time that the server waits, and leaves unsaved text on screen', async () => {
    vi.useFakeTimers()
    refuse = true
    type()
    Socket.last.drop(1006)
    await vi.advanceTimersByTimeAsync(9999)
    expect(notice().text()).toContain('“Chapter c2” could not be saved')
    expect(isInert()).toBe(false)
    expect(window.dispatchEvent(new Event('beforeunload', { cancelable: true }))).toBe(false) // it asks
    const tries = Socket.made.length
    await vi.advanceTimersByTimeAsync(60_000)
    expect(Socket.made).toHaveLength(tries)
  })

  it.each([1001, 1008])('does not come back after close code %d', async (code) => {
    vi.useFakeTimers()
    Socket.last.drop(code)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(Socket.made).toHaveLength(1)
    expect(notice().text()).toContain('This window is closed')
  })

  it('asks before the page is left with unsaved text, and saves when it loses the focus', async () => {
    const leave = () => !window.dispatchEvent(new Event('beforeunload', { cancelable: true }))
    expect(leave()).toBe(false)
    type()
    expect(leave()).toBe(true)
    await flushPromises()
    type()
    calls = []
    window.dispatchEvent(new Event('blur'))
    await flushPromises()
    expect(calls).toContain('SaveNodeDocument')
    expect(leave()).toBe(false)
  })

  it('its button asks Go to close the window', async () => {
    await wrapper.get('[data-testid="luz-return-tabs"]').trigger('click')
    await flushPromises()
    expect(calls).toContain('CloseCompanionWindow')
  })
})
