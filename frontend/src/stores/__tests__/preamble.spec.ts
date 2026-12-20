import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope } from 'vue'
import { setTransport } from '../../bridge'
import { SOLVE_DELAY_MS, categoryLabel, engineUnavailableReason, groupOptions, switchEngine, usePreambleSolver, usePreambleStore } from '../preamble'
import { CATALOG, ENGINES, FakeTypography } from './preambleFixtures'

let t: FakeTypography

beforeEach(() => {
  t = new FakeTypography()
  setTransport(t)
  setActivePinia(createPinia())
})

afterEach(() => {
  vi.useRealTimers()
  setTransport(null)
})

describe('groupOptions', () => {
  it('groups visible options by category, groups and options in weight order', () => {
    const groups = groupOptions(CATALOG as never)
    expect(groups.map((g) => g.category)).toEqual(['document', 'fonts', 'language', 'typography'])
    expect(groups[1]?.options.map((o) => o.id)).toEqual(['core.fontspec', 'core.main_font'])
    expect(groups.flatMap((g) => g.options).some((o) => o.id === 'core.geometry')).toBe(false)
    expect(categoryLabel('fonts')).toBe('Fonts')
    expect(categoryLabel('plugin_stuff')).toBe('Plugin_stuff')
  })
})

describe('usePreambleStore', () => {
  it('loads engines and catalog once, sharing concurrent calls', async () => {
    const s = usePreambleStore()
    await Promise.all([s.load(), s.load()])
    await s.load()
    expect(t.count('ListEngines')).toBe(1)
    expect(t.count('GetPreambleCatalog')).toBe(1)
    expect(s.engines.map((e) => e.engineId)).toEqual(['lualatex', 'xelatex', 'pdflatex'])
    expect(s.defaultEngineId).toBe('lualatex')
    expect(s.optionById.get('core.babel')?.label).toBe('Document language')
    await s.load(true)
    expect(t.count('ListEngines')).toBe(2)
  })

  it('refreshEngines waits for a running load, so the new list is not replaced by the old one', async () => {
    const s = usePreambleStore()
    t.refreshed = ENGINES.map((e) => ({ ...e, available: true }))
    const loading = s.load()
    expect(await s.refreshEngines()).toBe(true)
    await loading
    expect(s.engines.every((e) => e.available)).toBe(true)
    expect(s.catalog).toHaveLength(CATALOG.length)
  })

  it('gives a reason for unavailable engines', () => {
    expect(engineUnavailableReason(ENGINES[1] as never)).toBe('XeLaTeX is not installed on this computer')
    expect(engineUnavailableReason(ENGINES[0] as never)).toBeNull()
  })
})

describe('usePreambleSolver', () => {
  it('solves once per 250 ms burst with the last values', async () => {
    vi.useFakeTimers()
    const scope = effectScope()
    const s = scope.run(() => usePreambleSolver())!
    s.request('lualatex', { 'core.babel': 'english' })
    vi.advanceTimersByTime(SOLVE_DELAY_MS - 1)
    s.request('lualatex', { 'core.babel': 'brazilian' })
    vi.advanceTimersByTime(SOLVE_DELAY_MS - 1)
    s.request('lualatex', { 'core.babel': 'english', 'core.microtype': false })
    expect(t.count('SolvePreamble')).toBe(0)
    vi.advanceTimersByTime(SOLVE_DELAY_MS)
    await vi.runAllTimersAsync()
    expect(t.solves()).toEqual([['lualatex', { 'core.babel': 'english', 'core.microtype': false }]])
    expect(s.result.value?.engineId).toBe('lualatex')
    // Disposing the scope cancels a pending solve.
    s.request('lualatex', {})
    scope.stop()
    vi.advanceTimersByTime(SOLVE_DELAY_MS * 2)
    expect(t.count('SolvePreamble')).toBe(1)
  })

  it('keeps only the latest answer when replies arrive out of order', async () => {
    t.hold = true
    const s = usePreambleSolver()
    const first = s.now('lualatex', { 'core.document_class': 'article' })
    const second = s.now('pdflatex', {})
    t.held[1]!()
    await second
    t.held[0]!()
    expect(await first).toBeNull()
    expect(s.result.value?.engineId).toBe('pdflatex')
    expect(s.solving.value).toBe(false)
  })

  it('surfaces a solver error', async () => {
    t.call = () => Promise.reject({ code: 'ERR_CYCLIC_DEPENDENCY', message: 'cycle', details: { nodes: ['a', 'b'] } })
    const s = usePreambleSolver()
    expect(await s.now('lualatex', {})).toBeNull()
    expect(s.error.value?.code).toBe('ERR_CYCLIC_DEPENDENCY')
  })
})

describe('switchEngine', () => {
  it('keeps compatible values and lists the dropped ones', async () => {
    const store = usePreambleStore()
    await store.load()
    const res = await switchEngine(
      {
        engineId: 'lualatex',
        preambleSource: 'solver',
        customPreamblePath: '',
        preambleValues: { 'core.main_font': 'TeX Gyre Pagella', 'core.babel': 'english', 'core.fontspec': true },
      },
      'pdflatex',
      store.optionById,
    )
    expect(res.config.engineId).toBe('pdflatex')
    expect(res.config.preambleValues).toEqual({ 'core.babel': 'english' })
    expect(res.dropped.map((d) => [d.id, d.label, d.value])).toEqual([
      ['core.main_font', 'Main font', 'TeX Gyre Pagella'],
      ['core.fontspec', 'OpenType fonts (fontspec)', true],
    ])
    expect(res.dropped[0]?.reason).toContain('OpenType')
    expect(res.result.engineId).toBe('pdflatex')
  })
})
