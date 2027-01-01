import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport } from '../../bridge'
import { usePluginsStore, type InstalledPlugin } from '../plugins'

const plugin = (o: Partial<InstalledPlugin> = {}): InstalledPlugin => ({
  id: 'org.a', name: 'Psalms', version: '1.0.0', publisher: 'P', enabled: false, permissions: [], approvedPermissions: [], source: 'local-fs', ...o,
}) as InstalledPlugin

let list: InstalledPlugin[]
let calls: [string, ...unknown[]][]
let handlers: Record<string, (...args: never[]) => unknown>

beforeEach(() => {
  setActivePinia(createPinia())
  list = [plugin()]
  calls = []
  handlers = {}
  setTransport({
    call: async <T>(method: string, args: unknown[]) => {
      const name = method.replace('PluginAndWindowBridge.', '')
      if (name !== 'ListInstalledPlugins' && name !== 'GetInspectorSchema') calls.push([name, ...args])
      if (handlers[name]) return (await handlers[name](...(args as never[]))) as T
      if (name === 'ListInstalledPlugins') return structuredClone(list) as T
      if (name === 'GetInspectorSchema') return [] as T
      if (name === 'SetPluginEnabled') return void (list = list.map((p) => plugin({ ...p, enabled: args[1] as boolean }))) as T
      throw { code: 'ERR_INTERNAL', message: `unexpected call ${method}` }
    },
    on: () => () => {},
  })
})
afterEach(() => setTransport(null))

async function loaded() {
  const s = usePluginsStore()
  await s.load()
  return s
}

describe('usePluginsStore (LW-102)', () => {
  it('turns a plugin on at once when it asks for nothing new, and off again', async () => {
    list = [plugin({ permissions: ['workspace:read'], approvedPermissions: ['workspace:read'] })]
    const s = await loaded()
    await s.enable('org.a')
    expect(s.question).toBeNull()
    expect(s.byId('org.a')!.enabled).toBe(true)
    await s.disable('org.a')
    expect(s.byId('org.a')!.enabled).toBe(false)
    expect(calls).toEqual([['SetPluginEnabled', 'org.a', true, []], ['SetPluginEnabled', 'org.a', false, []]])
  })

  it('asks for what is not approved, and sends only what was shown', async () => {
    list = [plugin({ permissions: ['workspace:read', 'network:https'], approvedPermissions: ['workspace:read'] })]
    const s = await loaded()
    await s.enable('org.a')
    expect(calls).toEqual([])
    expect(s.question).toEqual({ kind: 'permissions', pluginId: 'org.a', permissions: ['network:https'], agreed: [] })
    s.cancel()
    expect(s.question).toBeNull()
    expect(calls).toEqual([])
    await s.enable('org.a')
    await s.approve()
    expect(calls).toEqual([['SetPluginEnabled', 'org.a', true, ['network:https']]])
    expect(s.question).toBeNull()
  })

  it('asks again when the plugin asks for more than it did, and keeps the first answer', async () => {
    list = [plugin({ permissions: ['workspace:read'] })]
    const s = await loaded()
    // Go stores nothing when it refuses, and names only what this call lacks.
    const declared = ['workspace:read', 'fs:export-write']
    let licensed = false
    handlers.SetPluginEnabled = (_id: string, _on: boolean, approved: string[]) => {
      const permissions = declared.filter((p) => !approved.includes(p))
      if (permissions.length > 0) throw { code: 'ERR_PERMISSION_DENIED', message: 'm', details: { permissions } }
      if (!licensed) throw { code: 'ERR_LICENSE_REQUIRED', message: 'm' }
    }
    handlers.ActivatePluginLicense = () => { licensed = true }
    await s.enable('org.a')
    await s.approve()
    expect(s.question).toMatchObject({ kind: 'permissions', permissions: ['fs:export-write'] })
    expect(s.error).toBeNull()
    await s.approve()
    expect(s.question?.kind).toBe('license')
    await s.activate('x')
    expect(s.question).toBeNull()
    expect(calls.at(-1)).toEqual(['SetPluginEnabled', 'org.a', true, declared])
  })

  it('asks for a license and keeps what was approved', async () => {
    list = [plugin({ permissions: ['workspace:read'] })]
    const s = await loaded()
    let licensed = false
    handlers.SetPluginEnabled = () => {
      if (!licensed) throw { code: 'ERR_LICENSE_REQUIRED', message: 'm' }
    }
    handlers.ActivatePluginLicense = (_id: string, token: string) => {
      if (token !== 'good') throw { code: 'ERR_LICENSE_REQUIRED', message: 'm' }
      licensed = true
    }
    await s.enable('org.a')
    await s.approve()
    expect(s.question?.kind).toBe('license')
    expect(s.error).toBeNull()
    await s.activate('bad')
    expect(s.question?.kind).toBe('license')
    expect(s.error?.code).toBe('ERR_LICENSE_REQUIRED')
    await s.activate('good')
    expect(s.question).toBeNull()
    expect(s.error).toBeNull()
    expect(calls.at(-1)).toEqual(['SetPluginEnabled', 'org.a', true, ['workspace:read']])
    // A license that is stored but not enough is not a silent failure.
    licensed = false
    handlers.ActivatePluginLicense = () => undefined
    await s.enable('org.a')
    await s.approve()
    await s.activate('good')
    expect(s.error?.code).toBe('ERR_LICENSE_REQUIRED')
  })

  it('loads the Inspector schema again after a change, and the list also after a failure', async () => {
    const s = await loaded()
    let schemas = 0
    handlers.GetInspectorSchema = () => { schemas += 1; return [] }
    handlers.InstallLocalPluginInteractive = () => null
    await s.installFile()
    expect([s.notice, schemas]).toEqual(['', 1]) // cancelled
    handlers.InstallLocalPluginInteractive = () => { list = [plugin(), plugin({ id: 'org.b', name: 'B' })]; return list[1] }
    await s.installFile()
    expect(s.notice).toBe('B 1.0.0 is installed. Turn it on to use it.')
    expect(schemas).toBe(2)
    handlers.UninstallPlugin = () => { list = []; throw { code: 'ERR_VALIDATION_FAILED', message: 'the plugin is not installed' } }
    await s.uninstall('org.a')
    expect(s.error?.code).toBe('ERR_VALIDATION_FAILED')
    expect(s.installed).toEqual([])
  })

  it('runs one change at a time', async () => {
    const s = await loaded()
    let end!: () => void
    handlers.UninstallPlugin = () => new Promise<void>((r) => (end = r))
    const first = s.uninstall('org.a')
    await s.enable('org.a')
    await s.installFile()
    await s.load()
    expect(s.busy).toBe(true)
    expect(calls).toEqual([['UninstallPlugin', 'org.a']])
    end()
    await first
    expect(s.busy).toBe(false)
    expect(s.notice).toBe('Psalms was removed.')
  })

  it('keeps the question while its answer is on the way', async () => {
    list = [plugin({ permissions: ['workspace:read'] })]
    const s = await loaded()
    let end!: () => void
    handlers.SetPluginEnabled = () => new Promise<void>((r) => (end = r))
    await s.enable('org.a')
    const answer = s.approve()
    s.cancel()
    expect(s.question).not.toBeNull()
    end()
    await answer
    expect(s.question).toBeNull()
  })

  it('searches page by page, and a late answer does not replace a newer one', async () => {
    const entry = (id: string) => ({ id, name: id, latestVersion: '1.0.0' })
    const s = usePluginsStore()
    handlers.SearchMarketplace = (_q: string, page: number) =>
      page === 1 ? { items: [entry('a'), entry('b')], page, hasMore: true } : { items: [entry('b'), entry('c')], page, hasMore: false }
    await s.search('  psalm ')
    await s.searchMore()
    await s.searchMore() // there is no third page
    expect(s.found!.map((e) => e.id)).toEqual(['a', 'b', 'c'])
    expect(calls).toEqual([['SearchMarketplace', 'psalm', 1], ['SearchMarketplace', 'psalm', 2]])

    let late!: (v: unknown) => void
    handlers.SearchMarketplace = (q: string) => q === 'slow' ? new Promise((r) => (late = r)) : { items: [entry('new')], page: 1, hasMore: false }
    const slow = s.search('slow')
    await s.search('fast')
    late({ items: [entry('old')], page: 1, hasMore: true })
    await slow
    await flushPromises()
    expect(s.found!.map((e) => e.id)).toEqual(['new'])
    expect([s.more, s.searching]).toEqual([false, false])

    handlers.SearchMarketplace = () => { throw { code: 'ERR_VALIDATION_FAILED', message: 'no marketplace' } }
    await s.search('x')
    expect(s.searchError?.message).toBe('no marketplace')
    expect(s.found).toBeNull()
  })
})
