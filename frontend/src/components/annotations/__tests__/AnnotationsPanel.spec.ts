import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { Editor, JSONContent } from '@tiptap/core'
import { setTransport, windowId, type ast } from '../../../bridge'
import NodeEditorTab from '../../editor/NodeEditorTab.vue'
import { useAnchorsStore } from '../../../stores/anchors'
import { useDocumentsStore } from '../../../stores/documents'
import { diffOf } from '../diff'

const text = (value: string): JSONContent => ({ type: 'text', text: value })
const at = (id: string): JSONContent => ({ type: 'annotationAnchor', attrs: { id, pluginData: {} } })
const p = (...content: JSONContent[]): JSONContent => ({ type: 'paragraph', content })

function annotation(id: string, more: Partial<ast.Annotation> = {}): ast.Annotation {
  return { id, layer: 'notes', anchorId: `at-${id}`, authorType: 'user', authorId: 'me', kind: 'comment', body: `body ${id}`, resolved: false, pluginData: {}, ...more } as ast.Annotation
}
function proposal(id: string, originalText: string, proposedText: string, more: Partial<ast.Annotation> = {}): ast.Annotation {
  return annotation(id, { layer: 'plugin:org.ai', authorType: 'plugin', authorId: 'org.ai', kind: 'suggestion', body: '', originalText, proposedText, rationale: `why ${id}`, status: 'pending', ...more })
}

/** What Go has in the file. */
let file: { content: JSONContent[]; annotations: ast.Annotation[]; revision: number }
let calls: { method: string; args: unknown[] }[]
/** What ResolveAnnotationProposal does. */
let decide: (id: string, accept: boolean) => void
let listeners: Map<string, ((p: unknown) => void)[]>
/** Every save fails. */
let full = false
/** Loads wait for it. */
let slow: Promise<void> | null = null
/** Runs once, during the next save. */
let onSave: (() => void) | null = null
let seq = 0
let tabs = 0
let w: VueWrapper
let editor: Editor

const stored = () => ({
  document: structuredClone({ schemaVersion: '1.0.0', nodeId: 'n1', doc: { type: 'doc', content: file.content }, annotations: file.annotations, pluginData: {} }),
  revision: file.revision,
})
const names = () => calls.map((c) => c.method.split('.').at(-1)).filter((m) => /Node|Resolve/.test(m!))

beforeEach(() => {
  Object.assign(Range.prototype, { getClientRects: () => [], getBoundingClientRect: () => new DOMRect() })
  calls = []
  full = false
  onSave = null
  slow = null
  listeners = new Map()
  decide = (id) => {
    file.annotations = file.annotations.filter((a) => a.id !== id)
  }
  setActivePinia(createPinia())
  setTransport({
    call: async <T>(method: string, args: unknown[]) => {
      calls.push({ method, args })
      if (method.endsWith('LoadNodeDocument')) {
        await slow
        return stored() as T
      }
      if (method.endsWith('SaveNodeDocument')) {
        const during = onSave
        onSave = null
        during?.()
        if (full) throw { code: 'ERR_INTERNAL', message: 'disk' }
        const saved = JSON.parse(JSON.stringify(args[0])) as { doc: { content: JSONContent[] }; annotations: ast.Annotation[] }
        file = { content: saved.doc.content, annotations: saved.annotations, revision: file.revision + 1 }
        return file.revision as T
      }
      if (method.endsWith('ResolveAnnotationProposal')) {
        decide(args[1] as string, args[2] as boolean)
        file.revision += 1
        return stored() as T
      }
      return [] as T
    },
    on: (topic, cb) => {
      listeners.set(topic, [...(listeners.get(topic) ?? []), cb])
      return () => listeners.set(topic, (listeners.get(topic) ?? []).filter((c) => c !== cb))
    },
  })
})

afterEach(() => {
  w.unmount()
  useAnchorsStore().$dispose()
  setTransport(null)
  Reflect.deleteProperty(Range.prototype, 'getClientRects')
  Reflect.deleteProperty(Range.prototype, 'getBoundingClientRect')
})

async function open(content: JSONContent[], annotations: ast.Annotation[]): Promise<void> {
  file = { content, annotations, revision: 1 }
  const tab = { id: `a${(tabs += 1)}`, kind: 'node-editor' as const, targetId: 'n1', title: 'One', pinned: false }
  w = mount(NodeEditorTab, { props: { tab, groupId: 'g' }, attachTo: document.body })
  await flushPromises()
  editor = (w.get('.luz-node-editor__content').element as HTMLElement & { editor: Editor }).editor
  await click('luz-toggle-annotations')
}
const click = async (id: string, within = '') => {
  await w.get(`${within}[data-testid="${id}"]`).trigger('click')
  await flushPromises()
}
const item = (id: string) => `[data-annotation-id="${id}"] `
const listed = () => w.findAll('[data-testid="luz-annotation"]').map((i) => i.attributes('data-annotation-id'))
const marked = () => w.findAll('.luz-annotated').map((e) => e.element.textContent)
const emit = async (topic: string, payload: unknown, originWindowId = '') => {
  for (const cb of listeners.get(topic) ?? []) cb({ topic, originWindowId, seq: (seq += 1), payload })
  await flushPromises()
}

const page = () => [p(text('one '), at('at-b'), text('two three')), p(at('at-a'), text('four'))]

describe('AnnotationsPanel', () => {
  it('lists comments and pending suggestions in the order of the text, without those that have no place there', async () => {
    await open(page(), [
      annotation('lost'),
      annotation('a', { resolved: true }),
      proposal('b', 'two', '2'),
      proposal('old', 'x', 'y', { status: 'accepted' }),
      proposal('no', 'x', 'y', { status: 'rejected' }),
    ])
    expect(listed()).toEqual(['b', 'a'])
    expect(w.get('[data-testid="luz-toggle-annotations"]').text()).toBe('Annotations (1)')
    expect(w.get(item('b')).text()).toContain('why b')
    expect(w.get(item('b')).text()).toContain('org.ai')
    expect(w.get(item('a')).text()).toContain('body a')
    expect(w.get(item('a')).text()).toContain('resolved')
    expect(w.findAll('[data-testid="luz-proposal"]')).toHaveLength(1)

    // The anchor goes away with its paragraph.
    editor.commands.setTextSelection(1)
    editor.commands.deleteNode('paragraph')
    await flushPromises()
    expect(listed()).toEqual(['a'])
    expect(w.get('[data-testid="luz-toggle-annotations"]').text()).toBe('Annotations')
    editor.commands.undo()
    await flushPromises()
    expect(listed()).toEqual(['b', 'a'])
  })

  it('shows what changes, and filters by layer', async () => {
    await open(page(), [annotation('a'), proposal('b', 'two three', 'two thirds')])
    expect(w.get('[data-testid="luz-proposal-diff"]').html()).toMatch(/two <del[^>]*>three<\/del><ins[^>]*>thirds<\/ins>/)
    const layer = w.get('[data-testid="luz-annotations-layer"]')
    expect(layer.findAll('option').map((o) => o.text())).toEqual(['All', 'notes', 'org.ai'])
    await layer.setValue('plugin:org.ai')
    expect(listed()).toEqual(['b'])
    await click('luz-proposal-accept')
    expect(listed()).toEqual(['a']) // that layer has nothing left
  })

  it('says so when there is nothing', async () => {
    await open(page(), [])
    expect(w.find('[data-testid="luz-annotations-empty"]').exists()).toBe(true)
    expect(w.find('[data-testid="luz-annotations-layer"]').exists()).toBe(false)
    expect(w.get('[data-testid="luz-toggle-annotations"]').text()).toBe('Annotations')
  })

  it.each([['accept', true], ['reject', false]] as const)('%s asks Go, and the text comes from there', async (name, accept) => {
    await open(page(), [proposal('b', 'two', '2'), annotation('a')])
    decide = (id) => {
      file.annotations = file.annotations.map((a) => (a.id === id ? { ...a, status: accept ? 'accepted' : 'rejected', resolved: true } : a))
      if (accept) file.content = [p(text('one '), at('at-b'), text('2 three')), file.content[1]!]
    }
    w.get<HTMLElement>(`[data-testid="luz-proposal-${name}"]`).element.focus()
    await click(`luz-proposal-${name}`)
    expect(calls.find((c) => c.method.endsWith('ResolveAnnotationProposal'))!.args).toEqual(['n1', 'b', accept, windowId])
    expect(names()).toEqual(['LoadNodeDocument', 'ResolveAnnotationProposal', 'LoadNodeDocument'])
    expect(editor.getText()).toContain(accept ? 'one 2 three' : 'one two three')
    expect(listed()).toEqual(['a'])
    expect(marked()).toEqual([])
    expect(document.activeElement).toBe(w.get('[data-testid="luz-annotations"]').element)
  })

  it('a stale suggestion stays, with the reason, and the text is left alone', async () => {
    await open(page(), [proposal('b', 'TWO', '2')])
    decide = () => { throw { code: 'ERR_VALIDATION_FAILED', message: 'raw' } }
    await click('luz-proposal-accept')
    expect(listed()).toEqual(['b'])
    expect(w.get('[data-testid="luz-proposal-problem"]').text()).toContain('the text has changed')
    expect(editor.getText()).toContain('one two three')
    expect(names()).not.toContain('SaveNodeDocument')
    await click('luz-proposal-reject')
    expect(w.get('[data-testid="luz-proposal-problem"]').text()).toContain('cannot be rejected')
    decide = () => { throw { code: 'ERR_PROJECT_NOT_OPEN', message: 'No project.' } }
    await click('luz-proposal-accept')
    expect(w.get('[data-testid="luz-proposal-problem"]').text()).toBe('No project.')
    expect(w.get('[data-testid="luz-proposal-accept"]').attributes('disabled')).toBeUndefined()
  })

  it('saves the text on screen first, and asks nothing while it is in conflict', async () => {
    await open(page(), [proposal('b', 'two', '2'), proposal('c', 'four', '4', { anchorId: 'at-a' })])
    editor.commands.insertContentAt(1, 'typed ')
    await click('luz-proposal-accept', item('b'))
    expect(names()).toEqual(['LoadNodeDocument', 'SaveNodeDocument', 'ResolveAnnotationProposal', 'LoadNodeDocument'])
    expect(editor.getText()).toContain('typed one two three')

    editor.commands.insertContentAt(1, 'again ')
    await emit('document:updated', { nodeId: 'n1', originWindowId: 'w2', revision: 99 }, 'w2')
    expect(useDocumentsStore().get('n1')!.conflict).toBe(true)
    calls = []
    await click('luz-proposal-accept', item('c'))
    expect(names()).toEqual([])
    expect(w.get('[data-testid="luz-proposal-problem"]').text()).toContain('Keep mine')
  })

  it('Undo takes back an accepted change, and not what was typed before or after it', async () => {
    await open(page(), [proposal('b', 'two', '2')])
    decide = () => {
      file.annotations = []
      file.content = JSON.parse(JSON.stringify(file.content).replace('two', '2')) as JSONContent[]
    }
    editor.commands.insertContentAt(1, 'typed ')
    await click('luz-proposal-accept')
    expect(editor.getText()).toContain('typed one 2 three')
    editor.commands.insertContentAt(editor.state.doc.firstChild!.nodeSize - 1, '!')
    editor.commands.undo()
    expect(editor.getText()).toContain('typed one 2 three')
    editor.commands.undo()
    expect(editor.getText()).toContain('typed one two three')
  })

  it('also saves what was typed while the first save ran', async () => {
    await open(page(), [proposal('b', 'two', '2')])
    editor.commands.insertContentAt(1, 'typed ')
    onSave = () => editor.commands.insertContentAt(1, 'late ')
    await click('luz-proposal-accept')
    expect(names()).toEqual(['LoadNodeDocument', 'SaveNodeDocument', 'SaveNodeDocument', 'ResolveAnnotationProposal', 'LoadNodeDocument'])
    expect(editor.getText()).toContain('late typed one')
    expect(useDocumentsStore().get('n1')).toMatchObject({ dirty: false, conflict: false })
  })

  it('asks nothing when the text cannot be saved', async () => {
    await open(page(), [proposal('b', 'two', '2')])
    const store = useDocumentsStore()
    editor.commands.insertContentAt(1, 'typed ')
    full = true
    await click('luz-proposal-accept')
    expect(store.get('n1')!.dirty).toBe(true)
    expect(names()).not.toContain('ResolveAnnotationProposal')
    expect(w.get('[data-testid="luz-proposal-problem"]').text()).toContain('not saved yet')
  })

  it('waits for a change from another window before it asks', async () => {
    await open(page(), [proposal('b', 'two', '2')])
    file = { ...file, content: [p(text('new '), at('at-b'), text('two three'))], revision: 2 }
    let loaded = () => {}
    slow = new Promise((resolve) => (loaded = resolve))
    await emit('document:updated', { nodeId: 'n1', revision: 2 }, 'w2')
    let shown = ''
    decide = () => { shown = editor.getText() }
    await click('luz-proposal-accept')
    expect(names()).not.toContain('ResolveAnnotationProposal')
    loaded()
    await flushPromises()
    expect(shown).toContain('new two')
  })

  it('a suggestion without a status waits for a decision, and its text ends at what is not text', async () => {
    const waiting = proposal('b', 'two three', '2')
    Reflect.deleteProperty(waiting, 'status')
    await open([p(at('at-b'), text('two'), { type: 'hardBreak' }, text(' three'))], [waiting])
    expect(w.findAll('[data-testid="luz-proposal"]')).toHaveLength(1)
    await w.get(item('b')).trigger('mouseenter')
    expect(w.get('.luz-annotated').element.tagName).toBe('P')
  })

  it('takes one decision at a time', async () => {
    await open(page(), [proposal('b', 'two', '2')])
    const button = w.get<HTMLButtonElement>('[data-testid="luz-proposal-accept"]').element
    button.click()
    button.click()
    await flushPromises()
    expect(names().filter((n) => n === 'ResolveAnnotationProposal')).toHaveLength(1)
  })

  it('a double click decides about one suggestion only', async () => {
    await open(page(), [proposal('b', 'two', '2'), proposal('c', 'four', '4', { anchorId: 'at-a' })])
    for (const detail of [1, 2]) {
      w.get('[data-testid="luz-proposal-accept"]').element.dispatchEvent(new MouseEvent('click', { bubbles: true, detail }))
      await flushPromises()
    }
    expect(listed()).toEqual(['c'])
  })

  it('adds a new suggestion for this chapter, once', async () => {
    await open(page(), [])
    await emit('plugin:proposal-added', { nodeId: 'n2', proposal: proposal('x', 'two', '2') })
    await emit('plugin:proposal-added', null)
    expect(listed()).toEqual([])
    await emit('plugin:proposal-added', { nodeId: 'n1', proposal: proposal('b', 'two', '2') })
    expect(listed()).toEqual(['b'])
    file = { ...file, annotations: [proposal('b', 'two', '2')], revision: 2 }
    await emit('document:updated', { nodeId: 'n1', revision: 2 })
    expect(listed()).toEqual(['b'])
    await emit('plugin:proposal-added', { nodeId: 'n1', proposal: proposal('b', 'two', '2') })
    expect(listed()).toEqual(['b'])
    // Decided in another window: it does not come back from the event.
    file = { ...file, annotations: [], revision: 3 }
    await emit('document:updated', { nodeId: 'n1', revision: 3 }, 'w2')
    expect(listed()).toEqual([])
  })

  it('highlights the text of the annotation under the mouse or with the focus, without an edit', async () => {
    await open(
      [...page(), p(text('x'), { type: 'footnote', attrs: { id: '01J8ZQ6E2H5XKQ3M4N5P6R7S8T', pluginData: {} }, content: [at('at-n'), text('deep')] })],
      [annotation('a'), proposal('b', 'two', '2'), proposal('s', 'gone', '2', { anchorId: 'at-b' }), proposal('n', 'deep', '2')],
    )
    const hover = async (id: string, how = 'mouseenter') => {
      await w.get(item(id)).trigger(how)
      return marked()
    }
    expect(await hover('b')).toEqual(['two'])
    // It stays with its text while the author types above it.
    editor.commands.insertContentAt(1, '0')
    expect(marked()).toEqual(['two'])
    expect(await hover('b', 'mouseleave')).toEqual([])
    expect(await hover('a')).toEqual(['four'])
    expect(await hover('s')).toEqual(['0one two three'])
    expect(await hover('b', 'focusin')).toEqual(['two'])
    await hover('n')
    expect(w.get('.luz-annotated').attributes('data-type')).toBe('footnote')
    editor.commands.undo()
    expect(editor.getText()).toContain('one two three')
    expect(editor.getText()).not.toContain('0one')
    await click('luz-toggle-annotations')
    expect(marked()).toEqual([])
  })

  it('goes to the text and leaves the cursor alone', async () => {
    await open(page(), [annotation('a')])
    const scroll = vi.fn()
    Object.assign(Element.prototype, { scrollIntoView: scroll })
    const before = editor.state.selection
    await click('luz-annotation-reveal')
    expect(scroll.mock.contexts.map((e) => (e as Element).textContent)).toEqual(['four'])
    expect(marked()).toEqual(['four'])
    expect(editor.state.selection.eq(before)).toBe(true)
    Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
  })

  it('takes the place of the Inspector', async () => {
    await open(page(), [])
    await click('luz-toggle-inspector')
    expect(w.find('[data-testid="luz-annotations"]').exists()).toBe(false)
    expect(w.find('[data-testid="luz-inspector"]').exists()).toBe(true)
    await click('luz-toggle-inspector')
    expect(w.find('[data-testid="luz-inspector"]').exists()).toBe(false)
  })
})

describe('diffOf', () => {
  it.each([
    ['a b c', 'a x c', ['a ', 'b', 'x', ' c']],
    ['same', 'same', ['same', '', '', '']],
    ['a b', '', ['', 'a b', '', '']],
    ['a a', 'a a a', ['a a', '', ' a', '']],
    ['one', 'one two', ['one', '', ' two', '']],
  ])('%s → %s', (a, b, parts) => {
    const d = diffOf(a, b)
    expect([d.before, d.removed, d.added, d.after]).toEqual(parts)
    expect(d.before + d.removed + d.after).toBe(a)
    expect(d.before + d.added + d.after).toBe(b)
  })
})
