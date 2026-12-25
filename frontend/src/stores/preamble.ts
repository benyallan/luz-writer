// Preamble store (LW-099): the engine list and preamble catalog from TypographyBridge (loaded once
// and shared), plus a per-form solver session (debounced SolvePreamble) and the engine switch.
//
// The form edits the preamble fields of an export profile (engineId, preambleSource,
// customPreamblePath, preambleValues): that is what export reads. Saving the profile is the
// profiles manager's job (LW-100, SaveExportProfiles); this module never saves anything.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { computed, getCurrentScope, onScopeDispose, ref, shallowRef } from 'vue'
import { TypographyBridge, toBridgeError, type BridgeError, type engines, type solver } from '../bridge'

/** Mirror of Go's solver texDimension (internal/compiler/solver/render.go). */
const TEX_DIMENSION = /^-?(\d+(\.\d*)?|\.\d+)(pt|mm|cm|in|bp|pc|dd|cc|sp|em|ex)$/

/** Whether `s` is a TeX dimension Go accepts for a `dimension` control (e.g. 12pt, 2.5cm). */
export function isTexDimension(s: string): boolean {
  return TEX_DIMENSION.test(s)
}

/** Debounce between the last value change and SolvePreamble. */
export const SOLVE_DELAY_MS = 250

export type PreambleSource = 'solver' | 'custom_file' | 'plugin_preset'

/** The preamble fields of an ExportProfile (04-export.min.md). */
export interface PreambleConfig {
  engineId: string
  preambleSource: PreambleSource
  customPreamblePath: string
  preambleValues: Record<string, unknown>
}

export interface OptionGroup {
  category: string
  options: solver.PreambleOption[]
}

export interface DroppedValue {
  id: string
  label: string
  value: unknown
  reason: string
}

const CATEGORY_LABELS: Record<string, string> = {
  document: 'Document',
  page: 'Page',
  fonts: 'Fonts',
  language: 'Language',
  typography: 'Typography',
  headings: 'Headings',
  links: 'Links',
  annotations: 'Notes',
  infrastructure: 'Infrastructure',
}

/** Human label of a catalog category (unknown ones are shown capitalised). */
export function categoryLabel(category: string): string {
  return CATEGORY_LABELS[category] ?? category.charAt(0).toUpperCase() + category.slice(1)
}

/**
 * Visible catalog options grouped by category. Groups follow the lowest weight they hold (so
 * the class band comes first, hyperref-like options last); options inside a group are by
 * weight then id, the solver's own order.
 */
export function groupOptions(catalog: readonly solver.PreambleOption[]): OptionGroup[] {
  const byCat = new Map<string, solver.PreambleOption[]>()
  for (const o of catalog) {
    if (o.hidden) continue
    const list = byCat.get(o.category) ?? []
    list.push(o)
    byCat.set(o.category, list)
  }
  const order = (a: solver.PreambleOption, b: solver.PreambleOption) => a.weight - b.weight || (a.id < b.id ? -1 : a.id > b.id ? 1 : 0)
  const groups = [...byCat.entries()].map(([category, options]) => ({ category, options: options.sort(order) }))
  const minWeight = (g: OptionGroup) => g.options[0]?.weight ?? 0
  return groups.sort((a, b) => minWeight(a) - minWeight(b) || (a.category < b.category ? -1 : 1))
}

export const usePreambleStore = defineStore('preamble', () => {
  const engines = shallowRef<engines.EngineStatus[]>([])
  const catalog = shallowRef<solver.PreambleOption[]>([])
  const loaded = ref(false)
  const loading = ref(false)
  const refreshing = ref(false)
  const error = ref<BridgeError | null>(null)
  let pending: Promise<void> | null = null
  let refresh: Promise<boolean> | null = null
  /** The error came from refreshEngines, so that is what retry() repeats. */
  let refreshFailed = false

  const groups = computed(() => groupOptions(catalog.value))
  const optionById = computed(() => new Map(catalog.value.map((o) => [o.id, o])))
  const defaultEngineId = computed(() => engines.value.find((e) => e.isDefault)?.engineId ?? engines.value[0]?.engineId ?? '')

  /** Loads engines and catalog once (concurrent callers share the request). */
  function load(force = false): Promise<void> {
    if (loaded.value && !force) return Promise.resolve()
    if (pending) return pending
    loading.value = true
    pending = (async () => {
      try {
        // A refresh still running finds newer engines than the list this would read now.
        await refresh
        const [e, c] = await Promise.all([TypographyBridge.ListEngines(), TypographyBridge.GetPreambleCatalog()])
        engines.value = e ?? []
        catalog.value = c ?? []
        loaded.value = true
        error.value = null
        refreshFailed = false
      } catch (err) {
        error.value = toBridgeError(err)
        refreshFailed = false
      } finally {
        loading.value = false
        pending = null
      }
    })()
    return pending
  }

  /** Looks for the TeX engines again, e.g. after installing TeX (D-46). True when it worked. */
  function refreshEngines(): Promise<boolean> {
    if (refresh) return Promise.resolve(false)
    refreshing.value = true
    refresh = (async () => {
      try {
        // A load still running would put the old list back.
        await pending
        // When that load failed the catalog is missing too: get it now, or clearing the error
        // would leave a form with no options.
        const [e, c] = await Promise.all([
          TypographyBridge.RefreshEngines(),
          loaded.value ? null : TypographyBridge.GetPreambleCatalog(),
        ])
        engines.value = e ?? []
        if (!loaded.value) catalog.value = c ?? []
        loaded.value = true
        error.value = null
        refreshFailed = false
        return true
      } catch (err) {
        error.value = toBridgeError(err)
        refreshFailed = true
        return false
      } finally {
        refreshing.value = false
        refresh = null
      }
    })()
    return refresh
  }

  /** Repeats what failed: detecting the engines, or loading everything. */
  async function retry(): Promise<void> {
    if (refreshFailed) await refreshEngines()
    else await load(true)
  }

  return { engines, catalog, groups, optionById, defaultEngineId, loaded, loading, refreshing, error, load, refreshEngines, retry }
})

/** Why an engine cannot be picked, or null when it can. */
export function engineUnavailableReason(e: engines.EngineStatus): string | null {
  return e.available ? null : `${e.displayName} is not installed on this computer`
}

/**
 * One form's solver session: request() solves after SOLVE_DELAY_MS of quiet (one call per
 * burst); now() solves at once. Only the latest request's answer is kept, so a slow reply never
 * overwrites a newer one. cancel() drops the pending timer and any solve in flight (its answer
 * is ignored), e.g. when the engine switches. The timer is cleared when the scope is disposed.
 */
export function usePreambleSolver() {
  const result = shallowRef<solver.SolveResult | null>(null)
  const error = ref<BridgeError | null>(null)
  const solving = ref(false)
  let timer: ReturnType<typeof setTimeout> | null = null
  let seq = 0

  function clearTimer(): void {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
  }

  function cancel(): void {
    clearTimer()
    seq += 1
    solving.value = false
  }

  async function now(engineId: string, values: Record<string, unknown>): Promise<solver.SolveResult | null> {
    clearTimer()
    const mine = ++seq
    solving.value = true
    try {
      const res = await TypographyBridge.SolvePreamble(engineId, { ...values })
      if (mine !== seq) return null
      result.value = res
      error.value = null
      return res
    } catch (e) {
      if (mine !== seq) return null
      error.value = toBridgeError(e)
      return null
    } finally {
      if (mine === seq) solving.value = false
    }
  }

  function request(engineId: string, values: Record<string, unknown>): void {
    clearTimer()
    const snapshot = { ...values }
    timer = setTimeout(() => {
      timer = null
      void now(engineId, snapshot)
    }, SOLVE_DELAY_MS)
  }

  if (getCurrentScope()) onScopeDispose(clearTimer)

  return { result, error, solving, request, now, cancel }
}

/**
 * Switches `config` to `engineId`: solves the current values on the new engine and drops the
 * values of options that engine disables (excluded engine or missing capability), so the
 * caller can list them. Compatible values are kept as they are.
 */
export async function switchEngine(
  config: PreambleConfig,
  engineId: string,
  optionById: ReadonlyMap<string, solver.PreambleOption>,
): Promise<{ config: PreambleConfig; dropped: DroppedValue[]; result: solver.SolveResult }> {
  const result = await TypographyBridge.SolvePreamble(engineId, { ...config.preambleValues })
  const disabled = new Map(result.options.filter((s) => s.disabledByEngine).map((s) => [s.id, s]))
  const kept: Record<string, unknown> = {}
  const dropped: DroppedValue[] = []
  for (const [id, value] of Object.entries(config.preambleValues)) {
    const state = disabled.get(id)
    if (state) {
      dropped.push({
        id,
        label: optionById.get(id)?.label ?? id,
        value,
        reason: state.disabledReason || `not available with ${engineId}`,
      })
    } else {
      kept[id] = value
    }
  }
  return { config: { ...config, engineId, preambleValues: kept }, dropped, result }
}

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(usePreambleStore, import.meta.hot))
