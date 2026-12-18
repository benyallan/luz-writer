import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport } from '../../../bridge'
import type { EngineConfiguration, ProjectManifest } from '../../../types/manifest'
import { FakeTypography } from '../../../stores/__tests__/preambleFixtures'
import { useWorkspaceStore } from '../../../stores/workspace'
import EngineConfigEditor from '../EngineConfigEditor.vue'

let t: FakeTypography
let w: VueWrapper

function manifest(engineConfig: EngineConfiguration): ProjectManifest {
  return { schemaVersion: '1.0.0', projectId: 'p', title: 'Book', authors: [], tree: [], compositions: [], exportProfiles: [], engineConfig } as unknown as ProjectManifest
}

const START: EngineConfiguration = { defaultEngine: 'lualatex', preambleOptions: { 'core.babel': 'english' }, customPreambleFile: null }

async function mountEditor(cfg = START): Promise<void> {
  useWorkspaceStore().manifest = manifest(cfg)
  w = mount(EngineConfigEditor)
  await flushPromises()
}

const saves = () => t.calls.filter(([m]) => m === 'TypographyBridge.SaveEngineConfig').map(([, a]) => a[0])
const save = () => w.get('[data-testid="luz-engine-config-save"]')

beforeEach(() => {
  t = new FakeTypography()
  setTransport(t)
  setActivePinia(createPinia())
})

afterEach(() => {
  w?.unmount()
  setTransport(null)
})

describe('EngineConfigEditor (LW-206)', () => {
  it('shows the project engineConfig and saves the edited one with SaveEngineConfig', async () => {
    await mountEditor()
    expect((w.get('[data-testid="luz-opt-core.babel"]').element as HTMLSelectElement).value).toBe('english')
    expect(save().attributes('disabled')).toBeDefined()

    await w.get('[data-testid="luz-preamble-engine"]').setValue('pdflatex')
    await flushPromises()
    await w.get('[data-testid="luz-opt-core.microtype"]').setValue(false)
    expect(w.find('[data-testid="luz-engine-config-dirty"]').exists()).toBe(true)
    await save().trigger('click')
    await flushPromises()
    expect(saves()).toEqual([{ defaultEngine: 'pdflatex', preambleOptions: { 'core.babel': 'english', 'core.microtype': false }, customPreambleFile: null }])
    expect(w.find('[data-testid="luz-engine-config-dirty"]').exists()).toBe(false)
    expect(w.find('[data-testid="luz-engine-config-error"]').exists()).toBe(false)
  })

  it('shows every field problem of an ERR_VALIDATION_FAILED and keeps the draft', async () => {
    t.saveError = {
      code: 'ERR_VALIDATION_FAILED',
      message: 'invalid engine configuration',
      details: [
        { field: 'customPreambleFile', message: 'must end in .tex' },
        { field: 'preambleOptions.core.babel', message: 'invalid value for a select option' },
      ],
    }
    await mountEditor()
    await w.get('[data-testid="luz-opt-core.microtype"]').setValue(false)
    await save().trigger('click')
    await flushPromises()
    expect(w.get('[data-testid="luz-engine-config-error"]').text()).toContain('ERR_VALIDATION_FAILED')
    // Go's message repeats the problems: only the list is shown.
    expect(w.get('[data-testid="luz-engine-config-error"]').text()).not.toContain('invalid engine configuration')
    expect(w.findAll('[data-testid="luz-engine-config-problem"]').map((e) => e.text())).toEqual([
      'customPreambleFile: must end in .tex',
      'preambleOptions.core.babel: invalid value for a select option',
    ])
    expect(w.find('[data-testid="luz-engine-config-dirty"]').exists()).toBe(true)
  })

  it('sends a custom preamble file as a path, and none as null', async () => {
    await mountEditor({ ...START, customPreambleFile: 'preambles/book.tex' })
    await w.get('[data-testid="luz-engine-config-save"]').trigger('click')
    expect(saves()).toEqual([]) // nothing changed
    await w.get('[data-testid="luz-opt-core.microtype"]').setValue(false)
    await save().trigger('click')
    await flushPromises()
    expect((saves()[0] as EngineConfiguration).customPreambleFile).toBe('preambles/book.tex')
  })

  it('follows manifest updates while clean, and Revert drops local edits', async () => {
    await mountEditor()
    useWorkspaceStore().manifest = manifest({ ...START, preambleOptions: { 'core.babel': 'brazilian' } })
    await flushPromises()
    expect((w.get('[data-testid="luz-opt-core.babel"]').element as HTMLSelectElement).value).toBe('brazilian')
    await w.get('[data-testid="luz-opt-core.babel"]').setValue('english')
    await w.get('[data-testid="luz-engine-config-revert"]').trigger('click')
    await flushPromises()
    expect((w.get('[data-testid="luz-opt-core.babel"]').element as HTMLSelectElement).value).toBe('brazilian')
    expect(w.find('[data-testid="luz-engine-config-dirty"]').exists()).toBe(false)
  })
})
