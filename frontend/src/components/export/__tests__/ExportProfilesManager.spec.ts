import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport, type Transport } from '../../../bridge'
import type { ProjectManifest } from '../../../types/manifest'
import { DEFAULT_GEOMETRY, useExportProfilesStore, type ExportProfile } from '../../../stores/exportProfiles'
import { useWorkspaceStore } from '../../../stores/workspace'
import { useLayoutStore } from '../../../stores/layout'
import { CATALOG, ENGINES, solve } from '../../../stores/__tests__/preambleFixtures'
import { resolveTabKind } from '../../layout/tabRegistry'
import ExportProfilesManager from '../ExportProfilesManager.vue'
import PreambleFormTab from '../PreambleFormTab.vue'
import App from '../../../App.vue'

const MERGED = { id: '01JMERGED00000000000000000', name: 'Whole book', mode: 'merged', selection: { strategy: 'all', nodeIds: [], respectExcludeFlag: true } }
const PRINT: ExportProfile = {
  id: '01JPROFILE0000000000000000',
  name: 'Print',
  slug: 'print',
  enabledInBatch: true,
  compositionId: MERGED.id,
  targetFormat: 'pdf',
  outputPattern: 'exports/{projectSlug}-{profileSlug}.pdf',
  engineId: 'lualatex',
  preambleSource: 'solver',
  pageGeometry: { ...DEFAULT_GEOMETRY },
}

function manifest(profiles: ExportProfile[]): ProjectManifest {
  return {
    schemaVersion: '1.0.0',
    projectId: 'p',
    title: 'Book',
    authors: [],
    tree: [{ id: 'n1', title: 'Chapter', slug: 'chapter', role: 'chapter', hasContent: true, excludeFromDefaultBuild: false, children: [] }],
    compositions: [MERGED],
    exportProfiles: profiles,
  } as unknown as ProjectManifest
}

class FakeTransport implements Transport {
  calls: [string, unknown[]][] = []
  call<T>(method: string, args: unknown[]): Promise<T> {
    this.calls.push([method, args])
    if (method === 'TypographyBridge.ListEngines') return Promise.resolve(ENGINES as T)
    if (method === 'TypographyBridge.GetPreambleCatalog') return Promise.resolve(CATALOG as T)
    if (method === 'TypographyBridge.SolvePreamble') return Promise.resolve(solve(args[0] as string, args[1] as Record<string, unknown>) as T)
    if (method === 'ProjectBridge.GetActiveProject') return Promise.reject({ code: 'ERR_PROJECT_NOT_OPEN', message: 'x' })
    return Promise.resolve(undefined as T)
  }
  on(): () => void {
    return () => {}
  }
  saves(): ExportProfile[][] {
    return this.calls.filter(([m]) => m === 'ExportBridge.SaveExportProfiles').map(([, a]) => a[0] as ExportProfile[])
  }
}

let t: FakeTransport
const mounted: VueWrapper[] = []

async function mountManager(profiles: ExportProfile[] = [PRINT]): Promise<VueWrapper> {
  useWorkspaceStore().manifest = manifest(profiles)
  const w = mount(ExportProfilesManager)
  mounted.push(w)
  await flushPromises()
  return w
}

const items = (w: VueWrapper) => w.findAll('[data-testid="luz-export-profile-item"] .luz-export__name').map((e) => e.text())

beforeEach(() => {
  t = new FakeTransport()
  setTransport(t)
  setActivePinia(createPinia())
})

afterEach(() => {
  for (const w of mounted.splice(0)) w.unmount()
  setTransport(null)
})

describe('ExportProfilesManager', () => {
  it('lists profiles and edits the selected one; Save calls SaveExportProfiles', async () => {
    const w = await mountManager()
    expect(items(w)).toEqual(['Print'])
    await w.get('[data-testid="luz-profile-name"]').setValue('Impressão A5')
    // A saved profile keeps its slug, so its output file name does not change (LW-208).
    expect(w.get('[data-testid="luz-profile-slug"]').element).toHaveProperty('value', 'print')
    await w.get('[data-testid="luz-profile-slug"]').setValue('impressao-a5')
    await w.get('[data-testid="luz-profile-trimWidthMm"]').setValue('140')
    await w.get('[data-testid="luz-profile-trimWidthMm"]').trigger('change')
    await w.get('[data-testid="luz-export-save"]').trigger('click')
    await flushPromises()
    expect(t.saves()).toHaveLength(1)
    expect(t.saves()[0]![0]).toMatchObject({ name: 'Impressão A5', slug: 'impressao-a5', pageGeometry: { trimWidthMm: 140 } })
  })

  it('does not export while composition changes are not saved (LW-285)', async () => {
    const w = await mountManager()
    const run = () => w.get<HTMLButtonElement>('[data-testid="luz-batch-run"]').element.disabled
    const warned = () => w.find('[data-testid="luz-batch-compositions-dirty"]').exists()
    await w.get('[data-testid="luz-export-section-export"]').trigger('click')
    await flushPromises()
    expect(warned()).toBe(false)
    expect(run()).toBe(false)
    await w.get('[data-testid="luz-export-section-compositions"]').trigger('click')
    await w.get('[data-testid="luz-composition-name"]').setValue('Mine')
    await w.get('[data-testid="luz-export-section-export"]').trigger('click')
    await flushPromises()
    expect(warned()).toBe(true)
    expect(run()).toBe(true)
    await w.get('[data-testid="luz-export-section-compositions"]').trigger('click')
    expect(w.get<HTMLInputElement>('[data-testid="luz-composition-name"]').element.value).toBe('Mine')
  })

  it('creates, duplicates and deletes', async () => {
    const w = await mountManager()
    await w.get('[data-testid="luz-export-add"]').trigger('click')
    expect(items(w)).toEqual(['Print', 'New PDF'])
    await w.get('[data-testid="luz-export-duplicate"]').trigger('click')
    expect(items(w)).toEqual(['Print', 'New PDF', 'New PDF (copy)'])
    expect(w.get('[data-testid="luz-profile-slug"]').element).toHaveProperty('value', 'new-pdf-2')
    await w.get('[data-testid="luz-export-delete"]').trigger('click')
    await w.get('[data-testid="luz-export-delete"]').trigger('click')
    expect(items(w)).toEqual(['Print', 'New PDF'])
  })

  it('derives the slug from the name only for a profile not saved yet (LW-208)', async () => {
    const w = await mountManager()
    await w.get('[data-testid="luz-export-add"]').trigger('click')
    await w.get('[data-testid="luz-profile-name"]').setValue('Þór Ebook')
    expect(w.get('[data-testid="luz-profile-slug"]').element).toHaveProperty('value', 'thor-ebook')
    await w.get('[data-testid="luz-profile-slug"]').setValue('mine')
    await w.get('[data-testid="luz-profile-name"]').setValue('Other')
    expect(w.get('[data-testid="luz-profile-slug"]').element).toHaveProperty('value', 'mine')
  })

  it('hints a slug over 64 characters before Go rejects it (LW-208)', async () => {
    const w = await mountManager()
    await w.get('[data-testid="luz-profile-slug"]').setValue('a'.repeat(65))
    expect(w.get('[data-testid="luz-profile-slug-hint"]').text()).toContain('at most 64')
    expect(w.get('[data-testid="luz-export-save"]').attributes('disabled')).toBeDefined()
  })

  it('shows a duplicate slug hint and blocks Save', async () => {
    const w = await mountManager()
    await w.get('[data-testid="luz-export-add"]').trigger('click')
    await w.get('[data-testid="luz-profile-slug"]').setValue('print')
    expect(w.get('[data-testid="luz-profile-slug-hint"]').text()).toContain('already used')
    expect(w.get('[data-testid="luz-export-save"]').attributes('disabled')).toBeDefined()
  })

  it('keeps the list and shows the error when Go rejects the save', async () => {
    const w = await mountManager()
    t.call = function <T>(method: string, args: unknown[]): Promise<T> {
      this.calls.push([method, args])
      if (method === 'ExportBridge.SaveExportProfiles') return Promise.reject({ code: 'ERR_VALIDATION_FAILED', message: 'bad' })
      return Promise.resolve(undefined as T)
    }
    await w.get('[data-testid="luz-export-add"]').trigger('click')
    await w.get('[data-testid="luz-export-save"]').trigger('click')
    await flushPromises()
    expect(useWorkspaceStore().lastError?.code).toBe('ERR_VALIDATION_FAILED')
    expect(items(w)).toEqual(['Print', 'New PDF'])
    expect(w.find('[data-testid="luz-export-dirty"]').exists()).toBe(true)
  })

  it('embeds the preamble form; its edits go into the profile', async () => {
    const w = await mountManager()
    await w.get('[data-testid="luz-opt-core.babel"]').setValue('english')
    expect(useExportProfilesStore().draft[0]!.preambleValues).toEqual({ 'core.babel': 'english' })
    await w.get('[data-testid="luz-profile-format"]').setValue('epub')
    expect(w.find('[data-testid="luz-preamble-form"]').exists()).toBe(false)
    expect(useExportProfilesStore().draft[0]!.outputPattern).toBe('exports/{projectSlug}-{profileSlug}.epub')
  })

  it('hosts the compositions editor and the (empty) preset gallery', async () => {
    const w = await mountManager()
    expect(w.find('[data-testid="luz-preset-empty"]').exists()).toBe(true)
    await w.get('[data-testid="luz-export-section-compositions"]').trigger('click')
    expect(w.find('[data-testid="luz-compositions"]').exists()).toBe(true)
    expect(w.find('[data-testid="luz-export-save"]').exists()).toBe(false)
  })

  it('opens the profile typesetting in a preamble-form tab', async () => {
    const w = await mountManager()
    await w.get('[data-testid="luz-profile-open-preamble"]').trigger('click')
    const tabs = JSON.stringify(useLayoutStore().root)
    expect(tabs).toContain('"kind":"preamble-form"')
    expect(tabs).toContain(`"targetId":"${PRINT.id}"`)
  })

  it('shows an empty state with no profiles', async () => {
    const w = await mountManager([])
    expect(w.find('[data-testid="luz-export-empty"]').exists()).toBe(true)
  })
})

describe('PreambleFormTab', () => {
  it('edits the shared draft of its profile and saves the list', async () => {
    useWorkspaceStore().manifest = manifest([PRINT])
    const tab = { id: 'tp', kind: 'preamble-form' as const, targetId: PRINT.id, title: 'x', pinned: false }
    const w = mount(PreambleFormTab, { props: { tab, groupId: 'g' } })
    mounted.push(w)
    await flushPromises()
    await w.get('[data-testid="luz-opt-core.babel"]').setValue('english')
    expect(useExportProfilesStore().get(PRINT.id)!.preambleValues).toEqual({ 'core.babel': 'english' })
    await w.get('[data-testid="luz-preamble-tab-save"]').trigger('click')
    await flushPromises()
    expect(t.saves()[0]![0]!.preambleValues).toEqual({ 'core.babel': 'english' })
  })

  it('says so when the profile is gone', async () => {
    useWorkspaceStore().manifest = manifest([])
    const w = mount(PreambleFormTab, { props: { tab: { id: 'tp', kind: 'preamble-form', targetId: 'gone', title: 'x', pinned: false }, groupId: 'g' } })
    mounted.push(w)
    expect(w.find('[data-testid="luz-preamble-tab-missing"]').exists()).toBe(true)
  })
})

describe('App', () => {
  it('registers export-profiles and preamble-form tab kinds', () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const w = mount(App, { global: { plugins: [pinia] } })
    mounted.push(w)
    expect(resolveTabKind('export-profiles')).not.toBeNull()
    expect(resolveTabKind('preamble-form')).not.toBeNull()
  })
})
