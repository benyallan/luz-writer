import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { setTransport, type Transport } from '../../bridge'
import type { ProjectManifest } from '../../types/manifest'
import {
  DEFAULT_GEOMETRY,
  defaultOutputPattern,
  profileProblems,
  slugify,
  uniqueSlug,
  useExportProfilesStore,
  type ExportProfile,
} from '../exportProfiles'
import { useWorkspaceStore } from '../workspace'

const MERGED = { id: '01JMERGED00000000000000000', name: 'Whole book', mode: 'merged', selection: { strategy: 'all', nodeIds: [], respectExcludeFlag: true } }
const SPLIT = { id: '01JSPLIT000000000000000000', name: 'Per chapter', mode: 'split_per_node', selection: { strategy: 'all', nodeIds: [], respectExcludeFlag: true } }

function profile(over: Partial<ExportProfile> = {}): ExportProfile {
  return {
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
    ...over,
  }
}

function manifest(profiles: ExportProfile[] = [profile()]): ProjectManifest {
  return { schemaVersion: '1.0.0', projectId: 'p', title: 'Book', authors: [], tree: [], compositions: [MERGED, SPLIT], exportProfiles: profiles } as unknown as ProjectManifest
}

class FakeTransport implements Transport {
  calls: [string, unknown[]][] = []
  fail: unknown = null
  call<T>(method: string, args: unknown[]): Promise<T> {
    this.calls.push([method, args])
    if (method === 'ExportBridge.SaveExportProfiles' && this.fail) return Promise.reject(this.fail)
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

function setup(m = manifest()) {
  useWorkspaceStore().manifest = m
  return useExportProfilesStore()
}

beforeEach(() => {
  t = new FakeTransport()
  setTransport(t)
  setActivePinia(createPinia())
})

afterEach(() => setTransport(null))

describe('slugs (D-12 mirror of Go workspace.Slugify / UniqueSlug)', () => {
  it.each([
    ['Impressão Gráfica', 'impressao-grafica'],
    ['  --Ebook (Kindle)!! ', 'ebook-kindle'],
    ['Straße & Œuvre', 'strasse-oeuvre'],
    ['日本語', 'untitled'],
    ['a'.repeat(70), 'a'.repeat(64)],
  ])('slugify(%j) = %j', (title, slug) => {
    expect(slugify(title)).toBe(slug)
  })

  // The cases Go's Slugify gives, from the file its parity test keeps current (LW-208):
  // internal/domain/workspace/testdata/slugify_parity.json.
  const parity = JSON.parse(
    readFileSync(resolve(import.meta.dirname, '../../../../internal/domain/workspace/testdata/slugify_parity.json'), 'utf8'),
  ) as { title: string; slug: string }[]
  it('has the Go parity cases', () => expect(parity.length).toBeGreaterThan(30))
  it.each(parity.map((c) => [c.title, c.slug]))('matches Go: slugify(%j) = %j', (title, slug) => {
    expect(slugify(title)).toBe(slug)
  })

  it('uniqueSlug adds -2, -3 and keeps within 64 chars', () => {
    expect(uniqueSlug('print', new Set())).toBe('print')
    expect(uniqueSlug('print', new Set(['print', 'print-2']))).toBe('print-3')
    expect(uniqueSlug('a'.repeat(64), new Set(['a'.repeat(64)]))).toBe(`${'a'.repeat(62)}-2`)
  })
})

describe('profileProblems', () => {
  const modes = new Map([[MERGED.id, 'merged'], [SPLIT.id, 'split_per_node']])

  it('accepts the Go default profile', () => {
    const p = profile()
    expect(profileProblems(p, [p], modes)).toEqual({})
  })

  it('hints a slug longer than 64 characters (LW-208)', () => {
    const p = profile({ slug: 'a'.repeat(65) })
    expect(profileProblems(p, [p], modes).slug).toBe('Use at most 64 characters (now 65).')
    const ok = profile({ slug: 'a'.repeat(64) })
    expect(profileProblems(ok, [ok], modes).slug).toBeUndefined()
  })

  // The cases of Go's CheckSlug, which refuses the save (LW-224):
  // internal/domain/workspace/testdata/slug_rule.json.
  const slugRule = JSON.parse(
    readFileSync(resolve(import.meta.dirname, '../../../../internal/domain/workspace/testdata/slug_rule.json'), 'utf8'),
  ) as { slug: string; valid: boolean }[]
  it('has the Go slug rule cases', () => expect(slugRule.length).toBeGreaterThan(20))
  it.each(slugRule.map((c) => [c.slug, c.valid]))('hints a slug as Go checks it: %j valid = %j', (slug, valid) => {
    const p = profile({ slug })
    expect(profileProblems(p, [p], modes).slug === undefined).toBe(valid)
  })

  it('hints a duplicate slug and bad slugs', () => {
    const a = profile()
    const b = profile({ id: 'B', slug: 'print' })
    expect(profileProblems(b, [a, b], modes).slug).toContain('already used')
    expect(profileProblems(profile({ slug: 'Print!' }), [], modes).slug).toContain('lowercase')
  })

  it('checks that outputPattern names a file that fits the format (LW-132)', () => {
    const hint = (outputPattern: string, targetFormat = 'pdf') => profileProblems(profile({ outputPattern, targetFormat }), [], modes).outputPattern
    expect(hint('exports/')).toContain('file name')
    expect(hint('exports/.')).toContain('file name')
    expect(hint('a\\b.pdf')).toContain('"/"')
    expect(hint('x.epub')).toContain('.pdf')
    expect(hint('x.pdf', 'epub')).toContain('.epub')
    expect(hint('exports/', 'tex-bundle')).toContain('file name')
    expect(hint('x.PDF')).toBeUndefined()
    expect(hint('x.epub', 'epub')).toBeUndefined()
    expect(hint('exports/x', 'tex-bundle')).toBeUndefined()
    expect(hint('exports/x.zip', 'tex-bundle')).toBeUndefined()
  })

  it('refuses an outputPattern the export could never write (LW-179)', () => {
    const hint = (outputPattern: string, targetFormat = 'pdf') => profileProblems(profile({ outputPattern, targetFormat }), [], modes).outputPattern
    expect(hint('/x.pdf')).toContain('inside the project')
    expect(hint('C:/x.pdf')).toContain('drive')
    expect(hint('exports/a:b.pdf')).toContain('":"')
    expect(hint('assets./x.pdf')).toContain('dot or a space')
    expect(hint('exports/bundle ', 'tex-bundle')).toContain('dot or a space')
    expect(hint('exports/.pdf')).toContain('before the extension')
    for (const p of ['nodes/x.pdf', 'Assets/x.pdf', './preambles/x.pdf', 'build/{date}.pdf']) expect(hint(p), p).toContain('belongs to the project')
    expect(hint('Assets', 'tex-bundle')).toContain('belongs to the project')
    expect(hint('Project.luz.json', 'tex-bundle')).toContain('project file')
    for (const p of ['nodes.pdf', 'exports/nodes/x.pdf', 'my-assets/x.pdf']) expect(hint(p), p).toBeUndefined()
    expect(hint('exports/nodes', 'tex-bundle')).toBeUndefined()
  })

  it('checks outputPattern tokens against the composition mode', () => {
    expect(profileProblems(profile({ compositionId: SPLIT.id }), [], modes).outputPattern).toContain('{nodeSlug}')
    expect(profileProblems(profile({ outputPattern: 'x-{nodeSlug}.pdf' }), [], modes).outputPattern).toContain('split')
    expect(profileProblems(profile({ outputPattern: 'x-{title}.pdf' }), [], modes).outputPattern).toContain('{title}')
    expect(profileProblems(profile({ outputPattern: '../x.pdf' }), [], modes).outputPattern).toContain('inside the project')
    expect(profileProblems(profile({ outputPattern: 'x}.pdf' }), [], modes).outputPattern).toContain('Unmatched')
  })

  it('checks geometry like PageGeometry.Validate, except for epub', () => {
    const bad = profile({ pageGeometry: { ...DEFAULT_GEOMETRY, marginInnerMm: 80, marginOuterMm: 70, bleedMm: -1 } })
    const p = profileProblems(bad, [], modes)
    expect(p['pageGeometry.marginInnerMm']).toContain('less than the page width')
    expect(p['pageGeometry.bleedMm']).toContain('negative')
    expect(profileProblems({ ...bad, targetFormat: 'epub', outputPattern: 'x.epub' }, [], modes)).toEqual({})
  })

  it('requires a path for a custom preamble', () => {
    expect(profileProblems(profile({ preambleSource: 'custom_file' }), [], modes).customPreamblePath).toBeDefined()
  })
})

describe('useExportProfilesStore', () => {
  it('creates a profile with Go defaults, a unique slug and a valid ULID', () => {
    const s = setup(manifest([profile({ slug: 'new-pdf' })]))
    const p = s.create()
    expect(p).toMatchObject({
      name: 'New PDF',
      slug: 'new-pdf-2',
      enabledInBatch: true,
      compositionId: MERGED.id,
      targetFormat: 'pdf',
      outputPattern: 'exports/{projectSlug}-{profileSlug}.pdf',
      engineId: 'lualatex',
      preambleSource: 'solver',
      pageGeometry: DEFAULT_GEOMETRY,
    })
    expect(p.id).toMatch(/^[0-7][0-9A-HJKMNP-TV-Z]{25}$/)
    expect(s.dirty).toBe(true)
    expect(defaultOutputPattern('epub', true)).toBe('exports/{projectSlug}-{profileSlug}-{nodeSlug}.epub')
  })

  it('duplicates with a new id and unique slug, and deletes', () => {
    const s = setup()
    const copy = s.duplicate('01JPROFILE0000000000000000')!
    expect(copy.slug).toBe('print-2')
    expect(copy.name).toBe('Print (copy)')
    expect(copy.id).not.toBe('01JPROFILE0000000000000000')
    expect(s.draft.map((p) => p.slug)).toEqual(['print', 'print-2'])
    s.remove(copy.id)
    expect(s.draft).toHaveLength(1)
  })

  it('save sends the whole edited list with SaveExportProfiles', async () => {
    const s = setup()
    s.update('01JPROFILE0000000000000000', { ...s.draft[0]!, name: 'Print A5' })
    s.create('Ebook')
    expect(await s.save()).toBe(true)
    expect(t.saves()).toHaveLength(1)
    expect(t.saves()[0]!.map((p) => [p.name, p.slug])).toEqual([['Print A5', 'print'], ['Ebook', 'ebook']])
    expect(s.dirty).toBe(false)
    expect(s.draft.map((p) => p.name)).toEqual(['Print A5', 'Ebook'])
  })

  it('blocks Save while a profile has problems', async () => {
    const s = setup()
    s.duplicate('01JPROFILE0000000000000000')
    s.update(s.draft[1]!.id, { ...s.draft[1]!, slug: 'print' })
    expect(s.invalidCount).toBe(2) // both profiles share the slug
    expect(s.canSave).toBe(false)
    expect(await s.save()).toBe(false)
    expect(t.saves()).toHaveLength(0)
  })

  it('a Go validation error is shown and the list is not lost', async () => {
    t.fail = { code: 'ERR_VALIDATION_FAILED', message: 'invalid project data: exportProfiles[0].slug' }
    const s = setup()
    s.create('Ebook')
    expect(await s.save()).toBe(false)
    expect(s.error?.code).toBe('ERR_VALIDATION_FAILED')
    expect(useWorkspaceStore().lastError?.code).toBe('ERR_VALIDATION_FAILED')
    expect(s.dirty).toBe(true)
    expect(s.draft.map((p) => p.name)).toEqual(['Print', 'Ebook'])
  })

  it('follows the manifest while clean, keeps the draft while dirty, reverts', async () => {
    const s = setup()
    useWorkspaceStore().manifest = manifest([profile({ name: 'From Go' })])
    await nextTick()
    expect(s.draft[0]!.name).toBe('From Go')
    s.create()
    useWorkspaceStore().manifest = manifest([profile({ name: 'Again' })])
    await nextTick()
    expect(s.draft).toHaveLength(2)
    s.revert()
    expect(s.draft.map((p) => p.name)).toEqual(['Again'])
  })
})

describe('project switch (LW-213)', () => {
  it('unsaved profile edits refuse the switch; a clean draft follows the new project', async () => {
    const s = setup()
    const ws = useWorkspaceStore()
    s.create()
    await ws.closeProject()
    expect(t.calls.map(([m]) => m)).not.toContain('ProjectBridge.CloseProject')
    expect(ws.lastError?.message).toContain('Unsaved export profile changes')
    expect(s.draft).toHaveLength(2)

    s.revert()
    await ws.closeProject()
    expect(t.calls.map(([m]) => m)).toContain('ProjectBridge.CloseProject')
    expect(s.draft).toEqual([])
    expect(s.dirty).toBe(false)
  })
})

describe('new profiles start from the project engineConfig (LW-206)', () => {
  it('copies the default engine, preamble options and custom preamble file', () => {
    const m = manifest([])
    ;(m as unknown as { engineConfig: unknown }).engineConfig = {
      defaultEngine: 'pdflatex',
      preambleOptions: { 'core.babel': 'english', 'core.microtype': null },
      customPreambleFile: 'preambles/book.tex',
    }
    const s = setup(m)
    const p = s.create()
    expect(p.engineId).toBe('pdflatex')
    expect(p.preambleValues).toEqual({ 'core.babel': 'english', 'core.microtype': null })
    expect(p.preambleSource).toBe('custom_file')
    expect(p.customPreamblePath).toBe('preambles/book.tex')
    // A copy: editing the profile never touches the manifest.
    p.preambleValues!['core.babel'] = 'brazilian'
    expect((m as unknown as { engineConfig: { preambleOptions: Record<string, unknown> } }).engineConfig.preambleOptions['core.babel']).toBe('english')
  })

  it('without an engineConfig keeps the built-in defaults', () => {
    const p = setup(manifest([])).create()
    expect(p.engineId).toBe('lualatex')
    expect(p.preambleSource).toBe('solver')
    expect(p.preambleValues).toBeUndefined()
    expect(p.customPreamblePath).toBeUndefined()
  })
})

describe('a save that ends late (LW-264)', () => {
  /** Another window made `m` the open project. */
  let open: (m: ProjectManifest) => void = () => {}
  beforeEach(() => {
    let seq = 0
    t.on = ((topic: string, cb: (p: unknown) => void) => {
      if (topic === 'project:manifest-updated') open = (payload) => cb({ topic, seq: ++seq, payload })
      return () => {}
    }) as typeof t.on
  })

  /** Holds SaveExportProfiles; the result settles it. */
  function hold(): { ok: () => void; fail: (e: unknown) => void } {
    const h = { ok: (): void => {}, fail: (e: unknown): void => void e }
    const call = t.call.bind(t)
    t.call = <T>(method: string, args: unknown[]): Promise<T> => {
      const p = call<T>(method, args)
      if (method !== 'ExportBridge.SaveExportProfiles') return p
      return new Promise<T>((resolve, reject) => {
        h.ok = () => resolve(undefined as T)
        h.fail = reject
      })
    }
    return h
  }
  const other = (): ProjectManifest => ({ ...manifest([profile({ name: 'Other' })]), projectId: 'q' }) as ProjectManifest

  it('its error is not shown on the project opened meanwhile', async () => {
    const held = hold()
    const s = setup()
    s.create()
    const saving = s.save()
    open(other())
    held.fail({ code: 'ERR_INTERNAL', message: 'x' })
    expect(await saving).toBe(false)
    expect(s.error).toBeNull()
    expect(useWorkspaceStore().lastError).toBeNull()
    expect(s.saving).toBe(false)
    expect(s.draft.map((p) => p.name)).toEqual(['Other'])
  })

  it('its success does not mark edits of the new project as saved', async () => {
    const held = hold()
    const s = setup()
    s.create()
    const saving = s.save()
    open(other())
    s.create()
    held.ok()
    await saving
    expect(s.dirty).toBe(true)
  })

  it('an edit made while saving stays unsaved and survives the manifest event', async () => {
    const held = hold()
    const s = setup()
    s.create('First')
    const saving = s.save()
    s.create('Second')
    held.ok()
    expect(await saving).toBe(true)
    expect(s.dirty).toBe(true)
    useWorkspaceStore().manifest = manifest(t.saves()[0])
    await nextTick()
    expect(s.draft.map((p) => p.name)).toEqual(['Print', 'First', 'Second'])
  })
})
