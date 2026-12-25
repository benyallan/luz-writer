// Export profiles store (LW-100): one shared draft of the project's export profiles, edited by
// the profiles manager tab and by preamble-form tabs, saved as a whole with
// ExportBridge.SaveExportProfiles. Go validates (ExportProfile rules, slug uniqueness D-12,
// outputPattern tokens); a failure keeps the draft and surfaces the error. The draft follows
// project:manifest-updated (through the workspace store) while it has no unsaved edits.
// Unsaved edits veto a project switch (they would be saved into the other project); after a
// switch the draft is the new project's list (LW-213).
import { acceptHMRUpdate, defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { ExportBridge, toBridgeError, type BridgeError, type workspace as models } from '../bridge'
import { newUlid } from '../utils/ulid'
import { useWorkspaceStore } from './workspace'

/** Page setup of a profile, in millimetres (04-export.min.md PageGeometry). */
export interface PageGeometry {
  trimWidthMm: number
  trimHeightMm: number
  bleedMm: number
  marginTopMm: number
  marginBottomMm: number
  marginInnerMm: number
  marginOuterMm: number
  mirrorMargins: boolean
}

export type TargetFormat = 'pdf' | 'epub' | 'tex-bundle'

/** ExportProfile exactly as 04-export.min.md §ExportProfile (JSON field names). */
export interface ExportProfile {
  id: string
  name: string
  slug: string
  enabledInBatch: boolean
  compositionId: string
  targetFormat: string
  outputPattern: string
  engineId: string
  preambleSource: string
  customPreamblePath?: string
  sourcePresetId?: string
  pageGeometry: PageGeometry
  preambleValues?: Record<string, unknown>
  annotationLayers?: Record<string, string>
  pluginData?: Record<string, Record<string, unknown>>
}

export const TARGET_FORMATS: readonly { value: TargetFormat; label: string; ext: string }[] = [
  { value: 'pdf', label: 'PDF', ext: 'pdf' },
  { value: 'epub', label: 'EPUB', ext: 'epub' },
  { value: 'tex-bundle', label: 'LaTeX bundle (.zip)', ext: 'zip' },
]

/** Defaults of Go's workspace.NewDefaultPDFProfile. */
export const DEFAULT_ENGINE_ID = 'lualatex'
export const DEFAULT_GEOMETRY: PageGeometry = {
  trimWidthMm: 148,
  trimHeightMm: 210,
  bleedMm: 0,
  marginTopMm: 20,
  marginBottomMm: 25,
  marginInnerMm: 22,
  marginOuterMm: 18,
  mirrorMargins: true,
}

const MAX_SLUG = 64

export const MAX_SLUG_LENGTH = MAX_SLUG

const fold = (chars: string, to: string): [string, string][] => [...chars].map((c) => [c, to])

/**
 * Go's latinFold (internal/domain/workspace/slug.go): the lowercase letters of Latin-1
 * Supplement and Latin Extended-A and their ASCII forms. Anything else that is not [a-z0-9]
 * separates words; there is no Unicode normalisation (ﬁ, ², fullwidth letters separate too).
 */
const LATIN_FOLD: ReadonlyMap<string, string> = new Map([
  ...fold('àáâãäåāăą', 'a'),
  ...fold('æ', 'ae'),
  ...fold('çćĉċč', 'c'),
  ...fold('ďđð', 'd'),
  ...fold('èéêëēĕėęě', 'e'),
  ...fold('ĝğġģ', 'g'),
  ...fold('ĥħ', 'h'),
  ...fold('ìíîïĩīĭįı', 'i'),
  ...fold('ĳ', 'ij'),
  ...fold('ĵ', 'j'),
  ...fold('ķĸ', 'k'),
  ...fold('ĺļľŀł', 'l'),
  ...fold('ñńņňŉŋ', 'n'),
  ...fold('òóôõöøōŏő', 'o'),
  ...fold('œ', 'oe'),
  ...fold('ŕŗř', 'r'),
  ...fold('śŝşšſ', 's'),
  ...fold('ß', 'ss'),
  ...fold('ţťŧ', 't'),
  ...fold('þ', 'th'),
  ...fold('ùúûüũūŭůűų', 'u'),
  ...fold('ŵ', 'w'),
  ...fold('ýÿŷ', 'y'),
  ...fold('źżž', 'z'),
])

/**
 * Go's digitValue: Unicode decimal digits come in contiguous runs ordered 0..9, so the value is
 * the distance from the start of the run, modulo 10.
 */
function digitValue(c: string): number {
  const cp = c.codePointAt(0) ?? 0
  let start = cp
  while (start > 0 && /\p{Nd}/u.test(String.fromCodePoint(start - 1))) start--
  return (cp - start) % 10
}

/** Go's foldSimple: [a-z0-9], LATIN_FOLD, or a Unicode decimal digit; undefined otherwise. */
function foldSimple(c: string): string | undefined {
  if (/^[a-z0-9]$/.test(c)) return c
  const latin = LATIN_FOLD.get(c)
  if (latin !== undefined) return latin
  if (/^\p{Nd}$/u.test(c)) return String(digitValue(c))
  return undefined
}

/**
 * Go's foldRune for one lowercase code point: foldSimple, else the fold of its NFKD
 * decomposition with combining marks dropped (LW-122), else "" (a separator).
 */
function foldChar(c: string): string {
  const simple = foldSimple(c)
  if (simple !== undefined) return simple
  const d = c.normalize('NFKD')
  if (d === c) return ''
  let out = ''
  for (const p of d) {
    if (/\p{Mn}/u.test(p)) continue
    const s = foldSimple(p.toLowerCase())
    if (s === undefined) return ''
    out += s
  }
  return out
}

/**
 * Mirror of Go's workspace.Slugify (D-12), code point by code point: combining marks fold to
 * nothing, each lowercased letter goes through Go's fold table, every run of other characters
 * becomes one dash; leading and trailing dashes go, the result is cut to 64, "untitled" if empty.
 */
export function slugify(title: string): string {
  let out = ''
  let pendingDash = false
  for (const ch of title) {
    if (/\p{Mn}/u.test(ch)) continue
    // Go lowercases one rune to one rune; JS may give more (İ -> i + U+0307): marks drop out.
    let folded = ''
    for (const l of ch.toLowerCase()) if (!/\p{Mn}/u.test(l)) folded += foldChar(l)
    if (folded === '') {
      pendingDash = true
      continue
    }
    if (pendingDash && out !== '') out += '-'
    pendingDash = false
    out += folded
  }
  const cut = out.slice(0, MAX_SLUG).replace(/^-+|-+$/g, '')
  return cut || 'untitled'
}

/** base, or base-2, base-3, … — the first not in `taken` (Go's UniqueSlug). */
export function uniqueSlug(base: string, taken: ReadonlySet<string>): string {
  if (!taken.has(base)) return base
  for (let n = 2; ; n++) {
    const suffix = `-${n}`
    const candidate = base.slice(0, MAX_SLUG - suffix.length).replace(/-+$/g, '') + suffix
    if (!taken.has(candidate)) return candidate
  }
}

/** The default output pattern for a format, with {nodeSlug} when the composition is split. */
export function defaultOutputPattern(format: string, split: boolean): string {
  const ext = TARGET_FORMATS.find((f) => f.value === format)?.ext ?? 'pdf'
  return split ? `exports/{projectSlug}-{profileSlug}-{nodeSlug}.${ext}` : `exports/{projectSlug}-{profileSlug}.${ext}`
}

const KNOWN_TOKENS = new Set(['projectSlug', 'profileSlug', 'nodeSlug', 'date'])

/** Project files and folders an export may not write to (`reservedTarget` in Go). */
const RESERVED_DIRS = new Set(['nodes', 'assets', 'preambles', 'build'])

/** What is wrong with where `pattern` points, or undefined. Mirrors `checkPatternTarget` in Go. */
function targetProblem(pattern: string, format: string): string | undefined {
  if (pattern.startsWith('/') || /^[a-z]:/i.test(pattern)) return 'Use a path inside the project, without a "/" or a drive at the start.'
  const segments = pattern.split('/').filter((s) => s !== '' && s !== '.')
  if (segments.some((s) => s.includes(':'))) return 'A name cannot have ":".'
  if (segments.some((s) => /[. ]$/.test(s))) return 'A name cannot end with a dot or a space.'
  const first = segments[0]!.toLowerCase()
  if (segments.length === 1 && first === 'project.luz.json') return 'This is the project file. Choose another name.'
  const isFolder = format === 'tex-bundle' && !pattern.toLowerCase().endsWith('.zip')
  if (RESERVED_DIRS.has(first) && (segments.length > 1 || isFolder)) return `The folder "${segments[0]}" belongs to the project. Choose another one.`
  return undefined
}

/** Client-side hints for one profile; Go stays the validator. Empty = nothing to report. */
export function profileProblems(
  p: ExportProfile,
  all: readonly ExportProfile[],
  compositionModes: ReadonlyMap<string, string>,
): Record<string, string> {
  const out: Record<string, string> = {}
  if (p.name.trim() === '') out.name = 'Give the profile a name.'
  if (p.slug === '') out.slug = 'The short name cannot be empty.'
  else if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(p.slug)) out.slug = 'Use lowercase letters, digits and dashes.'
  else if (p.slug.length > MAX_SLUG) out.slug = `Use at most ${MAX_SLUG} characters (now ${p.slug.length}).`
  else if (all.some((o) => o !== p && o.slug === p.slug)) out.slug = `"${p.slug}" is already used by another profile.`
  const mode = compositionModes.get(p.compositionId)
  if (mode === undefined) out.compositionId = 'Choose a composition.'
  const pattern = p.outputPattern
  if (pattern.trim() === '') out.outputPattern = 'The output file name cannot be empty.'
  else {
    const tokens = [...pattern.matchAll(/\{([^{}]*)\}/g)].map((m) => m[1] ?? '')
    const unknown = tokens.find((t) => !KNOWN_TOKENS.has(t))
    const stray = pattern.replace(/\{[^{}]*\}/g, '').match(/[{}]/)
    if (unknown !== undefined) out.outputPattern = `Unknown token {${unknown}}.`
    else if (stray) out.outputPattern = 'Unmatched { or }.'
    else if (pattern.split(/[\\/]/).includes('..')) out.outputPattern = 'The file must stay inside the project (no "..").'
    else if (mode === 'split_per_node' && !tokens.includes('nodeSlug'))
      out.outputPattern = 'A split composition needs {nodeSlug} in the file name.'
    else if (mode === 'merged' && tokens.includes('nodeSlug'))
      out.outputPattern = '{nodeSlug} only works with a split composition.'
    else if (pattern.includes('\\')) out.outputPattern = 'Use "/" between folders, not "\\".'
    else if (/(^|\/)\.?$/.test(pattern)) out.outputPattern = 'Add a file name after the last "/".'
    else if (/(^|\/)\.(pdf|epub|zip)$/i.test(pattern)) out.outputPattern = 'Add a name before the extension.'
    else if (p.targetFormat !== 'tex-bundle' && !pattern.toLowerCase().endsWith(`.${p.targetFormat}`))
      out.outputPattern = `The file name must end in .${p.targetFormat}.`
    else {
      const target = targetProblem(pattern, p.targetFormat)
      if (target) out.outputPattern = target
    }
  }
  if (p.preambleSource === 'custom_file' && !(p.customPreamblePath ?? '').trim())
    out.customPreamblePath = 'Choose the preamble file.'
  if (p.targetFormat !== 'epub') {
    const g = p.pageGeometry
    const fields: (keyof PageGeometry)[] = ['trimWidthMm', 'trimHeightMm', 'bleedMm', 'marginTopMm', 'marginBottomMm', 'marginInnerMm', 'marginOuterMm']
    for (const f of fields) {
      const v = g[f] as number
      const positive = f === 'trimWidthMm' || f === 'trimHeightMm'
      if (!Number.isFinite(v) || (positive ? v <= 0 : v < 0)) out[`pageGeometry.${f}`] = positive ? 'Must be greater than 0.' : 'Must not be negative.'
    }
    if (g.marginInnerMm + g.marginOuterMm >= g.trimWidthMm) out['pageGeometry.marginInnerMm'] = 'Inner + outer margins must be less than the page width.'
    if (g.marginTopMm + g.marginBottomMm >= g.trimHeightMm) out['pageGeometry.marginTopMm'] = 'Top + bottom margins must be less than the page height.'
  }
  return out
}

function cloneProfile(p: ExportProfile): ExportProfile {
  return JSON.parse(JSON.stringify(p)) as ExportProfile
}

export const useExportProfilesStore = defineStore('exportProfiles', () => {
  const workspace = useWorkspaceStore()
  const draft = ref<ExportProfile[]>([])
  const dirty = ref(false)
  const saving = ref(false)
  const error = ref<BridgeError | null>(null)

  const saved = computed<ExportProfile[]>(() => (workspace.manifest?.exportProfiles ?? []) as unknown as ExportProfile[])
  const compositions = computed(() => workspace.manifest?.compositions ?? [])
  const compositionModes = computed(() => new Map(compositions.value.map((c) => [c.id, c.mode])))

  function revert(): void {
    draft.value = saved.value.map(cloneProfile)
    dirty.value = false
    error.value = null
  }

  watch(saved, () => {
    if (!dirty.value) revert()
  }, { immediate: true })

  workspace.onBeforeProjectSwitch(() =>
    dirty.value ? 'Unsaved export profile changes: save or revert them before switching project.' : null, 'exportProfiles')
  /** Changes with the project, so save() can tell that its error belongs to an earlier one. */
  let project = 0
  workspace.onProjectChange(() => {
    project += 1
    revert()
  }, 'exportProfiles')

  /** Counts the edits, so save() can tell that the draft changed while it ran. */
  let edits = 0
  function edited(): void {
    edits += 1
    dirty.value = true
  }

  const problems = computed(() => new Map(draft.value.map((p) => [p.id, profileProblems(p, draft.value, compositionModes.value)])))
  const invalidCount = computed(() => [...problems.value.values()].filter((p) => Object.keys(p).length > 0).length)
  const canSave = computed(() => dirty.value && !saving.value && invalidCount.value === 0)

  /** The slug of profile id as saved in the project, or undefined when it was never saved. */
  function savedSlug(id: string): string | undefined {
    return saved.value.find((p) => p.id === id)?.slug
  }

  function get(id: string): ExportProfile | undefined {
    return draft.value.find((p) => p.id === id)
  }

  function takenSlugs(except?: ExportProfile): Set<string> {
    return new Set(draft.value.filter((p) => p !== except).map((p) => p.slug))
  }

  /** A new PDF profile; its engine and preamble come from the project's engineConfig (LW-206). */
  function create(name = 'New PDF'): ExportProfile {
    const comp = compositions.value[0]
    const engine = workspace.manifest?.engineConfig
    const p: ExportProfile = {
      id: newUlid(),
      name,
      slug: uniqueSlug(slugify(name), takenSlugs()),
      enabledInBatch: true,
      compositionId: comp?.id ?? '',
      targetFormat: 'pdf',
      outputPattern: defaultOutputPattern('pdf', comp?.mode === 'split_per_node'),
      engineId: engine?.defaultEngine || DEFAULT_ENGINE_ID,
      preambleSource: 'solver',
      pageGeometry: { ...DEFAULT_GEOMETRY },
    }
    if (engine?.customPreambleFile) {
      p.preambleSource = 'custom_file'
      p.customPreamblePath = engine.customPreambleFile
    }
    const options = engine?.preambleOptions ?? {}
    if (Object.keys(options).length > 0) p.preambleValues = JSON.parse(JSON.stringify(options)) as Record<string, unknown>
    draft.value.push(p)
    edited()
    return p
  }

  function duplicate(id: string): ExportProfile | null {
    const src = get(id)
    if (!src) return null
    const copy = cloneProfile(src)
    copy.id = newUlid()
    copy.name = `${src.name} (copy)`
    copy.slug = uniqueSlug(src.slug, takenSlugs())
    draft.value.splice(draft.value.indexOf(src) + 1, 0, copy)
    edited()
    return copy
  }

  function remove(id: string): void {
    const i = draft.value.findIndex((p) => p.id === id)
    if (i < 0) return
    draft.value.splice(i, 1)
    edited()
  }

  /** Replaces profile `id` with `next` (same id). */
  function update(id: string, next: ExportProfile): void {
    const i = draft.value.findIndex((p) => p.id === id)
    if (i < 0) return
    draft.value[i] = next
    edited()
  }

  /**
   * Saves the whole draft. Returns true on success; on failure the draft is kept. An edit made while
   * saving is still unsaved. An error is dropped when the project changed meanwhile.
   */
  async function save(): Promise<boolean> {
    if (!canSave.value) return false
    saving.value = true
    const [savedProject, savedEdits] = [project, edits]
    try {
      // Plain JSON DTOs; the generated class type only adds a convertValues helper.
      await ExportBridge.SaveExportProfiles(draft.value.map(cloneProfile) as unknown as models.ExportProfile[])
      // Keep the saved draft on screen; project:manifest-updated brings the same list back.
      if (edits === savedEdits) dirty.value = false
      error.value = null
      return true
    } catch (e) {
      if (project !== savedProject) return false
      const err = toBridgeError(e)
      error.value = err
      workspace.lastError = err
      return false
    } finally {
      saving.value = false
    }
  }

  return { draft, dirty, saving, error, compositions, compositionModes, problems, invalidCount, canSave, get, savedSlug, create, duplicate, remove, update, save, revert, takenSlugs }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useExportProfilesStore, import.meta.hot))
