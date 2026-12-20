import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, ref } from 'vue'
import { setTransport } from '../../../bridge'
import { SOLVE_DELAY_MS, type PreambleConfig } from '../../../stores/preamble'
import { ENGINES, FakeTypography } from '../../../stores/__tests__/preambleFixtures'
import PreambleForm from '../PreambleForm.vue'

let t: FakeTypography
let w: VueWrapper
const model = ref<PreambleConfig>({ engineId: 'lualatex', preambleSource: 'solver', customPreamblePath: '', preambleValues: {} })

/** Host that owns the v-model, like the profile editor will. */
const Host = defineComponent({
  setup: () => () => h(PreambleForm, { modelValue: model.value, 'onUpdate:modelValue': (v: PreambleConfig) => (model.value = v) }),
})

async function mountForm(start: Partial<PreambleConfig> = {}): Promise<void> {
  model.value = { engineId: 'lualatex', preambleSource: 'solver', customPreamblePath: '', preambleValues: {}, ...start }
  w = mount(Host)
  await flushPromises()
}

const opt = (id: string) => w.get(`[data-testid="luz-opt-${id}"]`)

beforeEach(() => {
  t = new FakeTypography()
  setTransport(t)
  setActivePinia(createPinia())
})

afterEach(() => {
  w?.unmount()
  vi.useRealTimers()
  setTransport(null)
})

describe('PreambleForm', () => {
  it('generates fields from the catalog, grouped by category, hidden ones left out', async () => {
    await mountForm()
    expect(w.findAll('fieldset[data-testid^="luz-preamble-group-"] legend').map((l) => l.text())).toEqual([
      'Document',
      'Fonts',
      'Language',
      'Typography',
    ])
    expect(w.findAll('[data-testid="luz-preamble-option"]').map((e) => e.attributes('data-option-id'))).toEqual([
      'core.document_class',
      'core.fontspec',
      'core.main_font',
      'core.babel',
      'core.microtype',
      'x.size',
    ])
    expect((opt('core.babel').element as HTMLSelectElement).value).toBe('brazilian')
    expect((opt('core.microtype').element as HTMLInputElement).checked).toBe(true)
    expect(t.solves()).toEqual([['lualatex', {}]])
    expect(w.findAll('[data-testid="luz-solver-package"]').length).toBeGreaterThan(0)
  })

  it('value changes trigger one SolvePreamble per 250 ms burst', async () => {
    await mountForm()
    vi.useFakeTimers()
    await opt('core.babel').setValue('english')
    vi.advanceTimersByTime(100)
    await opt('core.microtype').setValue(false)
    vi.advanceTimersByTime(100)
    await opt('core.document_class').setValue('article')
    await opt('x.size').setValue('12')
    expect(t.count('SolvePreamble')).toBe(1)
    vi.advanceTimersByTime(SOLVE_DELAY_MS)
    await flushPromises()
    expect(t.solves().slice(1)).toEqual([
      ['lualatex', { 'core.babel': 'english', 'core.microtype': false, 'core.document_class': 'article', 'x.size': 12 }],
    ])
    expect(model.value.preambleValues).toEqual({ 'core.babel': 'english', 'core.microtype': false, 'core.document_class': 'article', 'x.size': 12 })
    // The conflict from the solver is shown read-only.
    expect(w.get('[data-testid="luz-solver-issue"]').attributes('data-severity')).toBe('conflict')
    expect(w.get('[data-testid="luz-solver-issue"]').text()).toContain('Document class conflicts with Microtypography')
  })

  it('reset removes a value and re-solves', async () => {
    await mountForm({ preambleValues: { 'core.babel': 'english' } })
    vi.useFakeTimers()
    await w.get('[data-testid="luz-opt-reset-core.babel"]').trigger('click')
    expect(model.value.preambleValues).toEqual({})
    vi.advanceTimersByTime(SOLVE_DELAY_MS)
    await flushPromises()
    expect(t.solves().at(-1)).toEqual(['lualatex', {}])
  })

  it('disables unavailable engines with a reason', async () => {
    await mountForm()
    const xe = w.get('[data-testid="luz-preamble-engine-xelatex"]')
    expect(xe.attributes('disabled')).toBeDefined()
    expect(xe.attributes('title')).toBe('XeLaTeX is not installed on this computer')
    expect(xe.text()).toContain('not installed')
    expect(w.get('[data-testid="luz-preamble-engine-lualatex"]').attributes('disabled')).toBeUndefined()
  })

  it('Detect again enables an engine installed meanwhile and says what it found (LW-189)', async () => {
    await mountForm()
    const button = w.get('[data-testid="luz-preamble-detect"]')
    const detected = () => w.get('[data-testid="luz-preamble-detected"]').text()
    t.refreshed = ENGINES.map((e) => ({ ...e, available: true }))
    await button.trigger('click')
    await flushPromises()
    expect(t.count('RefreshEngines')).toBe(1)
    expect(button.attributes('disabled')).toBeUndefined()
    expect(w.get('[data-testid="luz-preamble-engine-xelatex"]').attributes('disabled')).toBeUndefined()
    expect(detected()).toBe('Found: LuaLaTeX, XeLaTeX, pdfLaTeX')

    t.refreshed = ENGINES.map((e) => ({ ...e, available: false }))
    await button.trigger('click')
    await flushPromises()
    expect(detected()).toContain('No TeX engine was found')

    t.refreshed = { code: 'ERR_INTERNAL', message: 'boom' }
    await button.trigger('click')
    await flushPromises()
    expect(detected()).toBe('')
    expect(w.get('[data-testid="luz-preamble-load-error"]').text()).toContain('boom')
    expect(button.attributes('disabled')).toBeUndefined()
    // Retry detects again; it does not read the old list (LW-257).
    t.refreshed = ENGINES
    await w.get('[data-testid="luz-preamble-load-error"] button').trigger('click')
    await flushPromises()
    expect([t.count('RefreshEngines'), t.count('ListEngines')]).toEqual([4, 1])
    expect(w.find('[data-testid="luz-preamble-load-error"]').exists()).toBe(false)
    // Looking for engines never edits the profile.
    expect(model.value.engineId).toBe('lualatex')
  })

  it('switching engine keeps compatible values, lists dropped ones and disables their fields', async () => {
    await mountForm({ preambleValues: { 'core.main_font': 'TeX Gyre Pagella', 'core.babel': 'english' } })
    await w.get('[data-testid="luz-preamble-engine"]').setValue('pdflatex')
    await flushPromises()
    expect(model.value.engineId).toBe('pdflatex')
    expect(model.value.preambleValues).toEqual({ 'core.babel': 'english' })
    expect(w.findAll('[data-testid="luz-preamble-dropped-item"]').map((e) => e.text())).toEqual([
      'Main font — needs OpenType fonts (lualatex/xelatex)',
    ])
    expect(opt('core.main_font').attributes('disabled')).toBeDefined()
    expect(w.get('[data-testid="luz-opt-disabled-core.fontspec"]').text()).toContain('OpenType')
    // The switch solved once, on the new engine; no extra debounced solve follows.
    vi.useFakeTimers()
    vi.advanceTimersByTime(SOLVE_DELAY_MS * 2)
    await flushPromises()
    expect(t.solves().map(([e]) => e)).toEqual(['lualatex', 'pdflatex'])
    await w.get('[data-testid="luz-preamble-dropped-dismiss"]').trigger('click')
    expect(w.find('[data-testid="luz-preamble-dropped"]').exists()).toBe(false)
  })

  it('a solve of the old engine finishing after an engine switch is ignored (LW-206)', async () => {
    await mountForm()
    vi.useFakeTimers()
    t.hold = true
    await opt('core.babel').setValue('english')
    vi.advanceTimersByTime(SOLVE_DELAY_MS)
    await flushPromises()
    expect(t.held).toHaveLength(1) // lualatex solve in flight
    await w.get('[data-testid="luz-preamble-engine"]').setValue('pdflatex')
    await flushPromises()
    expect(t.held).toHaveLength(2) // the switch's pdflatex solve
    t.held[1]!()
    await flushPromises()
    expect(opt('core.main_font').attributes('disabled')).toBeDefined()
    t.held[0]!() // the old lualatex answer arrives last
    await flushPromises()
    expect(model.value.engineId).toBe('pdflatex')
    expect(opt('core.main_font').attributes('disabled')).toBeDefined()
  })

  it('a dimension that Go would reject is flagged and not sent (LW-206)', async () => {
    t.extraCatalog = [{ id: 'x.indent', namespace: 'x', category: 'typography', label: 'Indent', control: 'dimension', defaultValue: '', weight: 270, emitByEngine: {} }]
    await mountForm()
    await opt('x.indent').setValue('12 points')
    expect(w.get('[data-testid="luz-opt-invalid-x.indent"]').text()).toContain('Not a TeX dimension')
    expect((opt('x.indent').element as HTMLInputElement).value).toBe('12 points')
    expect(opt('x.indent').attributes('aria-invalid')).toBe('true')
    expect(model.value.preambleValues).toEqual({})

    await opt('x.indent').setValue(' 1.5em ')
    expect(w.find('[data-testid="luz-opt-invalid-x.indent"]').exists()).toBe(false)
    expect(model.value.preambleValues).toEqual({ 'x.indent': '1.5em' })
    for (const ok of ['12pt', '-2.5cm', '.5in', '3sp']) {
      await opt('x.indent').setValue(ok)
      expect(model.value.preambleValues['x.indent']).toBe(ok)
    }
  })

  it('custom preamble file is exclusive with the generated options (G-08)', async () => {
    await mountForm({ preambleValues: { 'core.babel': 'english' } })
    await w.get('[data-testid="luz-preamble-source-custom"]').setValue(true)
    expect(model.value.preambleSource).toBe('custom_file')
    await w.get('[data-testid="luz-preamble-custom-path"]').setValue('preambles/mine.tex')
    expect(model.value.customPreamblePath).toBe('preambles/mine.tex')
    expect(w.get('fieldset[data-testid="luz-preamble-group-language"]').attributes('disabled')).toBeDefined()
    expect(model.value.preambleValues).toEqual({ 'core.babel': 'english' })
    await w.get('[data-testid="luz-preamble-source-generated"]').setValue(true)
    expect(model.value.preambleSource).toBe('solver')
  })

  it('keeps plugin_preset when going back to generated options, and notes the preset', async () => {
    await mountForm({ preambleSource: 'plugin_preset' })
    expect(w.find('[data-testid="luz-preamble-preset-note"]').exists()).toBe(true)
    await w.get('[data-testid="luz-preamble-source-custom"]').setValue(true)
    expect(model.value.preambleSource).toBe('custom_file')
    model.value = { ...model.value, preambleSource: 'plugin_preset' }
    await flushPromises()
    await w.get('[data-testid="luz-preamble-source-generated"]').setValue(true)
    expect(model.value.preambleSource).toBe('plugin_preset')
  })

  it('never calls SaveEngineConfig (the host saves the profile)', async () => {
    await mountForm()
    await opt('core.babel').setValue('english')
    await w.get('[data-testid="luz-preamble-engine"]').setValue('pdflatex')
    await flushPromises()
    expect(t.calls.some(([m]) => m.includes('Save'))).toBe(false)
  })
})
