import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport } from '../../../bridge'
import type { EngineConfiguration, ProjectManifest } from '../../../types/manifest'
import { FakeTypography } from '../../../stores/__tests__/preambleFixtures'
import { useWorkspaceStore } from '../../../stores/workspace'
import { useEngineConfigStore } from '../../../stores/engineConfig'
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

  it('with no engine set, saves the one the form shows (LW-218)', async () => {
    await mountEditor({ ...START, defaultEngine: '' })
    const shown = (w.get('[data-testid="luz-preamble-engine"]').element as HTMLSelectElement).value
    expect(shown).toBe('lualatex')
    await w.get('[data-testid="luz-opt-core.microtype"]').setValue(false)
    await save().trigger('click')
    await flushPromises()
    expect((saves()[0] as EngineConfiguration).defaultEngine).toBe(shown)
  })

  it('does not save a custom file with no path (LW-218)', async () => {
    await mountEditor()
    await w.get('[data-testid="luz-preamble-source-custom"]').setValue(true)
    expect(w.get('[data-testid="luz-engine-config-invalid"]').text()).toBe('Choose the preamble file.')
    expect(save().attributes('disabled')).toBeDefined()
    await w.get('[data-testid="luz-preamble-custom-path"]').setValue('   ')
    expect(save().attributes('disabled')).toBeDefined()
    await w.get('[data-testid="luz-preamble-custom-path"]').setValue(' preambles/mine.tex ')
    expect(w.find('[data-testid="luz-engine-config-invalid"]').exists()).toBe(false)
    await save().trigger('click')
    await flushPromises()
    expect((saves()[0] as EngineConfiguration).customPreambleFile).toBe('preambles/mine.tex')
  })

  it('keeps unsaved edits when the editor is closed and opened again (LW-218)', async () => {
    await mountEditor()
    await w.get('[data-testid="luz-opt-core.babel"]').setValue('brazilian')
    w.unmount()
    // A manifest that arrives meanwhile does not drop them.
    useWorkspaceStore().manifest = manifest({ ...START })
    w = mount(EngineConfigEditor)
    await flushPromises()
    expect((w.get('[data-testid="luz-opt-core.babel"]').element as HTMLSelectElement).value).toBe('brazilian')
    expect(w.find('[data-testid="luz-engine-config-dirty"]').exists()).toBe(true)
  })

  it('an edit made while saving stays unsaved (LW-218)', async () => {
    await mountEditor()
    const store = useEngineConfigStore()
    store.update({ ...store.draft, engineId: 'pdflatex' })
    const saving = store.save()
    store.update({ ...store.draft, engineId: 'xelatex' })
    await saving
    expect((saves()[0] as EngineConfiguration).defaultEngine).toBe('pdflatex')
    expect(store.dirty).toBe(true)
    expect(store.draft.engineId).toBe('xelatex')
  })

  it('unsaved edits refuse a project switch; another project drops them (LW-218)', async () => {
    await mountEditor()
    const workspace = useWorkspaceStore()
    const store = useEngineConfigStore()
    store.update({ ...store.draft, engineId: 'pdflatex' })
    await workspace.closeProject()
    expect(workspace.lastError?.message).toContain('Unsaved typesetting defaults')
    expect(t.calls.map(([m]) => m)).not.toContain('ProjectBridge.CloseProject')

    t.emit('project:manifest-updated', { ...manifest({ ...START, defaultEngine: 'xelatex' }), projectId: 'other' })
    expect(store.dirty).toBe(false)
    expect(store.draft.engineId).toBe('xelatex')
  })

  it('a save that ends after another project opened changes nothing there (LW-264)', async () => {
    for (const error of [{ code: 'ERR_INTERNAL', message: 'x' }, null]) {
      setActivePinia(createPinia())
      await mountEditor()
      const store = useEngineConfigStore()
      store.update({ ...store.draft, engineId: 'pdflatex' })
      t.saveError = error
      const saving = store.save()
      // Another window opens a project, and the author edits it before the save ends.
      t.emit('project:manifest-updated', { ...manifest({ ...START, defaultEngine: 'xelatex' }), projectId: 'other' })
      store.update({ ...store.draft, engineId: 'lualatex' })
      await saving
      expect(store.error).toBeNull()
      expect(store.dirty).toBe(true)
      expect(store.saving).toBe(false)
      w.unmount()
    }
  })
})
