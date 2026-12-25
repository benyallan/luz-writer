import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, getActivePinia, setActivePinia } from 'pinia'
import App from '../App.vue'
import { setTransport } from '../bridge'
import { useDocumentsStore } from '../stores/documents'
import { useWorkspaceStore } from '../stores/workspace'

afterEach(() => setTransport(null))

describe('App', () => {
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

      await close()
      await wrapper.get('[data-testid="luz-quit-anyway"]').trigger('click')
      expect(emitted.at(-1)).toBe('app:close-ready')
    } finally {
      wrapper.unmount()
      vi.unstubAllGlobals()
    }
    expect(listeners.size).toBe(0)
  })
})
