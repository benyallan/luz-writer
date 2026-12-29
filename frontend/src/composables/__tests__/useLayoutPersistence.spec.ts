import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope, type EffectScope } from 'vue'
import { setTransport } from '../../bridge'
import { allGroups } from '../../layout/ops'
import type { LayoutNode, WorkspaceTab } from '../../layout/types'
import { useLayoutStore } from '../../stores/layout'
import { useThemeStore } from '../../stores/theme'
import { useSessionStore } from '../../stores/session'
import { useWorkspaceStore } from '../../stores/workspace'
import { SAVE_DELAY_MS, useLayoutPersistence, type LayoutPersistence } from '../useLayoutPersistence'

type Session = { layout: LayoutNode, companionWindows: unknown[], theme?: string }

/** Go: one session file per project, and which project is open. */
let files: Record<string, Session>
let active: string | null
let next: string
let saves: number
let handlers: Record<string, (...args: unknown[]) => unknown>
let publish: (envelope: unknown) => void
let scope: EffectScope
let persistence: LayoutPersistence

const tab = (id: string, targetId: string): WorkspaceTab => ({ id, kind: 'node-editor', targetId, title: targetId, pinned: false })
const group = (...tabs: WorkspaceTab[]): LayoutNode => ({
  type: 'tabGroup', id: 'main', tabs, activeTabId: tabs[0]?.id ?? null, syncGroupId: null,
})
const chapter = (id: string) => ({ id, title: id, slug: id, hasContent: true, excludeFromDefaultBuild: false, children: [] })
const manifest = (projectId: string) => ({ projectId, title: projectId, tree: ['c1', 'c2', 'c3'].map(chapter), exportProfiles: [] })
const tabsOf = (root: LayoutNode) => allGroups(root).map((g) => g.tabs.map((t) => t.targetId))
const settle = () => vi.advanceTimersByTimeAsync(0)

beforeEach(() => {
  vi.useFakeTimers()
  files = { p1: { layout: group(tab('t1', 'c1')), companionWindows: [] }, p2: { layout: group(tab('t2', 'c2')), companionWindows: [] } }
  active = null
  next = 'p1'
  saves = 0
  handlers = {}
  setTransport({
    call: async <T>(method: string, args: unknown[]) => {
      const name = method.split('.')[1]!
      if (handlers[name]) return (await handlers[name](...args)) as T
      if (name === 'OpenProjectInteractive') return manifest((active = next)) as T
      if (name === 'CloseProject') return void (active = null) as T
      if (name === 'LoadWorkspaceSession') return structuredClone(files[active!]) as T
      if (name === 'SaveWorkspaceSession') {
        if (args[0] !== active) throw { code: 'ERR_PROJECT_NOT_OPEN', message: 'x' }
        saves += 1
        files[active!] = JSON.parse(JSON.stringify(args[1])) as Session
        return undefined as T
      }
      throw { code: 'ERR_INTERNAL', message: `unexpected call ${method}` }
    },
    on: (topic, cb) => {
      if (topic === 'project:manifest-updated') publish = cb
      return () => {}
    },
  })
  setActivePinia(createPinia())
  scope = effectScope()
  persistence = scope.run(() => useLayoutPersistence())!
})

afterEach(() => {
  scope.stop()
  setTransport(null)
  vi.useRealTimers()
  vi.restoreAllMocks()
})

async function open(id: string): Promise<void> {
  next = id
  await useWorkspaceStore().openProject()
  await settle()
}

describe('useLayoutPersistence (LW-089)', () => {
  it('restores the layout when a project opens, without saving it again', async () => {
    await open('p1')
    expect(useLayoutStore().root).toEqual(group(tab('t1', 'c1')))
    await open('p2')
    expect(tabsOf(useLayoutStore().root)).toEqual([['c2']])
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS * 2)
    expect(saves).toBe(0)
  })

  it('saves once, after the last of several changes, and keeps the rest of the session', async () => {
    files.p1!.theme = 'dark'
    await open('p1')
    const layout = useLayoutStore()
    layout.open(tab('t2', 'c2'))
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS - 1)
    layout.open(tab('t3', 'c3'))
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS - 1)
    expect(saves).toBe(0)
    await vi.advanceTimersByTimeAsync(1)
    expect(saves).toBe(1)
    expect(files.p1).toEqual({ layout: layout.root, companionWindows: [], theme: 'dark' })
    expect(tabsOf(files.p1!.layout)).toEqual([['c1', 'c2', 'c3']])
    await persistence.flush()
    expect(saves).toBe(1)
  })

  it('a theme chosen at the same moment does not undo the layout, nor the other way round', async () => {
    const theme = useThemeStore()
    await open('p1')
    useLayoutStore().open(tab('t2', 'c2'))
    await Promise.all([persistence.flush(), theme.choose('dark')])
    expect(files.p1!.theme).toBe('dark')
    expect(tabsOf(files.p1!.layout)).toEqual([['c1', 'c2']])
  })

  it('saves a waiting change in its own project before that is left', async () => {
    await open('p1')
    useLayoutStore().open(tab('t3', 'c3'))
    await open('p2')
    expect(tabsOf(files.p1!.layout)).toEqual([['c1', 'c3']])
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS * 2)
    expect(files.p2!.layout).toEqual(group(tab('t2', 'c2')))
    expect(saves).toBe(1)
  })

  it('a change made during the switch is not saved in the next project', async () => {
    await open('p1')
    let answer = (): void => {}
    handlers.OpenProjectInteractive = () => new Promise((r) => { answer = () => r(manifest('p2')) })
    const switching = useWorkspaceStore().openProject()
    await settle()
    active = 'p2'
    useLayoutStore().open(tab('t3', 'c3'))
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS * 3)
    expect(saves).toBe(0)
    answer()
    await switching
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS * 3)
    expect(saves).toBe(0)
    expect(tabsOf(useLayoutStore().root)).toEqual([['c2']])
  })

  it('keeps a tab opened while the layout was still being read, and saves it', async () => {
    let answer = (): void => {}
    handlers.LoadWorkspaceSession = () => new Promise((r) => { answer = () => r(structuredClone(files.p1)) })
    await open('p1')
    useLayoutStore().open(tab('t9', 'c3'))
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS * 2)
    expect(saves).toBe(0) // it would replace a layout nobody has read
    delete handlers.LoadWorkspaceSession
    answer()
    await settle()
    expect(tabsOf(useLayoutStore().root)).toEqual([['c1', 'c3']])
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS)
    expect(tabsOf(files.p1!.layout)).toEqual([['c1', 'c3']])
  })

  it('a late answer for the project before does not touch this one', async () => {
    let answer = (): void => {}
    handlers.LoadWorkspaceSession = () => new Promise((r) => { answer = () => r(structuredClone(files.p1)) })
    await open('p1')
    delete handlers.LoadWorkspaceSession
    await open('p2')
    answer()
    await settle()
    expect(tabsOf(useLayoutStore().root)).toEqual([['c2']])
  })

  it('a save that ends after the project changed does not let the next layout be saved unread', async () => {
    await open('p1')
    let written = (): void => {}
    handlers.SaveWorkspaceSession = () => new Promise<void>((r) => { written = r })
    useLayoutStore().open(tab('t3', 'c3'))
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS)
    handlers.LoadWorkspaceSession = () => new Promise(() => {})
    publish({ topic: 'project:manifest-updated', originWindowId: '', seq: 1, payload: manifest('p2') })
    expect(useWorkspaceStore().manifest?.projectId).toBe('p2')
    written()
    await settle()
    handlers = {}
    useLayoutStore().setRoot(group())
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS * 2)
    expect(saves).toBe(0)
  })

  it('a save that comes when Go has the next project open changes nothing, and is no error (LW-331)', async () => {
    await open('p1')
    const before = structuredClone(files)
    useLayoutStore().open(tab('t3', 'c3'))
    active = 'p2' // the answer, or the event, is still on its way
    await persistence.flush()
    expect(files).toEqual(before)
    expect(useWorkspaceStore().lastError).toBeNull()
  })

  it('a save that waited for another one still names the project it was made for (LW-331)', async () => {
    await open('p1')
    const session = useSessionStore()
    let written = (): void => {}
    const named: unknown[] = []
    handlers.SaveWorkspaceSession = (...args: unknown[]) => {
      named.push(args[0])
      return new Promise<void>((r) => { written = r })
    }
    void session.update(() => {})
    void session.update(() => {})
    await settle()
    publish({ topic: 'project:manifest-updated', originWindowId: '', seq: 1, payload: manifest('p2') })
    void session.update(() => {})
    for (let i = 0; i < 3; i++) {
      written()
      await settle()
    }
    expect(named).toEqual(['p1', 'p1', 'p2'])
  })

  it('can be set up again with the layout on screen (LW-331)', async () => {
    const one = { ...group(tab('t1', 'c1')), id: 'one' }
    const two = { ...group(tab('t2', 'c2')), id: 'two' }
    files.p1!.layout = { type: 'split', id: 's', direction: 'horizontal', sizes: [50, 50], first: one, second: two }
    await open('p1')
    scope.stop()
    useLayoutStore().open(tab('t3', 'c3'), 'two')
    scope = effectScope()
    scope.run(() => useLayoutPersistence())
    await settle()
    expect(tabsOf(useLayoutStore().root)).toEqual([['c1'], ['c2', 'c3']])
  })

  it('never saves over a session it could not read', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    handlers.LoadWorkspaceSession = () => Promise.reject({ code: 'ERR_INTERNAL', message: 'x' })
    await open('p1')
    delete handlers.LoadWorkspaceSession
    useLayoutStore().open(tab('t2', 'c2'))
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS * 2)
    await persistence.flush()
    expect(saves).toBe(0)
  })

  it('shows a failed save, does not hold the switch, and saves again at the next chance', async () => {
    await open('p1')
    handlers.SaveWorkspaceSession = () => Promise.reject({ code: 'ERR_INTERNAL', message: 'disk full' })
    useLayoutStore().open(tab('t2', 'c2'))
    await vi.advanceTimersByTimeAsync(SAVE_DELAY_MS)
    expect(useWorkspaceStore().lastError?.message).toBe('disk full')
    delete handlers.SaveWorkspaceSession
    await persistence.flush()
    expect(tabsOf(files.p1!.layout)).toEqual([['c1', 'c2']])

    handlers.SaveWorkspaceSession = () => Promise.reject({ code: 'ERR_INTERNAL', message: 'disk full' })
    useLayoutStore().open(tab('t3', 'c3'))
    await open('p2')
    expect(useWorkspaceStore().manifest?.projectId).toBe('p2')
  })

  it('restores the layout of a project that was open before it was installed', async () => {
    scope.stop()
    await open('p1')
    expect(tabsOf(useLayoutStore().root)).toEqual([[]])
    scope = effectScope()
    scope.run(() => useLayoutPersistence())
    await settle()
    expect(tabsOf(useLayoutStore().root)).toEqual([['c1']])
  })
})
