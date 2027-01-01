import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport } from '../../../bridge'
import PluginManager from '../PluginManager.vue'

interface Plugin { id: string, name: string, version: string, publisher: string, enabled: boolean, permissions: string[], approvedPermissions: string[], source: string }

let list: Plugin[]
let calls: unknown[][]
let handlers: Record<string, (...args: never[]) => unknown>
let wrapper: VueWrapper

const body = () => new DOMWrapper(document.body)
const find = (id: string) => body().find(`[data-testid="${id}"]`)
const action = (id: string, name: string) => find(`luz-plugin-${id}`).find(`[data-action="${name}"]`)
async function click(w: DOMWrapper<Element>): Promise<void> {
  ;(w.element as HTMLElement).focus()
  await w.trigger('click')
  await flushPromises()
}
async function escape(): Promise<void> {
  window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
  await flushPromises()
}

beforeEach(async () => {
  setActivePinia(createPinia())
  list = [
    { id: 'org.a', name: 'Psalms', version: '1.0.0', publisher: 'Example', enabled: false, permissions: ['workspace:read', 'network:https'], approvedPermissions: [], source: 'x' },
    { id: 'org.b', name: 'Cover', version: '2.0.0', publisher: 'Other', enabled: true, permissions: [], approvedPermissions: [], source: 'x' },
  ]
  calls = []
  handlers = {
    ListInstalledPlugins: () => structuredClone(list),
    GetInspectorSchema: () => [],
    SetPluginEnabled: (id: string, on: boolean) => void (list = list.map((p) => (p.id === id ? { ...p, enabled: on } : p))),
    UninstallPlugin: (id: string) => void (list = list.filter((p) => p.id !== id)),
  }
  setTransport({
    call: async <T>(method: string, args: unknown[]) => {
      const name = method.split('.')[1]!
      if (!name.startsWith('List') && !name.startsWith('Get')) calls.push([name, ...args])
      if (!handlers[name]) throw { code: 'ERR_INTERNAL', message: name }
      return (await handlers[name](...(args as never[]))) as T
    },
    on: () => () => {},
  })
  wrapper = mount(PluginManager, { attachTo: document.body })
  await flushPromises()
})
afterEach(() => {
  wrapper.unmount()
  setTransport(null)
})

describe('PluginManager (LW-102)', () => {
  it('asks before a plugin is turned on, and cancelling leaves it off', async () => {
    expect(find('luz-plugin-org.a').text()).toContain('Off')
    await click(action('org.a', 'toggle'))
    expect(find('luz-modal').find('h2').text()).toBe('Permissions')
    expect(find('luz-approval').text()).toContain('Psalms, from Example, asks for your permission')
    expect(find('luz-permission-network:https').text()).toMatch(/^Take care: Use the internet/)
    expect(find('luz-permission-workspace:read').text()).toMatch(/^Read the texts/)
    expect(document.activeElement).toBe(find('luz-approval-cancel').element)

    await escape() // leaves the question, not the dialog
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(calls).toEqual([])
    expect(find('luz-plugin-org.a').text()).toContain('Off')
    expect(document.activeElement).toBe(action('org.a', 'toggle').element)

    await click(action('org.a', 'toggle'))
    await click(find('luz-approval-allow'))
    expect(calls).toEqual([['SetPluginEnabled', 'org.a', true, ['workspace:read', 'network:https']]])
    expect(find('luz-plugin-org.a').text()).toContain('On')
    expect(document.activeElement).toBe(action('org.a', 'toggle').element)
    await escape()
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('asks a second time with the focus on Cancel, and starts anew when it opens again', async () => {
    handlers.SetPluginEnabled = (_: string, _on: boolean, approved: string[]) => {
      if (!approved.includes('fs:export-write')) throw { code: 'ERR_PERMISSION_DENIED', message: 'm', details: { permissions: ['fs:export-write'] } }
      list[0]!.enabled = true
    }
    await click(action('org.a', 'toggle'))
    await click(find('luz-approval-allow'))
    expect(find('luz-approval').findAll('li')).toHaveLength(1)
    expect(document.activeElement).toBe(find('luz-approval-cancel').element)
    wrapper.unmount()
    wrapper = mount(PluginManager, { attachTo: document.body })
    await flushPromises()
    expect(find('luz-approval').exists()).toBe(false)
    expect(find('luz-plugin-org.a').text()).toContain('Off')
  })

  it('asks for the license of a paid plugin', async () => {
    let licensed = false
    handlers.SetPluginEnabled = () => {
      if (!licensed) throw { code: 'ERR_LICENSE_REQUIRED', message: 'm' }
      list[0]!.enabled = true
    }
    handlers.ActivatePluginLicense = (_: string, t: string) => {
      if (t !== 'v4.public.x') throw { code: 'ERR_LICENSE_REQUIRED', message: 'm' }
      licensed = true
    }
    await click(action('org.a', 'toggle'))
    await click(find('luz-approval-allow'))
    expect(find('luz-license').text()).toContain('Psalms needs a license')
    expect(find('luz-license-problem').exists()).toBe(false)
    expect(find('luz-license-activate').attributes('disabled')).toBeDefined()
    await find('luz-license-token').setValue(' wrong ')
    await click(find('luz-license-activate'))
    expect(find('luz-license-problem').text()).toBe('This license is not valid for this plugin.')
    expect(document.activeElement).toBe(find('luz-license-token').element)
    await find('luz-license-token').setValue(' v4.public.x ')
    await find('luz-license').trigger('submit')
    await flushPromises()
    expect(calls).toContainEqual(['ActivatePluginLicense', 'org.a', 'v4.public.x'])
    expect(find('luz-license').exists()).toBe(false)
    expect(find('luz-plugin-org.a').text()).toContain('On')
  })

  it('removes a plugin only after a second answer', async () => {
    await click(action('org.a', 'remove'))
    expect(calls).toEqual([])
    await click(action('org.a', 'keep'))
    expect(action('org.a', 'keep').exists()).toBe(false)
    await click(action('org.a', 'remove'))
    await click(action('org.a', 'remove'))
    expect(calls).toEqual([['UninstallPlugin', 'org.a']])
    expect(find('luz-plugin-org.a').exists()).toBe(false)
    expect(find('luz-plugins-notice').text()).toBe('Psalms was removed.')
    expect(document.activeElement).toBe(find('luz-plugins-install').element)
  })

  it('installs from a file, and says why it did not', async () => {
    handlers.InstallLocalPluginInteractive = () => { throw { code: 'ERR_PLUGIN_SIGNATURE', message: 'sig /home/x' } }
    await click(find('luz-plugins-install'))
    expect(find('luz-plugins-problem').text()).toBe('This package was not installed: it is damaged, or Luz Writer does not know its publisher.')
    handlers.InstallLocalPluginInteractive = () => { throw { code: 'ERR_VALIDATION_FAILED', message: 'this is not a plugin package' } }
    await click(find('luz-plugins-install'))
    expect(find('luz-plugins-problem').text()).toBe('This is not a plugin package.')
    handlers.InstallLocalPluginInteractive = () => { throw { code: 'ERR_PATH_TRAVERSAL', message: 'plugins/org.a is not a directory' } }
    await click(find('luz-plugins-install'))
    expect(find('luz-plugins-problem').text()).toBe('Luz Writer cannot use the folder of this plugin on this computer.')
    // A browser takes the focus from a control that is disabled.
    handlers.InstallLocalPluginInteractive = () => { (document.activeElement as HTMLElement).blur(); return null }
    await click(find('luz-plugins-install'))
    expect(document.activeElement).toBe(find('luz-plugins-install').element)
    expect(find('luz-plugins-problem').exists()).toBe(false)
  })

  it('finds plugins in the marketplace and installs or updates them', async () => {
    const entry = (id: string, latestVersion: string) => ({ id, name: id, description: 'd', publisher: 'P', latestVersion, pricingModel: 'paid' })
    handlers.SearchMarketplace = (_q: string, page: number) =>
      page === 1 ? { items: [entry('org.a', '1.1.0'), entry('org.b', '2.0.0')], page, hasMore: true } : { items: [entry('org.c', '1.0.0')], page, hasMore: false }
    handlers.InstallFromMarketplace = (id: string, version: string) => {
      list.push({ ...list[0]!, id, version, name: 'New' })
      return list.at(-1)
    }
    await find('luz-market-query').setValue('x')
    await body().find('form[role="search"]').trigger('submit')
    await flushPromises()
    const button = (id: string) => find(`luz-market-${id}`).find('button')
    expect(button('org.a').text()).toBe('Update')
    expect([button('org.b').text(), button('org.b').attributes('disabled')]).toEqual(['Installed', ''])
    await click(find('luz-market-more'))
    expect(find('luz-market-more').exists()).toBe(false)
    expect(button('org.c').text()).toBe('Install')
    await click(button('org.c'))
    expect(calls.at(-1)).toEqual(['InstallFromMarketplace', 'org.c', '1.0.0'])
    expect(document.activeElement).toBe(action('org.c', 'toggle').element)
    expect(find('luz-plugins-notice').text()).toContain('New 1.0.0 is installed')

    handlers.SearchMarketplace = () => ({ items: [], page: 1, hasMore: false })
    await body().find('form[role="search"]').trigger('submit')
    await flushPromises()
    expect(find('luz-market-none').exists()).toBe(true)
    handlers.SearchMarketplace = () => { throw { code: 'ERR_VALIDATION_FAILED', message: 'this version of Luz Writer has no marketplace yet' } }
    await body().find('form[role="search"]').trigger('submit')
    await flushPromises()
    expect(find('luz-market-problem').text()).toBe('This version of Luz Writer has no marketplace yet.')
  })
})
