import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia } from 'pinia'
import App from '../../App.vue'
import { setTransport } from '../../bridge'
import { allGroups } from '../../layout/ops'
import type { LayoutNode, WorkspaceTab } from '../../layout/types'
import { useDocumentsStore } from '../../stores/documents'
import { useLayoutStore } from '../../stores/layout'
import { useWorkspaceStore } from '../../stores/workspace'
import { usePopOut } from '../usePopOut'

interface Entry { windowId: string, layout: LayoutNode, geometry: object }
interface Session { schemaVersion: string, layout: LayoutNode, companionWindows: Entry[] }

const tab = (id: string, targetId: string): WorkspaceTab => ({ id, kind: 'node-editor', targetId, title: targetId, pinned: false })
const group = (id: string, ...tabs: WorkspaceTab[]): LayoutNode => ({ type: 'tabGroup', id, tabs, activeTabId: tabs[0]?.id ?? null, syncGroupId: null })
const chapter = (id: string) => ({ id, title: id, slug: id, hasContent: true, excludeFromDefaultBuild: false, children: [] })
const manifest = { projectId: 'p1', title: 'Book', tree: ['c1', 'c2', 'c3'].map(chapter), compositions: [], exportProfiles: [] }

/** Go: the session file, the windows, and the calls it got. */
let file: Session
let calls: string[]
let closeAnswer: Record<string, () => unknown>
let failing: Record<string, unknown>
let opened: string[]
let runtimeEvents: Map<string, () => void>
let emitted: string[]
let topics: Map<string, (p: unknown) => void>
let nextWindow: number
let waitToOpen: Promise<void> | undefined
let seq: number
let wrapper: VueWrapper

beforeEach(async () => {
  file = { schemaVersion: '1.0.0', layout: group('main', tab('t1', 'c1'), tab('t2', 'c2')), companionWindows: [] }
  calls = []
  closeAnswer = {}
  failing = {}
  opened = []
  runtimeEvents = new Map()
  emitted = []
  topics = new Map()
  nextWindow = 1
  waitToOpen = undefined
  seq = 1
  vi.stubGlobal('runtime', {
    BrowserOpenURL: (url: string) => opened.push(url),
    EventsOnMultiple: (name: string, cb: () => void) => {
      runtimeEvents.set(name, cb)
      return () => runtimeEvents.delete(name)
    },
    EventsEmit: (name: string) => emitted.push(name),
  })
  setTransport({
    call: async <T>(method: string, args: unknown[]): Promise<T> => {
      const name = method.split('.')[1]!
      calls.push(name)
      if (failing[name]) throw failing[name]
      switch (name) {
        case 'GetActiveProject': return structuredClone(manifest) as T
        case 'LoadWorkspaceSession': return structuredClone(file) as T
        case 'SaveWorkspaceSession': return void (file = JSON.parse(JSON.stringify(args[1])) as Session) as T
        case 'LoadNodeDocument': return { document: { nodeId: args[0], doc: { type: 'doc', content: [{ type: 'paragraph' }] } }, revision: 1 } as T
        case 'SaveNodeDocument': return 2 as T
        case 'OpenCompanionWindow': {
          await waitToOpen
          const id = `w${nextWindow++}`
          return { windowId: id, url: `http://127.0.0.1:1/?windowId=${id}` } as T
        }
        case 'CloseCompanionWindow': return (await closeAnswer[args[0] as string]?.()) as T
        case 'CloseProject': return undefined as T
        default: throw { code: 'ERR_INTERNAL', message: `unexpected call ${method}` }
      }
    },
    on: (topic, cb) => {
      topics.set(topic, cb)
      return () => topics.delete(topic)
    },
  })
  await start()
})

afterEach(() => {
  wrapper.unmount()
  setTransport(null)
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

async function start(): Promise<void> {
  wrapper = mount(App, { attachTo: document.body, global: { plugins: [createPinia()] } })
  await flushPromises()
}

const onScreen = () => allGroups(useLayoutStore().root).flatMap((g) => g.tabs)
const targets = () => onScreen().map((t) => t.targetId)
const detach = (id: string) => usePopOut().popOut(onScreen().find((t) => t.id === id)!)
const error = () => useWorkspaceStore().lastError?.message
const windowClosed = (windowId: string) => {
  topics.get('companion:closed')!({ topic: 'companion:closed', seq: seq++, payload: { windowId } })
  return flushPromises()
}

describe('usePopOut (LW-104)', () => {
  it('moves a tab to a new window from its menu', async () => {
    await wrapper.findAll('[data-testid="luz-tab"]')[1]!.trigger('contextmenu')
    await flushPromises()
    document.querySelector<HTMLElement>('[data-action="pop-out"]')!.click()
    await flushPromises()
    expect(targets()).toEqual(['c1'])
    expect(opened).toEqual(['http://127.0.0.1:1/?windowId=w1'])
    expect(file.companionWindows).toHaveLength(1)
    // Ids are unique in the whole file, or Go refuses it.
    expect(file.companionWindows[0]).toMatchObject({ windowId: 'w1', layout: group('w1:main', { ...tab('w1:t2', 'c2') }) })
    expect(JSON.stringify(file)).not.toContain('127.0.0.1')
  })

  it('writes the session before the page is opened, since the page reads it', async () => {
    let atOpening = 0
    vi.stubGlobal('runtime', { BrowserOpenURL: () => { atOpening = file.companionWindows.length } })
    await detach('t2')
    expect(atOpening).toBe(1)
  })

  it('takes the tabs of a closed window back, once, as the page left them', async () => {
    await detach('t2')
    file.companionWindows[0]!.layout = { type: 'split', id: 'w1:s', direction: 'horizontal', sizes: [50, 50], first: group('w1:a', tab('w1:t2', 'c2')), second: group('w1:b', tab('w1:t1', 'c3'), tab('w1:x', 'gone')) }
    void windowClosed('w1')
    await windowClosed('w1')
    // t1 is in use here, so that tab keeps its longer id; the chapter that is gone does not return.
    expect(onScreen().map((t) => [t.id, t.targetId])).toEqual([['t1', 'c1'], ['t2', 'c2'], ['w1:t1', 'c3']])
    expect(file.companionWindows).toEqual([])
    expect(wrapper.find('[data-testid="luz-bring-back"]').exists()).toBe(false)
  })

  it('brings the tabs back with the button, which is there only then', async () => {
    expect(wrapper.find('[data-testid="luz-bring-back"]').exists()).toBe(false)
    await detach('t2')
    await flushPromises()
    await wrapper.get('[data-testid="luz-bring-back"]').trigger('click')
    await flushPromises()
    expect(calls).toContain('CloseCompanionWindow')
    expect(targets()).toEqual(['c1', 'c2'])
  })

  it('leaves the project only after its windows are closed, and saves their tabs with it', async () => {
    await detach('t2')
    let close = (): void => {}
    closeAnswer.w1 = () => new Promise<void>((resolve) => { close = resolve })
    const closing = useWorkspaceStore().closeProject()
    await flushPromises()
    expect(calls).not.toContain('CloseProject')
    close()
    await closing
    expect(calls).toContain('CloseProject')
    expect(allGroups(file.layout).flatMap((g) => g.tabs.map((t) => t.targetId))).toEqual(['c1', 'c2'])
    expect(file.companionWindows).toEqual([])
  })

  it('stays in the project when a window cannot save its text', async () => {
    await detach('t2')
    closeAnswer.w1 = () => Promise.reject({ code: 'ERR_VALIDATION_FAILED', message: '“c2” is not saved.' })
    await useWorkspaceStore().closeProject()
    expect(calls).not.toContain('CloseProject')
    expect(error()).toBe('“c2” is not saved.')
    expect(file.companionWindows).toHaveLength(1)
    expect(usePopOut().windows).toEqual(['w1'])
  })

  it('before quitting, closes the windows and saves their tabs, and asks when one cannot', async () => {
    await detach('t2')
    closeAnswer.w1 = () => Promise.reject({ code: 'ERR_VALIDATION_FAILED', message: '“c2” is not saved.' })
    runtimeEvents.get('app:before-close')!()
    await flushPromises()
    expect(emitted.at(-1)).toBe('app:close-held')
    expect(document.body.textContent).toContain('“c2” is not saved.')
    closeAnswer = {}
    runtimeEvents.get('app:before-close')!()
    await flushPromises()
    expect(emitted.at(-1)).toBe('app:close-ready')
    expect(allGroups(file.layout).flatMap((g) => g.tabs.map((t) => t.targetId))).toEqual(['c1', 'c2'])
  })

  it('takes back what the session still lists when a project opens', async () => {
    await detach('t2')
    await flushPromises()
    wrapper.unmount() // the page of the main window is loaded again
    calls = []
    await start()
    expect(calls).toContain('CloseCompanionWindow') // the window may still be open
    expect(targets().sort()).toEqual(['c1', 'c2'])
    expect(file.companionWindows).toEqual([])
  })

  it('a tab closed while it moves does not come back', async () => {
    let open = (): void => {}
    vi.stubGlobal('runtime', { BrowserOpenURL: (url: string) => opened.push(url) })
    waitToOpen = new Promise<void>((resolve) => { open = resolve })
    const moving = detach('t2')
    await flushPromises()
    useLayoutStore().close('main', 't2')
    open()
    await moving
    await windowClosed('w1')
    expect(targets()).toEqual(['c1'])
    expect(opened).toEqual([])
    expect(file.companionWindows).toEqual([])
  })

  it('leaves the windows open when text here stops the switch', async () => {
    await detach('t2')
    failing.SaveNodeDocument = { code: 'ERR_INTERNAL', message: 'disk full' }
    useDocumentsStore().update('c1', { type: 'doc', content: [] }, 'me')
    await useWorkspaceStore().closeProject()
    expect(calls).not.toContain('CloseCompanionWindow')
    expect(usePopOut().windows).toEqual(['w1'])
  })

  it('keeps a tab whose text cannot be saved', async () => {
    failing.SaveNodeDocument = { code: 'ERR_INTERNAL', message: 'disk full' }
    useDocumentsStore().update('c1', { type: 'doc', content: [] }, 'me')
    await detach('t1')
    expect(targets()).toEqual(['c1', 'c2'])
    expect(calls).not.toContain('OpenCompanionWindow')
    expect(error()).toBe('“c1” cannot move to a new window: disk full.')
  })

  it('keeps the tab and closes the window when the session cannot be saved', async () => {
    failing.SaveWorkspaceSession = { code: 'ERR_INTERNAL', message: 'disk full' }
    await detach('t2')
    expect(targets()).toEqual(['c1', 'c2'])
    expect(calls).toContain('CloseCompanionWindow')
    expect(opened).toEqual([])
    expect(error()).toBe('disk full')
  })
})
