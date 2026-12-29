import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport } from '../../bridge'
import type { ProjectManifest } from '../../types/manifest'
import ThemeSelect from '../../components/shell/ThemeSelect.vue'
import { useThemeStore } from '../theme'
import { useWorkspaceStore } from '../workspace'

type Session = { layout: { id: string }, activeNodeId?: string, theme?: string }

/** Go: one session file per project, and which project is open. */
let files: Record<string, Session>
let active: string | null
let next: string
let handlers: Record<string, () => unknown>

const manifest = (projectId: string) => ({ projectId, title: projectId, tree: [] }) as unknown as ProjectManifest
const shown = () => document.documentElement.dataset.theme

beforeEach(() => {
  files = { p1: { layout: { id: 'main' }, activeNodeId: 'n1' }, p2: { layout: { id: 'main' } } }
  active = null
  next = 'p1'
  handlers = {}
  setTransport({
    call: async <T>(method: string, args: unknown[]) => {
      const name = method.split('.')[1]!
      if (handlers[name]) return (await handlers[name]()) as T
      if (name === 'OpenProjectInteractive') return manifest((active = next)) as T
      if (name === 'CloseProject') return void (active = null) as T
      if (name === 'LoadWorkspaceSession') return structuredClone(files[active!]) as T
      if (name === 'SaveWorkspaceSession') {
        if (args[0] !== active) throw { code: 'ERR_PROJECT_NOT_OPEN', message: 'x' }
        return void (files[active!] = JSON.parse(JSON.stringify(args[1]))) as T
      }
      throw { code: 'ERR_INTERNAL', message: `unexpected call ${method}` }
    },
    on: () => () => {},
  })
  setActivePinia(createPinia())
})

afterEach(() => {
  setTransport(null)
  delete document.documentElement.dataset.theme
})

async function open(id: string): Promise<void> {
  next = id
  await useWorkspaceStore().openProject()
  await flushPromises()
}

describe('useThemeStore (LW-186)', () => {
  it('follows the system until something is chosen, and with no project open', async () => {
    const s = useThemeStore()
    expect(shown()).toBeUndefined()
    await s.choose('dark') // no project to save it in
    expect(s.theme).toBe('system')
    await open('p1')
    expect(s.theme).toBe('system')
    expect(shown()).toBeUndefined()
  })

  it('saves the choice with the rest of the session, and has it after a restart', async () => {
    const s = useThemeStore()
    await open('p1')
    await s.choose('dark')
    expect(shown()).toBe('dark')
    expect(files.p1).toEqual({ layout: { id: 'main' }, activeNodeId: 'n1', theme: 'dark' })

    setActivePinia(createPinia())
    delete document.documentElement.dataset.theme
    const again = useThemeStore()
    await open('p1')
    expect(again.theme).toBe('dark')
    expect(shown()).toBe('dark')

    await again.choose('system')
    expect(shown()).toBeUndefined()
    expect(files.p1).toEqual({ layout: { id: 'main' }, activeNodeId: 'n1' })
  })

  it('each project has its own, and closing goes back to the system', async () => {
    files.p2!.theme = 'light'
    useThemeStore()
    await open('p1')
    await useThemeStore().choose('dark')
    await open('p2')
    expect(shown()).toBe('light')
    expect(files.p1!.theme).toBe('dark')
    await useWorkspaceStore().closeProject()
    await flushPromises()
    expect(shown()).toBeUndefined()
  })

  it('the last of several quick choices is the one saved', async () => {
    const s = useThemeStore()
    await open('p1')
    // The first save is slow, and must not write last.
    let answer = (): void => {}
    handlers.LoadWorkspaceSession = () => new Promise((r) => { answer = () => r({ layout: { id: 'main' } }) })
    const first = s.choose('dark')
    await flushPromises()
    delete handlers.LoadWorkspaceSession
    const second = s.choose('light')
    await flushPromises()
    answer()
    await Promise.all([first, second])
    expect(files.p1!.theme).toBe('light')
    expect(shown()).toBe('light')
  })

  it('a running save ends before the project is switched', async () => {
    const s = useThemeStore()
    await open('p1')
    let answer = (): void => {}
    handlers.LoadWorkspaceSession = () => new Promise((r) => { answer = () => r(structuredClone(files.p1)) })
    void s.choose('dark')
    const switching = open('p2')
    await flushPromises()
    expect(active).toBe('p1')
    expect(s.canChoose).toBe(false)
    delete handlers.LoadWorkspaceSession
    answer()
    await switching
    expect(files.p1!.theme).toBe('dark')
    expect(files.p2!.theme).toBeUndefined()
    expect(shown()).toBeUndefined()
  })

  it('a choice made while the session loads is not undone by it', async () => {
    const s = useThemeStore()
    let answer = (): void => {}
    handlers.LoadWorkspaceSession = () => new Promise((r) => { answer = () => r({ layout: { id: 'main' }, theme: 'light' }) })
    await open('p1')
    delete handlers.LoadWorkspaceSession
    await s.choose('dark')
    answer()
    await flushPromises()
    expect(shown()).toBe('dark')
  })

  it('opening the same project again shows what its file has', async () => {
    const s = useThemeStore()
    await open('p1')
    handlers.SaveWorkspaceSession = () => { throw { code: 'ERR_PROJECT_NOT_OPEN', message: 'no project is open' } }
    await s.choose('dark')
    expect(shown()).toBe('dark')
    await open('p1')
    expect(s.theme).toBe('system')
    files.p1!.theme = 'light' // a copy of the project, with its own choice
    await open('p1')
    expect(shown()).toBe('light')
  })

  it('a save that fails is reported', async () => {
    const s = useThemeStore()
    await open('p1')
    handlers.SaveWorkspaceSession = () => { throw { code: 'ERR_INTERNAL', message: 'disk full' } }
    await s.choose('dark')
    expect(useWorkspaceStore().lastError?.message).toBe('disk full')
  })

  it('the selector in the status bar shows and sets it', async () => {
    files.p1!.theme = 'light'
    useThemeStore()
    await open('p1')
    const w = mount(ThemeSelect)
    const select = w.get<HTMLSelectElement>('[data-testid="luz-theme"]')
    expect(select.element.value).toBe('light')
    await select.setValue('dark')
    await flushPromises()
    expect(files.p1!.theme).toBe('dark')
    w.unmount()
  })
})
