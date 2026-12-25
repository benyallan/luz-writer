// Shared fake TypographyBridge for the preamble tests: a small catalog modelled on the core one
// and a solver that disables `core.legacy_encoding` off pdflatex and `core.fontspec` /
// `core.main_font` on pdflatex.
import type { Transport } from '../../bridge'

export const ENGINES = [
  { engineId: 'lualatex', displayName: 'LuaLaTeX', isDefault: true, available: true, capabilities: ['opentype_fonts'] },
  { engineId: 'xelatex', displayName: 'XeLaTeX', isDefault: false, available: false, capabilities: [] },
  { engineId: 'pdflatex', displayName: 'pdfLaTeX', isDefault: false, available: true, capabilities: [] },
]

export const CATALOG = [
  { id: 'core.babel', namespace: 'core', category: 'language', label: 'Document language', control: 'select', defaultValue: 'brazilian', weight: 230, choices: [{ value: 'brazilian', label: 'Portuguese (Brazil)' }, { value: 'english', label: 'English' }], emitByEngine: {} },
  { id: 'core.document_class', namespace: 'core', category: 'document', label: 'Document class', control: 'select', defaultValue: 'book', weight: 100, choices: [{ value: 'book', label: 'Book' }, { value: 'article', label: 'Article' }], emitByEngine: {} },
  { id: 'core.geometry', namespace: 'core', category: 'page', label: 'Page geometry', control: 'text', defaultValue: '', hidden: true, weight: 150, emitByEngine: {} },
  { id: 'core.fontspec', namespace: 'core', category: 'fonts', label: 'OpenType fonts (fontspec)', control: 'toggle', defaultValue: true, weight: 210, requiredCapabilities: ['opentype_fonts'], emitByEngine: {} },
  { id: 'core.main_font', namespace: 'core', category: 'fonts', label: 'Main font', control: 'font-picker', defaultValue: '', weight: 220, requires: ['core.fontspec'], requiredCapabilities: ['opentype_fonts'], emitByEngine: {} },
  { id: 'core.microtype', namespace: 'core', category: 'typography', label: 'Microtypography', control: 'toggle', defaultValue: true, weight: 250, emitByEngine: {} },
  { id: 'x.size', namespace: 'x', category: 'typography', label: 'Font size', control: 'number', defaultValue: 11, weight: 260, emitByEngine: {} },
]

export function solve(engineId: string, values: Record<string, unknown>) {
  const off = engineId === 'pdflatex' ? new Set(['core.fontspec', 'core.main_font']) : new Set<string>()
  const options = CATALOG.map((o) => {
    const disabled = off.has(o.id)
    const value = disabled ? null : (values[o.id] ?? o.defaultValue)
    return {
      id: o.id,
      active: !disabled && value !== false && value !== '' && value !== null,
      value,
      disabledByEngine: disabled,
      ...(disabled ? { disabledReason: 'needs OpenType fonts (lualatex/xelatex)' } : {}),
      ...(o.id === 'core.fontspec' && !disabled && values['core.main_font'] ? { autoActivatedBy: 'core.main_font' } : {}),
    }
  })
  const issues =
    values['core.document_class'] === 'article' && values['core.microtype'] === false
      ? [{ severity: 'conflict', code: 'X', message: 'test conflict', optionA: 'core.document_class', optionB: 'core.microtype' }]
      : []
  return {
    engineId,
    options,
    issues,
    orderedIds: [...CATALOG].sort((a, b) => a.weight - b.weight).map((o) => o.id),
    preambleTex: `% ${engineId}\n\\documentclass{${String(values['core.document_class'] ?? 'book')}}`,
  }
}

export class FakeTypography implements Transport {
  calls: [string, unknown[]][] = []
  /** When set, SolvePreamble waits for the test to call the returned resolver. */
  hold = false
  held: (() => void)[] = []
  /** Options appended to the catalog (e.g. a dimension control for one test). */
  extraCatalog: unknown[] = []
  /** What RefreshEngines finds; an Error-like value with a code rejects. */
  refreshed: unknown = ENGINES
  /** When set, SaveEngineConfig rejects with it. */
  saveError: unknown = null
  call<T>(method: string, args: unknown[]): Promise<T> {
    this.calls.push([method, args])
    switch (method) {
      case 'TypographyBridge.ListEngines':
        return Promise.resolve(ENGINES as T)
      case 'TypographyBridge.RefreshEngines':
        return Array.isArray(this.refreshed) ? Promise.resolve(this.refreshed as T) : Promise.reject(this.refreshed)
      case 'TypographyBridge.GetPreambleCatalog':
        return Promise.resolve([...CATALOG, ...this.extraCatalog] as T)
      case 'TypographyBridge.SaveEngineConfig':
        return this.saveError ? Promise.reject(this.saveError) : Promise.resolve(undefined as T)
      case 'TypographyBridge.SolvePreamble': {
        const res = solve(args[0] as string, args[1] as Record<string, unknown>) as T
        if (!this.hold) return Promise.resolve(res)
        return new Promise<T>((r) => this.held.push(() => r(res)))
      }
      default:
        return Promise.resolve(undefined as T)
    }
  }
  private seq = 0
  private handlers = new Map<string, Set<(payload: unknown) => void>>()
  on(topic: string, handler: (payload: unknown) => void): () => void {
    const set = this.handlers.get(topic) ?? new Set()
    this.handlers.set(topic, set.add(handler))
    return () => set.delete(handler)
  }
  emit(topic: string, payload: unknown): void {
    for (const handler of this.handlers.get(topic) ?? []) handler({ topic, seq: ++this.seq, payload })
  }
  count(method: string): number {
    return this.calls.filter(([m]) => m === `TypographyBridge.${method}`).length
  }
  solves(): [string, Record<string, unknown>][] {
    return this.calls.filter(([m]) => m === 'TypographyBridge.SolvePreamble').map(([, a]) => a as [string, Record<string, unknown>])
  }
}
