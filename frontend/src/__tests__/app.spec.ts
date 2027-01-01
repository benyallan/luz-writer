import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, getActivePinia, setActivePinia } from 'pinia'
import type { Editor } from '@tiptap/core'
import App from '../App.vue'
import { setTransport } from '../bridge'
import { modalsCovered, openModals } from '../lifecycle/modals'
import { useCompositionsStore } from '../stores/compositions'
import { useEngineConfigStore } from '../stores/engineConfig'
import { useDocumentsStore } from '../stores/documents'
import { useLayoutStore } from '../stores/layout'
import { useWorkspaceStore } from '../stores/workspace'
import type { ProjectManifest } from '../types/manifest'

afterEach(() => setTransport(null))

describe('App', () => {
  it('restores the layout, takes its shortcuts, and saves a change before quitting (LW-089)', async () => {
    const listeners = new Map<string, () => void>()
    const emitted: string[] = []
    vi.stubGlobal('runtime', {
      EventsOnMultiple: (name: string, cb: () => void) => {
        listeners.set(name, cb)
        return () => listeners.delete(name)
      },
      EventsEmit: (name: string) => emitted.push(name),
    })
    const profiles = (id: string) => ({ id, kind: 'export-profiles', targetId: 'project', title: 'Export profiles', pinned: false })
    const group = (id: string) => ({ type: 'tabGroup', id, tabs: [profiles(`t-${id}`)], activeTabId: `t-${id}`, syncGroupId: null })
    let file: unknown = {
      layout: { type: 'split', id: 's', direction: 'horizontal', sizes: [50, 50], first: group('a'), second: group('b') },
      companionWindows: [],
    }
    setTransport({
      call: async <T>(method: string, args: unknown[]) => {
        if (method.endsWith('GetActiveProject')) return { projectId: 'p', title: 'Book', tree: [], compositions: [], exportProfiles: [] } as T
        if (method.endsWith('LoadWorkspaceSession')) return structuredClone(file) as T
        if (method.endsWith('SaveWorkspaceSession')) return void (file = JSON.parse(JSON.stringify(args[1]))) as T
        throw { code: 'ERR_INTERNAL', message: `unexpected call ${method}` }
      },
      on: () => () => {},
    })
    const wrapper = mount(App, { attachTo: document.body, global: { plugins: [createPinia()] } })
    try {
      await flushPromises()
      const groups = () => wrapper.findAll('[data-testid="luz-tabgroup"]').map((g) => g.attributes('data-group-id'))
      expect(groups()).toEqual(['a', 'b'])
      const maximize = async () => {
        document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'M', ctrlKey: true, shiftKey: true, bubbles: true }))
        await flushPromises()
      }
      // Not while the project changes, nor while the author is asked about quitting (LW-330).
      useWorkspaceStore().busy = true
      await maximize()
      expect(groups()).toEqual(['a', 'b'])
      useWorkspaceStore().busy = false
      const documents = useDocumentsStore()
      const { unsaved } = documents
      documents.unsaved = () => [{ nodeId: 'n1', title: 'Chapter One', reason: 'disk full' }]
      listeners.get('app:before-close')!()
      await flushPromises()
      await maximize()
      expect(groups()).toEqual(['a', 'b'])
      documents.unsaved = unsaved
      await wrapper.get('[data-testid="luz-quit-stay"]').trigger('click')
      await flushPromises()

      await maximize()
      expect(groups()).toEqual(['a'])

      await wrapper.get('[data-testid="luz-tab-close"]').trigger('click')
      listeners.get('app:before-close')!()
      await flushPromises()
      expect(emitted).toContain('app:close-ready')
      expect(file).toEqual({ layout: group('b'), companionWindows: [] })
    } finally {
      wrapper.unmount()
      vi.unstubAllGlobals()
    }
  })

  it('mounts with Pinia installed and renders the #luz-root placeholder', () => {
    setActivePinia(undefined)
    setTransport({
      call: () => Promise.reject({ code: 'ERR_PROJECT_NOT_OPEN', message: 'no project is open' }),
      on: () => () => {},
    })
    const pinia = createPinia()

    const wrapper = mount(App, { global: { plugins: [pinia] } })

    expect(getActivePinia()).toBe(pinia)
    expect(wrapper.find('#luz-root').exists()).toBe(true)
    wrapper.unmount()
  })

  it('keeps the cursor in the text when a pane is maximized and restored (LW-330)', async () => {
    const chapter = (id: string) => ({
      type: 'tabGroup', id, tabs: [{ id: `t-${id}`, kind: 'node-editor', targetId: `n-${id}`, title: id, pinned: false }], activeTabId: `t-${id}`, syncGroupId: null,
    })
    const paragraph = { type: 'paragraph', attrs: { anchorId: 'a1' }, content: [{ type: 'text', text: 'Hello world' }] }
    setTransport({
      call: async <T>(method: string, args: unknown[]) => {
        if (method.endsWith('GetActiveProject')) return { projectId: 'p', title: 'Book', tree: ['a', 'b'].map((id) => ({ id: `n-${id}`, title: id, slug: id, hasContent: true, excludeFromDefaultBuild: false, children: [] })), compositions: [], exportProfiles: [] } as T
        if (method.endsWith('LoadWorkspaceSession')) {
          return { layout: { type: 'split', id: 's', direction: 'horizontal', sizes: [50, 50], first: chapter('a'), second: chapter('b') }, companionWindows: [] } as T
        }
        if (method.endsWith('LoadNodeDocument')) {
          return { document: { schemaVersion: '1.0.0', nodeId: args[0], doc: { type: 'doc', content: [paragraph] }, annotations: [], pluginData: {} }, revision: 1 } as T
        }
        return undefined as T
      },
      on: () => () => {},
    })
    // jsdom has no layout; the editor asks where the cursor is, to scroll to it.
    const scrolled = vi.fn(() => new DOMRect())
    Object.assign(Range.prototype, { getClientRects: () => [], getBoundingClientRect: scrolled })
    const wrapper = mount(App, { attachTo: document.body, global: { plugins: [createPinia()] } })
    type Text = HTMLElement & { editor: Editor }
    const text = (group: string) => wrapper.get<Text>(`[data-group-id="${group}"] [contenteditable="true"]`).element
    const press = async (init: KeyboardEventInit) => {
      ;(document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { ctrlKey: true, bubbles: true, ...init }))
      await flushPromises()
      await new Promise((resolve) => setTimeout(resolve)) // the MutationObserver
    }
    const cursor = () => (document.activeElement as Text).editor.state.selection.from
    try {
      await vi.waitFor(() => text('b'))
      text('b').focus()
      text('b').editor.commands.setTextSelection(4)
      useLayoutStore().focus('b')
      for (const panes of [1, 2]) {
        const before = text('b')
        await press({ key: 'M', shiftKey: true })
        expect(wrapper.findAll('[data-testid="luz-tabgroup"]')).toHaveLength(panes)
        expect(text('b')).not.toBe(before)
        expect(document.activeElement).toBe(text('b'))
        expect(cursor()).toBe(4)
      }
      await press({ key: 'M', shiftKey: true })
      await press({ key: 'Tab' })
      expect(document.activeElement).toBe(text('a'))
      await press({ key: 'Tab' })
      expect(document.activeElement).toBe(text('b'))
      expect(cursor()).toBe(4)
      expect(scrolled).toHaveBeenCalled()
    } finally {
      wrapper.unmount()
      Reflect.deleteProperty(Range.prototype, 'getClientRects')
      Reflect.deleteProperty(Range.prototype, 'getBoundingClientRect')
    }
  })

  it('asks before quitting loses text, and gives the focus back when the author stays (LW-278)', async () => {
    const listeners = new Map<string, () => void>()
    const emitted: string[] = []
    vi.stubGlobal('runtime', {
      EventsOnMultiple: (name: string, cb: () => void) => {
        listeners.set(name, cb)
        return () => listeners.delete(name)
      },
      EventsEmit: (name: string) => emitted.push(name),
    })
    setTransport({
      call: () => Promise.reject({ code: 'ERR_PROJECT_NOT_OPEN', message: 'no project is open' }),
      on: () => () => {},
    })
    const pinia = createPinia()
    setActivePinia(pinia)
    const documents = useDocumentsStore()
    const wrapper = mount(App, { attachTo: document.body, global: { plugins: [pinia] } })
    const dialog = () => wrapper.find('[data-testid="luz-quit-dialog"]')
    const inert = () => wrapper.get('[data-testid="luz-shell"]').attributes('inert') !== undefined
    try {
      await flushPromises()
      const before = wrapper.get<HTMLElement>('[data-testid="luz-toggle-sidebar"]').element
      before.focus()
      useWorkspaceStore().lastError = { code: 'ERR_INTERNAL', message: 'disk full' }
      documents.unsaved = () => [{ nodeId: 'n1', title: 'Chapter One', reason: 'disk full' }]
      const close = async () => {
        listeners.get('app:before-close')!()
        await flushPromises()
      }

      await close()
      expect(dialog().text()).toContain('Chapter One: disk full')
      expect(inert()).toBe(true)
      expect(wrapper.get('[data-testid="luz-toast"]').attributes('inert')).toBeDefined()
      expect(document.activeElement).toBe(wrapper.get('[data-testid="luz-quit-stay"]').element)

      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await flushPromises()
      expect(dialog().exists()).toBe(false)
      expect(inert()).toBe(false)
      expect(document.activeElement).toBe(before)

      await close()
      await wrapper.get('[data-testid="luz-quit-stay"]').trigger('click')
      expect(dialog().exists()).toBe(false)
      expect(emitted).not.toContain('app:close-ready')

      // Project settings that are not saved are asked about too (LW-285).
      documents.unsaved = () => []
      useCompositionsStore().touch()
      await close()
      expect(dialog().text()).toContain('Compositions: there are changes to save or revert')
      expect(emitted.at(-1)).toBe('app:close-held')
      await wrapper.get('[data-testid="luz-quit-anyway"]').trigger('click')
      expect(emitted.at(-1)).toBe('app:close-ready')
    } finally {
      wrapper.unmount()
      vi.unstubAllGlobals()
    }
    expect(listeners.size).toBe(0)
  })

  it('lets a running settings save end before it asks or quits (LW-289)', async () => {
    const listeners = new Map<string, () => void>()
    const emitted: string[] = []
    vi.stubGlobal('runtime', {
      EventsOnMultiple: (name: string, cb: () => void) => {
        listeners.set(name, cb)
        return () => listeners.delete(name)
      },
      EventsEmit: (name: string) => emitted.push(name),
    })
    let saved = () => {}
    setTransport({
      call: (method: string) =>
        method === 'ProjectBridge.SaveCompositions'
          ? new Promise((resolve) => { saved = () => resolve(undefined as never) })
          : Promise.reject({ code: 'ERR_PROJECT_NOT_OPEN', message: 'no project is open' }),
      on: () => () => {},
    })
    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mount(App, { global: { plugins: [pinia] } })
    try {
      await flushPromises()
      const compositions = useCompositionsStore()
      compositions.touch()
      void compositions.save()
      listeners.get('app:before-close')!()
      await flushPromises()
      expect(emitted.at(-1)).toBe('app:close-guard-ready')

      saved()
      await flushPromises()
      expect(emitted.at(-1)).toBe('app:close-ready')
      expect(wrapper.find('[data-testid="luz-quit-dialog"]').exists()).toBe(false)
    } finally {
      wrapper.unmount()
      vi.unstubAllGlobals()
    }
  })

  it('shows the license texts of this build, with or without a project (LW-324)', async () => {
    modalsCovered.value = false // an earlier test ended while it quit
    let open = false
    setTransport({
      call: async <T>(method: string) => {
        if (method.endsWith('GetActiveProject') && open) return { projectId: 'p', title: 'Book', tree: [], compositions: [], exportProfiles: [] } as T
        if (method.endsWith('LoadWorkspaceSession')) return null as T
        throw { code: 'ERR_NO_ACTIVE_PROJECT', message: 'none' }
      },
      on: () => () => {},
    })
    for (open of [false, true]) {
      const wrapper = mount(App, { attachTo: document.body, global: { plugins: [createPinia()] } })
      const at = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`)
      try {
        await flushPromises()
        expect(at('luz-welcome') === null).toBe(open)
        at('luz-open-about')!.click()
        await vi.waitFor(() => expect(at('luz-about-text')).not.toBeNull())
        expect(at('luz-shell')!.hasAttribute('inert')).toBe(true)
        expect(document.activeElement).toBe(at('luz-about-close'))
        for (const [id, file] of [['notice', 'NOTICE'], ['license', 'LICENSE'], ['third-party', 'THIRD_PARTY_NOTICES.md']] as const) {
          at(`luz-about-${id}`)!.click()
          await flushPromises()
          expect(at('luz-about-text')!.textContent === readFileSync(resolve(import.meta.dirname, '../../..', file), 'utf8')).toBe(true)
        }
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
        await flushPromises()
        expect(at('luz-about-text')).toBeNull()
        expect(document.activeElement).toBe(at('luz-open-about'))
      } finally {
        wrapper.unmount()
      }
    }
  })

  it('has one place for the settings (LW-334)', async () => {
    const listeners = new Map<string, () => void>()
    vi.stubGlobal('runtime', {
      EventsOnMultiple: (name: string, cb: () => void) => {
        listeners.set(name, cb)
        return () => listeners.delete(name)
      },
      EventsEmit: () => {},
    })
    let open = false
    setTransport({
      call: async <T>(method: string) => {
        if (method.endsWith('GetActiveProject')) {
          if (!open) throw { code: 'ERR_PROJECT_NOT_OPEN', message: 'no project is open' }
          return { projectId: 'p', title: 'Book', tree: [], compositions: [], exportProfiles: [] } as T
        }
        if (method.endsWith('LoadWorkspaceSession')) return { layout: {}, companionWindows: [] } as T
        return undefined as T
      },
      on: () => () => {},
    })
    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mount(App, { attachTo: document.body, global: { plugins: [pinia] } })
    const find = (id: string) => wrapper.find<HTMLElement>(`[data-testid="${id}"]`)
    const inert = () => find('luz-shell').attributes('inert') !== undefined
    const escape = async () => {
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await flushPromises()
    }
    try {
      await flushPromises()
      expect(find('luz-open-settings').exists()).toBe(false)
      open = true
      await useWorkspaceStore().init()
      await flushPromises()

      await find('luz-open-settings').trigger('click')
      expect(inert()).toBe(true)
      expect(document.activeElement).toBe(find('luz-settings-close').element)
      expect(find('luz-settings').find('[data-testid="luz-engine-config"]').exists()).toBe(true)
      await find('luz-theme').setValue('dark')
      expect(document.documentElement.dataset.theme).toBe('dark')
      // The panes behind take no shortcut.
      document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'M', ctrlKey: true, shiftKey: true, bubbles: true }))
      expect(useLayoutStore().maximizedGroupId).toBeNull()
      await escape()
      expect(find('luz-settings').exists()).toBe(false)
      expect(inert()).toBe(false)
      expect(document.activeElement).toBe(find('luz-open-settings').element)

      // A dialog of a pane does the same (LW-095).
      openModals.value += 1
      await flushPromises()
      expect(inert()).toBe(true)
      document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'M', ctrlKey: true, shiftKey: true, bubbles: true }))
      expect(useLayoutStore().maximizedGroupId).toBeNull()
      openModals.value -= 1
      await flushPromises()
      expect(inert()).toBe(false)

      await find('luz-open-settings').trigger('click')
      await find('luz-settings-profiles').trigger('click')
      expect(find('luz-settings').exists()).toBe(false)
      expect(find('luz-export-profiles').exists()).toBe(true)

      // The plugins take the place of the settings, and give the focus back to the same button (LW-102).
      await find('luz-open-settings').trigger('click')
      await find('luz-settings-plugins').trigger('click')
      await flushPromises()
      expect(find('luz-settings').exists()).toBe(false)
      expect(document.querySelector('[data-testid="luz-plugins"]')).not.toBeNull()
      expect(inert()).toBe(true)
      await escape()
      expect(document.querySelector('[data-testid="luz-plugins"]')).toBeNull()
      expect(inert()).toBe(false)
      expect(document.activeElement).toBe(find('luz-open-settings').element)

      // The question about quitting takes its place.
      await find('luz-open-settings').trigger('click')
      useEngineConfigStore().dirty = true
      listeners.get('app:before-close')!()
      await flushPromises()
      expect(find('luz-settings').exists()).toBe(false)
      expect(modalsCovered.value).toBe(true)
      expect(find('luz-quit-dialog').text()).toContain('Typesetting defaults: there are changes to save or revert in the Settings')
      await escape()
      expect(document.activeElement).toBe(find('luz-open-settings').element)

      await find('luz-open-settings').trigger('click')
      useWorkspaceStore().manifest = null
      await flushPromises()
      expect(find('luz-settings').exists()).toBe(false)
    } finally {
      wrapper.unmount()
      vi.unstubAllGlobals()
      delete document.documentElement.dataset.theme
    }
  })

  it('closes the open project and opens another one from the status bar (LW-283)', async () => {
    const manifest = (projectId: string, title: string) =>
      ({ projectId, title, tree: [], compositions: [], exportProfiles: [] }) as unknown as ProjectManifest
    const calls: string[] = []
    let picked: ProjectManifest | null = null
    let answer: (() => void) | null = null
    setTransport({
      call: (method) => {
        const name = method.split('.').at(-1)!
        calls.push(name)
        if (name === 'GetActiveProject') return Promise.resolve(manifest('p1', 'Book One'))
        if (name === 'OpenProjectInteractive') return new Promise<never>((resolve) => { answer = () => resolve(picked as never) })
        return Promise.resolve(undefined)
      },
      on: () => () => {},
    } as Parameters<typeof setTransport>[0])
    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mount(App, { global: { plugins: [pinia] } })
    const button = (id: string) => wrapper.find<HTMLButtonElement>(`[data-testid="${id}"]`)
    const title = () => wrapper.find('[data-testid="luz-project-title"]')
    const toast = () => wrapper.find('[data-testid="luz-toast"]')
    try {
      expect(button('luz-open-project').exists()).toBe(false)
      expect(button('luz-close-project').exists()).toBe(false)
      await flushPromises()
      expect(title().text()).toBe('Book One')

      // One switch at a time, and a cancelled dialog changes nothing.
      await button('luz-open-project').trigger('click')
      await flushPromises()
      expect(button('luz-open-project').element.disabled).toBe(true)
      expect(button('luz-close-project').element.disabled).toBe(true)
      answer!()
      await flushPromises()
      expect(title().text()).toBe('Book One')
      expect(button('luz-close-project').element.disabled).toBe(false)

      // A refused switch says why and changes nothing.
      let reason: string | null = 'Not now.'
      useWorkspaceStore().onBeforeProjectSwitch(() => reason)
      await button('luz-close-project').trigger('click')
      await flushPromises()
      expect(calls).not.toContain('CloseProject')
      expect(toast().text()).toContain('Not now.')
      expect(title().text()).toBe('Book One')

      // Once it works, the old reason goes away.
      reason = null
      picked = manifest('p2', 'Book Two')
      await button('luz-open-project').trigger('click')
      await flushPromises()
      answer!()
      await flushPromises()
      expect(title().text()).toBe('Book Two')
      expect(toast().exists()).toBe(false)

      await button('luz-close-project').trigger('click')
      await flushPromises()
      expect(calls).toContain('CloseProject')
      expect(wrapper.find('[data-testid="luz-welcome"]').exists()).toBe(true)
      expect(button('luz-close-project').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })
})
