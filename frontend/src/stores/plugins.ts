// Plugins (LW-102): the installed ones, the question about their permissions, their licenses and the
// marketplace. Everything is decided in Go (PluginAndWindowBridge); this store asks the author and
// shows the answer.
//
// A plugin is turned on with the permissions that the author was shown and agreed to (D-54). When Go
// finds one that was not among them, as the plugin was updated meanwhile, the author is asked again.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { PluginAndWindowBridge, toBridgeError, type BridgeError, type marketplace, type plugins } from '../bridge'
import { useInspectorSchema } from '../components/inspector/schema'

export type InstalledPlugin = plugins.InstalledPluginInfo
export type CatalogEntry = marketplace.CatalogEntry

/** What the author must answer before a plugin is turned on. */
export type Question =
  /** agreed: what the author agreed to in an earlier question, which Go has not stored. */
  | { kind: 'permissions'; pluginId: string; permissions: string[]; agreed: string[] }
  | { kind: 'license'; pluginId: string; approved: string[] }

export const usePluginsStore = defineStore('plugins', () => {
  const installed = shallowRef<readonly InstalledPlugin[] | null>(null)
  const question = shallowRef<Question | null>(null)
  const error = ref<BridgeError | null>(null)
  /** What was done last, for the author. */
  const notice = ref('')
  /** One change at a time. */
  const busy = ref(false)

  const byId = (id: string): InstalledPlugin | undefined => installed.value?.find((p) => p.id === id)

  async function fetchInstalled(): Promise<void> {
    installed.value = await PluginAndWindowBridge.ListInstalledPlugins()
  }

  /** Runs one change, unless another is running. The list is loaded again after it, also when it failed. */
  async function change(f: () => Promise<void>): Promise<void> {
    if (busy.value) return
    busy.value = true
    error.value = null
    notice.value = ''
    try {
      await f()
    } catch (e) {
      error.value = toBridgeError(e)
    }
    try {
      await fetchInstalled()
    } catch (e) {
      error.value ??= toBridgeError(e)
    }
    busy.value = false
  }

  /** change, for what the Inspector shows: its schema has the properties of the plugins. */
  async function changePlugins(f: () => Promise<void>): Promise<void> {
    if (busy.value) return
    await change(f)
    await useInspectorSchema().refresh()
  }

  const load = (): Promise<void> => change(async () => {})

  function installedNotice(p: InstalledPlugin): string {
    return p.enabled ? `${p.name} ${p.version} is installed.` : `${p.name} ${p.version} is installed. Turn it on to use it.`
  }

  const installFile = (): Promise<void> => changePlugins(async () => {
    const p = await PluginAndWindowBridge.InstallLocalPluginInteractive()
    if (p) notice.value = installedNotice(p)
  })

  const installFromMarketplace = (entry: CatalogEntry): Promise<void> => changePlugins(async () => {
    notice.value = installedNotice(await PluginAndWindowBridge.InstallFromMarketplace(entry.id, entry.latestVersion))
  })

  async function turnOn(pluginId: string, approved: string[]): Promise<void> {
    try {
      await PluginAndWindowBridge.SetPluginEnabled(pluginId, true, approved)
      question.value = null
    } catch (e) {
      const err = toBridgeError(e)
      const missing = (err.details as { permissions?: string[] } | undefined)?.permissions
      if (err.code === 'ERR_PERMISSION_DENIED' && missing?.length) {
        question.value = { kind: 'permissions', pluginId, permissions: missing, agreed: approved }
      } else if (err.code === 'ERR_LICENSE_REQUIRED') {
        question.value = { kind: 'license', pluginId, approved }
      } else {
        question.value = null
        throw err
      }
    }
  }

  /** Turns a plugin on, after the question about what it asks for and the author has not approved. */
  async function enable(pluginId: string): Promise<void> {
    const p = byId(pluginId)
    if (!p || busy.value) return
    const permissions = p.permissions.filter((x) => !p.approvedPermissions.includes(x))
    if (permissions.length > 0) {
      error.value = null
      notice.value = ''
      question.value = { kind: 'permissions', pluginId, permissions, agreed: [] }
      return
    }
    await changePlugins(() => turnOn(pluginId, []))
  }

  /** The author agrees to what the question shows. */
  async function approve(): Promise<void> {
    const q = question.value
    if (q?.kind === 'permissions') await changePlugins(() => turnOn(q.pluginId, [...q.agreed, ...q.permissions]))
  }

  /** Activates the license that the question asks for, and turns the plugin on. */
  async function activate(token: string): Promise<void> {
    const q = question.value
    if (q?.kind !== 'license') return
    await changePlugins(async () => {
      await PluginAndWindowBridge.ActivatePluginLicense(q.pluginId, token)
      await turnOn(q.pluginId, q.approved)
      if (question.value?.kind === 'license') throw { code: 'ERR_LICENSE_REQUIRED', message: 'not accepted' }
    })
  }

  /** Leaves the question: the plugin stays off. Not while its answer is on the way. */
  function cancel(): void {
    if (busy.value) return
    question.value = null
    error.value = null
  }

  const disable = (pluginId: string): Promise<void> =>
    changePlugins(() => PluginAndWindowBridge.SetPluginEnabled(pluginId, false, []))

  const uninstall = (pluginId: string): Promise<void> => changePlugins(async () => {
    const name = byId(pluginId)?.name ?? pluginId
    await PluginAndWindowBridge.UninstallPlugin(pluginId)
    notice.value = `${name} was removed.`
  })

  // The marketplace.
  const found = shallowRef<readonly CatalogEntry[] | null>(null)
  const searching = ref(false)
  const searchError = ref<BridgeError | null>(null)
  const page = ref(0)
  const more = ref(false)
  let query = ''
  let latest = 0

  async function fetchPage(n: number): Promise<void> {
    const call = ++latest
    searching.value = true
    searchError.value = null
    try {
      const got = await PluginAndWindowBridge.SearchMarketplace(query, n)
      if (call !== latest) return
      const before = n === 1 ? [] : (found.value ?? [])
      // The catalog may change between two pages: an entry must not be there twice.
      found.value = [...before, ...got.items.filter((e) => !before.some((b) => b.id === e.id))]
      page.value = n
      more.value = got.hasMore
    } catch (e) {
      if (call === latest) searchError.value = toBridgeError(e)
    } finally {
      if (call === latest) searching.value = false
    }
  }

  function search(q: string): Promise<void> {
    query = q.trim()
    found.value = null
    more.value = false
    return fetchPage(1)
  }

  const searchMore = async (): Promise<void> => {
    if (more.value && !searching.value) await fetchPage(page.value + 1)
  }

  /** Forgets what was shown: the next time starts anew. */
  function reset(): void {
    latest += 1
    question.value = null
    error.value = null
    notice.value = ''
    found.value = null
    searching.value = false
    searchError.value = null
    more.value = false
  }

  const asked = computed<InstalledPlugin | undefined>(() => (question.value ? byId(question.value.pluginId) : undefined))

  return {
    installed, question, asked, error, notice, busy, found, searching, searchError, more,
    byId, load, installFile, installFromMarketplace, enable, approve, activate, cancel, disable, uninstall, search, searchMore, reset,
  }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(usePluginsStore, import.meta.hot))
