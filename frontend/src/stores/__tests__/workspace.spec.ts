import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { setTransport, type BridgeError, type Transport } from '../../bridge'
import type { ProjectManifest } from '../../types/manifest'
import { useWorkspaceStore } from '../workspace'
import { useLayoutStore } from '../layout'
import WelcomeScreen from '../../components/welcome/WelcomeScreen.vue'
import App from '../../App.vue'

function manifest(id: string, title = `Book ${id}`): ProjectManifest {
  return {
    schemaVersion: '1.0.0',
    projectId: id,
    title,
    authors: [],
    defaultLanguage: 'pt-BR',
    engineConfig: { defaultEngine: 'lualatex', preambleOptions: {}, customPreambleFile: null },
    tree: [{ id: 'n1', title: 'Chapter', slug: 'chapter', hasContent: true, excludeFromDefaultBuild: false, children: [] }],
    compositions: [],
    exportProfiles: [],
  }
}

const notOpen: BridgeError = { code: 'ERR_PROJECT_NOT_OPEN', message: 'no project is open' }

type Handler = (args: unknown[]) => unknown

/** Fake transport: answers calls from `handlers` (a thrown/rejected value rejects) and lets tests emit hub envelopes. */
class FakeTransport implements Transport {
  calls: [string, unknown[]][] = []
  handlers: Record<string, Handler> = {}
  private subs = new Map<string, Set<(p: unknown) => void>>()
  private seq = 0

  call<T>(method: string, args: unknown[]): Promise<T> {
    this.calls.push([method, args])
    const h = this.handlers[method]
    if (!h) return Promise.reject({ code: 'ERR_INTERNAL', message: `unexpected call ${method}` })
    try {
      return Promise.resolve(h(args) as T)
    } catch (e) {
      return Promise.reject(e)
    }
  }

  on(topic: string, cb: (p: unknown) => void): () => void {
    const set = this.subs.get(topic) ?? new Set()
    this.subs.set(topic, set)
    set.add(cb)
    return () => set.delete(cb)
  }

  emit(topic: string, payload: unknown, originWindowId?: string): void {
    const env = { topic, seq: ++this.seq, payload, ...(originWindowId ? { originWindowId } : {}) }
    for (const cb of [...(this.subs.get(topic) ?? [])]) cb(env)
  }

  methods(): string[] {
    return this.calls.map(([m]) => m)
  }
}

function reject(e: BridgeError): Handler {
  return () => {
    throw e
  }
}

let t: FakeTransport

beforeEach(() => {
  t = new FakeTransport()
  setTransport(t)
  setActivePinia(createPinia())
})

afterEach(() => setTransport(null))

describe('useWorkspaceStore: project lifecycle', () => {
  it('starts closed', () => {
    const s = useWorkspaceStore()
    expect(s.manifest).toBeNull()
    expect(s.isOpen).toBe(false)
    expect(s.lastError).toBeNull()
  })

  it('init loads the project Go has open, and treats ERR_PROJECT_NOT_OPEN as none', async () => {
    t.handlers['ProjectBridge.GetActiveProject'] = () => manifest('p1')
    const s = useWorkspaceStore()
    await s.init()
    expect(s.manifest?.projectId).toBe('p1')

    setActivePinia(createPinia())
    t.handlers['ProjectBridge.GetActiveProject'] = reject(notOpen)
    const s2 = useWorkspaceStore()
    await s2.init()
    expect(s2.isOpen).toBe(false)
    expect(s2.lastError).toBeNull()
  })

  it('init drops its result when a manifest event arrived while GetActiveProject ran (LW-201)', async () => {
    let resolve!: (m: ProjectManifest) => void
    t.handlers['ProjectBridge.GetActiveProject'] = () => new Promise<ProjectManifest>((r) => (resolve = r))
    const s = useWorkspaceStore()
    const loading = s.init()
    t.emit('project:manifest-updated', manifest('p1', 'Newer'))
    resolve(manifest('p1', 'Older'))
    await loading
    expect(s.manifest?.title).toBe('Newer')

    setActivePinia(createPinia())
    let rejectIt!: (e: unknown) => void
    t.handlers['ProjectBridge.GetActiveProject'] = () => new Promise<ProjectManifest>((_, r) => (rejectIt = r))
    const s2 = useWorkspaceStore()
    const loading2 = s2.init()
    t.emit('project:manifest-updated', manifest('p2'))
    rejectIt({ code: 'ERR_INTERNAL', message: 'stale failure' })
    await loading2
    expect(s2.manifest?.projectId).toBe('p2')
    expect(s2.lastError).toBeNull()
  })

  it('createProject sends the trimmed name (no path) and opens the result', async () => {
    t.handlers['ProjectBridge.CreateProjectInteractive'] = ([title]) => manifest('p1', String(title))
    const s = useWorkspaceStore()
    await s.createProject('  Meu Livro ')
    expect(t.calls).toEqual([['ProjectBridge.CreateProjectInteractive', ['Meu Livro', '']]])
    expect(s.isOpen).toBe(true)
    expect(s.manifest?.title).toBe('Meu Livro')
  })

  it('a new project opens its first chapter; an opened one does not (LW-334)', async () => {
    const group = { id: 'g', title: 'Part', slug: 'part', hasContent: false, excludeFromDefaultBuild: false, children: manifest('x').tree }
    t.handlers['ProjectBridge.CreateProjectInteractive'] = () => ({ ...manifest('p1'), tree: [{ ...group, id: 'e', children: [] }, group] })
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p2')
    const s = useWorkspaceStore()
    const layout = useLayoutStore()
    const tabs = () => (layout.root.type === 'tabGroup' ? layout.root.tabs.map((x) => [x.kind, x.targetId, x.title]) : null)
    await s.createProject('Book')
    expect(tabs()).toEqual([['node-editor', 'n1', 'Chapter']])
    await s.openProject()
    expect(tabs()).toEqual([])
  })

  it('openProject opens what Go returns; closeProject closes', async () => {
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p2')
    t.handlers['ProjectBridge.CloseProject'] = () => undefined
    const s = useWorkspaceStore()
    await s.openProject()
    expect(t.calls[0]).toEqual(['ProjectBridge.OpenProjectInteractive', []])
    expect(s.manifest?.projectId).toBe('p2')
    await s.closeProject()
    expect(s.isOpen).toBe(false)
    expect(s.manifest).toBeNull()
  })

  it('switch guards are skipped while no project is open (LW-217)', async () => {
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p1')
    const s = useWorkspaceStore()
    let asked = 0
    s.onBeforeProjectSwitch(() => {
      asked += 1
      return 'busy'
    })
    await s.openProject()
    expect(asked).toBe(0)
    expect(s.manifest?.projectId).toBe('p1')
  })

  it('switch guards run before the create/open dialog and a refusal shows no dialog (LW-217)', async () => {
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p2')
    t.handlers['ProjectBridge.CreateProjectInteractive'] = () => manifest('p3')
    t.handlers['ProjectBridge.CloseProject'] = () => undefined
    const s = useWorkspaceStore()
    s.manifest = manifest('p1')
    const order: string[] = []
    let reason: string | null = 'An export is running'
    s.onBeforeProjectSwitch(() => {
      order.push(`guard:${t.calls.length}`)
      return reason
    })
    await s.openProject()
    await s.createProject('X')
    await s.closeProject()
    expect(t.calls).toEqual([])
    expect(s.lastError).toEqual({ code: 'ERR_VALIDATION_FAILED', message: 'An export is running' })
    expect(s.manifest?.projectId).toBe('p1')

    reason = null
    order.length = 0
    await s.openProject()
    expect(order).toEqual(['guard:0'])
    expect(t.methods()).toEqual(['ProjectBridge.OpenProjectInteractive'])
    await s.createProject('X')
    expect(order).toEqual(['guard:0', 'guard:1'])
    expect(t.methods()).toEqual(['ProjectBridge.OpenProjectInteractive', 'ProjectBridge.CreateProjectInteractive'])
  })

  it('a throwing project-change hook does not stop the other hooks or the layout reset (LW-217)', () => {
    const s = useWorkspaceStore()
    const layout = useLayoutStore()
    s.manifest = manifest('p1')
    const err = vi.spyOn(console, 'error').mockImplementation(() => {})
    let ran = false
    s.onProjectChange(() => {
      throw new Error('boom')
    })
    s.onProjectChange(() => {
      ran = true
    })
    const before = layout.root
    t.emit('project:manifest-updated', manifest('p2'))
    expect(ran).toBe(true)
    expect(layout.root).not.toBe(before)
    expect(s.manifest?.projectId).toBe('p2')
    expect(err).toHaveBeenCalled()
    err.mockRestore()
  })

  it('an owner has one hook of each kind: a later one replaces it (LW-264)', async () => {
    const s = useWorkspaceStore()
    s.manifest = manifest('p1')
    const ran: string[] = []
    const old = [s.onBeforeProjectSwitch(() => 'old state', 'store'), s.onProjectChange(() => ran.push('old'), 'store')]
    s.onBeforeProjectSwitch(() => null, 'store')
    s.onProjectChange(() => ran.push('new'), 'store')
    const remove = s.onProjectChange(() => ran.push('other'), 'another')
    t.handlers['ProjectBridge.CloseProject'] = () => undefined
    await s.closeProject()
    expect(s.manifest).toBeNull()
    expect(ran).toEqual(['new', 'other'])
    old.forEach((off) => off()) // must not remove the hooks that replaced them
    remove()
    t.emit('project:manifest-updated', manifest('p2'))
    expect(ran).toEqual(['new', 'other', 'new'])
  })

  it('a cancelled dialog (null) changes nothing', async () => {
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p1')
    const s = useWorkspaceStore()
    await s.openProject()
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => null
    t.handlers['ProjectBridge.CreateProjectInteractive'] = () => null
    await s.openProject()
    await s.createProject('X')
    expect(s.manifest?.projectId).toBe('p1')
    expect(s.lastError).toBeNull()
  })

  it.each([
    ['createProject', 'ProjectBridge.CreateProjectInteractive', (s: ReturnType<typeof useWorkspaceStore>) => s.createProject('X')],
    ['openProject', 'ProjectBridge.OpenProjectInteractive', (s: ReturnType<typeof useWorkspaceStore>) => s.openProject()],
    ['closeProject', 'ProjectBridge.CloseProject', (s: ReturnType<typeof useWorkspaceStore>) => s.closeProject()],
  ])('a rejected %s leaves the state unchanged and surfaces the code', async (_, method, run) => {
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p1')
    const s = useWorkspaceStore()
    await s.openProject()
    const before = s.manifest
    const err: BridgeError = { code: 'ERR_VALIDATION_FAILED', message: 'target directory is not empty' }
    t.handlers[method] = reject(err)

    await expect(run(s)).resolves.toBeUndefined()

    expect(s.manifest).toBe(before)
    expect(s.isOpen).toBe(true)
    expect(s.lastError).toEqual(err)
    expect(s.busy).toBe(false)
    s.dismissError()
    expect(s.lastError).toBeNull()
  })

  it('runs one create/open at a time (one folder dialog)', async () => {
    let release: (m: ProjectManifest) => void = () => {}
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => new Promise<ProjectManifest>((r) => (release = r))
    const s = useWorkspaceStore()
    const first = s.openProject()
    expect(s.busy).toBe(true)
    await s.openProject()
    await s.createProject('X')
    expect(t.methods()).toEqual(['ProjectBridge.OpenProjectInteractive'])
    release(manifest('p1'))
    await first
    expect(s.busy).toBe(false)
    expect(s.manifest?.projectId).toBe('p1')
  })

  it('opening a different project resets the layout; the same project keeps it', async () => {
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p1')
    const s = useWorkspaceStore()
    const layout = useLayoutStore()
    await s.openProject()
    layout.open({ id: 't1', kind: 'node-editor', targetId: 'n1', title: 'Chapter', pinned: false })

    t.emit('project:manifest-updated', manifest('p1', 'Renamed'))
    expect(layout.root.type === 'tabGroup' && layout.root.tabs.length).toBe(1)

    t.emit('project:manifest-updated', manifest('p2'))
    expect(layout.root.type === 'tabGroup' && layout.root.tabs.length).toBe(0)
  })
})

describe('useWorkspaceStore: events of a project left before (LW-286)', () => {
  const EVENT = 'project:manifest-updated'
  const ACTIVE = 'ProjectBridge.GetActiveProject'

  async function closed(): Promise<ReturnType<typeof useWorkspaceStore>> {
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p1')
    t.handlers['ProjectBridge.CloseProject'] = () => undefined
    t.handlers[ACTIVE] = reject(notOpen)
    const s = useWorkspaceStore()
    await s.openProject()
    t.emit(EVENT, manifest('p1', 'Renamed'))
    expect(s.manifest?.title).toBe('Renamed')
    await s.closeProject()
    return s
  }

  it('a late event does not bring a closed project back', async () => {
    const s = await closed()
    t.emit(EVENT, manifest('p1', 'Late'))
    expect(s.manifest).toBeNull()
    await flushPromises()
    expect(s.manifest).toBeNull()
    expect(s.lastError).toBeNull()
  })

  it('a late event does not replace the project opened since', async () => {
    const s = await closed()
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p2')
    t.handlers[ACTIVE] = () => manifest('p2')
    await s.openProject()
    t.emit(EVENT, manifest('p1', 'Late'))
    await flushPromises()
    expect(s.manifest?.projectId).toBe('p2')
    t.emit(EVENT, manifest('p2', 'Renamed too'))
    expect(s.manifest?.title).toBe('Renamed too')
  })

  it('a project left and opened again follows its events as before', async () => {
    const s = await closed()
    await s.openProject()
    t.emit(EVENT, manifest('p1', 'Again'))
    expect(s.manifest?.title).toBe('Again')
  })

  it('shows a closed project that Go has open again, as Go has it now', async () => {
    const s = await closed()
    t.handlers[ACTIVE] = () => manifest('p1', 'Newest')
    t.emit(EVENT, manifest('p1', 'Late'))
    await flushPromises()
    expect(s.manifest?.title).toBe('Newest')
  })

  it('asks again when a manifest was set while Go was answering', async () => {
    const s = await closed()
    const answers: ((m: ProjectManifest) => void)[] = []
    t.handlers[ACTIVE] = () => new Promise<ProjectManifest>((r) => answers.push(r))
    t.emit(EVENT, manifest('p1', 'Late'))
    await s.openProject()
    t.emit(EVENT, manifest('p1', 'Newest'))
    answers[0]!(manifest('p1', 'Old answer'))
    await flushPromises()
    expect(s.manifest?.title).toBe('Newest')
    expect(answers).toHaveLength(2)
    answers[1]!(manifest('p1', 'Newest'))
    await flushPromises()
    expect(s.manifest?.title).toBe('Newest')
  })
})

describe('useWorkspaceStore: removed nodes (LW-188)', () => {
  function withTree(tree: ProjectManifest['tree']): ProjectManifest {
    return { ...manifest('p1'), tree }
  }
  const leaf = (id: string, children: ProjectManifest['tree'] = []) =>
    ({ id, title: id, slug: id, hasContent: true, excludeFromDefaultBuild: false, children })
  function allTabs() {
    const layout = useLayoutStore()
    const out: { id: string, targetId: string }[] = []
    const walk = (n: typeof layout.root): void => {
      if (n.type === 'tabGroup') out.push(...n.tabs)
      else {
        walk(n.first)
        walk(n.second)
      }
    }
    walk(layout.root)
    return out
  }

  it('closes the editor tabs of deleted nodes (subtree included) in every group and tells the hooks', () => {
    const s = useWorkspaceStore()
    const layout = useLayoutStore()
    t.emit('project:manifest-updated', withTree([leaf('a', [leaf('a1')]), leaf('b')]))
    layout.open({ id: 't-a1', kind: 'node-editor', targetId: 'a1', title: 'a1', pinned: false })
    layout.open({ id: 't-b', kind: 'node-editor', targetId: 'b', title: 'b', pinned: false })
    // A second group: t-b duplicated into it, plus t-a and a non-editor tab.
    layout.split(layout.focusedGroupId, 'horizontal', 't-b', 'duplicate')
    layout.open({ id: 't-a', kind: 'node-editor', targetId: 'a', title: 'a', pinned: false })
    expect(layout.root.type).toBe('split')
    layout.open({ id: 't-prof', kind: 'export-profiles', targetId: 'a', title: 'Profiles', pinned: false })
    const removed: string[][] = []
    s.onNodesRemoved((ids) => removed.push([...ids].sort()))

    t.emit('project:manifest-updated', withTree([leaf('b')]))
    expect(removed).toEqual([['a', 'a1']])
    expect(allTabs().map((x) => x.targetId).filter((id) => id === 'a' || id === 'a1')).toEqual(['a'])
    expect(allTabs().every((x) => x.id === 't-prof' || x.targetId === 'b')).toBe(true)
  })

  it('a manifest with the same tree, or another project, does not call the hooks', () => {
    const s = useWorkspaceStore()
    const tree = [leaf('a')]
    t.emit('project:manifest-updated', withTree(tree))
    let calls = 0
    s.onNodesRemoved(() => calls++)
    t.emit('project:manifest-updated', { ...withTree(tree), title: 'Renamed' })
    t.emit('project:manifest-updated', withTree([leaf('a'), leaf('new')]))
    t.emit('project:manifest-updated', { ...manifest('p2'), tree: [] })
    expect(calls).toBe(0)
  })
})

describe('useWorkspaceStore: project:manifest-updated', () => {
  it('replaces the manifest, including the echo of this window\'s own mutation (origin "")', () => {
    const s = useWorkspaceStore()
    t.emit('project:manifest-updated', manifest('p1'))
    expect(s.manifest?.projectId).toBe('p1')
    const next = manifest('p1', 'Renamed')
    t.emit('project:manifest-updated', next)
    expect(s.manifest).toEqual(next)
  })

  it('ignores payloads that are not a manifest', () => {
    const s = useWorkspaceStore()
    t.emit('project:manifest-updated', manifest('p1'))
    t.emit('project:manifest-updated', { nope: true })
    t.emit('project:manifest-updated', null)
    expect(s.manifest?.projectId).toBe('p1')
  })
})

describe('useWorkspaceStore: tree actions', () => {
  it('call the bridge with the given arguments', async () => {
    const created = { id: 'n2', title: 'New', slug: 'new', hasContent: true, excludeFromDefaultBuild: false, children: [] }
    t.handlers['ProjectBridge.CreateNode'] = () => created
    for (const m of ['RenameNode', 'MoveNode', 'DeleteNode', 'UpdateNodeMetadata']) {
      t.handlers[`ProjectBridge.${m}`] = () => undefined
    }
    const s = useWorkspaceStore()
    const req = { parentId: '', title: 'New', role: 'chapter', hasContent: true }

    await expect(s.createNode(req)).resolves.toEqual(created)
    await expect(s.renameNode('n1', 'T')).resolves.toBe(true)
    await expect(s.moveNode('n1', 'p', 0)).resolves.toBe(true)
    await expect(s.deleteNode('n1')).resolves.toBe(true)
    await expect(s.updateNodeMetadata('n1', 'chapter', true, { 'com.x': { a: 1 } })).resolves.toBe(true)

    expect(t.calls).toEqual([
      ['ProjectBridge.CreateNode', [req]],
      ['ProjectBridge.RenameNode', ['n1', 'T']],
      ['ProjectBridge.MoveNode', ['n1', 'p', 0]],
      ['ProjectBridge.DeleteNode', ['n1']],
      ['ProjectBridge.UpdateNodeMetadata', ['n1', 'chapter', true, { 'com.x': { a: 1 } }]],
    ])
  })

  it('a rejected tree action keeps the manifest and surfaces the code', async () => {
    const s = useWorkspaceStore()
    t.emit('project:manifest-updated', manifest('p1'))
    const before = s.manifest
    t.handlers['ProjectBridge.DeleteNode'] = reject({ code: 'ERR_LAST_NODE_PROTECTED', message: 'last content node' })
    t.handlers['ProjectBridge.CreateNode'] = reject({ code: 'ERR_VALIDATION_FAILED', message: 'bad title' })

    await expect(s.deleteNode('n1')).resolves.toBe(false)
    expect(s.lastError?.code).toBe('ERR_LAST_NODE_PROTECTED')
    await expect(s.createNode({ parentId: '', title: '', role: '', hasContent: true })).resolves.toBeNull()
    expect(s.lastError?.code).toBe('ERR_VALIDATION_FAILED')
    expect(s.manifest).toBe(before)
  })
})

describe('WelcomeScreen', () => {
  it('creates with the typed name and opens; buttons disable while busy', async () => {
    let release: (m: ProjectManifest | null) => void = () => {}
    t.handlers['ProjectBridge.CreateProjectInteractive'] = () => new Promise((r) => (release = r))
    const w = mount(WelcomeScreen)
    const createBtn = w.get('[data-testid="luz-welcome-create-button"]')
    expect(createBtn.attributes('disabled')).toBeDefined()

    await w.get('[data-testid="luz-welcome-name"]').setValue('Livro')
    expect(createBtn.attributes('disabled')).toBeUndefined()
    await w.get('[data-testid="luz-welcome-create"]').trigger('submit')

    expect(t.calls).toEqual([['ProjectBridge.CreateProjectInteractive', ['Livro', '']]])
    expect(w.get('[data-testid="luz-welcome-open-button"]').attributes('disabled')).toBeDefined()
    release(null)
    await flushPromises()
    expect(w.get('[data-testid="luz-welcome-open-button"]').attributes('disabled')).toBeUndefined()
    w.unmount()
  })

  it('open button asks Go for a folder', async () => {
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => null
    const w = mount(WelcomeScreen)
    await w.get('[data-testid="luz-welcome-open-button"]').trigger('click')
    expect(t.methods()).toEqual(['ProjectBridge.OpenProjectInteractive'])
    w.unmount()
  })
})

describe('App', () => {
  it('shows the welcome screen with no project, the layout once one is open, and errors as a toast', async () => {
    t.handlers['ProjectBridge.GetActiveProject'] = reject(notOpen)
    t.handlers['ProjectBridge.OpenProjectInteractive'] = () => manifest('p1', 'Meu Livro')
    t.handlers['ProjectBridge.CloseProject'] = reject({ code: 'ERR_INTERNAL', message: 'disk on fire' })
    const pinia = createPinia()
    setActivePinia(pinia)
    const w = mount(App, { global: { plugins: [pinia] } })
    await flushPromises()

    expect(w.find('[data-testid="luz-welcome"]').exists()).toBe(true)
    expect(w.find('[data-testid="luz-layout"]').exists()).toBe(false)
    expect(w.find('[data-testid="luz-toast"]').exists()).toBe(false)

    await w.get('[data-testid="luz-welcome-open-button"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-testid="luz-welcome"]').exists()).toBe(false)
    expect(w.find('[data-testid="luz-layout"]').exists()).toBe(true)
    expect(w.get('[data-testid="luz-project-title"]').text()).toBe('Meu Livro')

    await useWorkspaceStore().closeProject()
    await flushPromises()
    const toast = w.get('[data-testid="luz-toast"]')
    expect(toast.text()).toContain('ERR_INTERNAL')
    await w.get('[data-testid="luz-toast-dismiss"]').trigger('click')
    expect(w.find('[data-testid="luz-toast"]').exists()).toBe(false)
    w.unmount()
  })

  it('Close project puts the focus on the name field of the welcome screen (LW-286)', async () => {
    t.handlers['ProjectBridge.GetActiveProject'] = () => manifest('p1')
    t.handlers['ProjectBridge.CloseProject'] = () => undefined
    const pinia = createPinia()
    setActivePinia(pinia)
    const w = mount(App, { global: { plugins: [pinia] }, attachTo: document.body })
    await flushPromises()
    const button = w.get<HTMLButtonElement>('[data-testid="luz-close-project"]')
    button.element.focus()
    await button.trigger('click')
    await flushPromises()
    expect(document.activeElement).toBe(w.get('[data-testid="luz-welcome-name"]').element)
    w.unmount()
  })
})
