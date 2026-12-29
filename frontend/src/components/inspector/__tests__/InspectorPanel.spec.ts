import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { flushPromises, mount, type DOMWrapper, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import type { JSONContent } from '@tiptap/core'
import { NodeSelection } from '@tiptap/pm/state'
import { Editor } from '@tiptap/vue-3'
import { setTransport, type ast } from '../../../bridge'
import { createSchemaExtensions } from '../../../editor/schema'
import { useDocumentsStore } from '../../../stores/documents'
import InspectorPanel from '../InspectorPanel.vue'
import { useInspectorSchema } from '../schema'

type D = ast.PropertyDescriptor
const d = (key: string, control: string, defaultValue: unknown, more: object = {}): D =>
  ({ key, namespace: 'core', target: 'block', group: 'Structure', label: key, control, defaultValue, ...more }) as unknown as D
const choices = (...values: string[]) => ({ options: values.map((value) => ({ value, label: value })) })

const P = 'com.example.poems'
const SCHEMA: D[] = [
  d('mood', 'select', null, { namespace: P, group: 'Poem', ...choices('sad', 'glad') }),
  d('role', 'select', 'none', choices('none', 'chapter', 'section', 'subsection', 'epigraph', 'verse', `${P}.stanza`)),
  d('includeInToc', 'toggle', false),
  d('tocLevel', 'select', 1, { ...choices('1', '2', '3', '4'), visibleWhen: { key: 'includeInToc', equals: true } }),
  d('tocTitle', 'text', null),
  d('anchorId', 'text', null, { group: 'Links' }),
  d('textColor', 'color', null, { group: 'Appearance' }),
  d('meter', 'number', null, { namespace: P, group: 'Poem' }),
  d('source', 'url', null, { namespace: P, group: 'Poem' }),
  d('answers', 'anchor-picker', null, { namespace: P, group: 'Poem' }),
  d('shape', 'hologram', { sides: 3 }, { namespace: P, group: 'Poem' }),
  d('textColor', 'color', null, { target: 'span', group: 'Appearance' }),
  d('anchorId', 'text', null, { target: 'span', group: 'Links' }),
]

let calls = 0
let failure: unknown = null
let editor: Editor
let w: VueWrapper

const p = (text: string, attrs = {}, marks?: NonNullable<JSONContent['marks']>): JSONContent =>
  ({ type: 'paragraph', attrs, content: [{ type: 'text', text, ...(marks ? { marks } : {}) }] })

async function open(...content: JSONContent[]): Promise<void> {
  editor = new Editor({ extensions: createSchemaExtensions(), content: { type: 'doc', content } })
  w = mount(InspectorPanel, { props: { editor }, attachTo: document.body })
  await flushPromises()
}

const section = (target: 'block' | 'span') => w.find(`[data-testid="luz-inspector-${target}"]`)
const field = (key: string, ns = 'core', target: 'block' | 'span' = 'block') => section(target).find(`[data-property="${ns}:${key}"]`)
const keys = (target: 'block' | 'span') => section(target).findAll('[data-property]').map((f) => f.attributes('data-property')!.split(':')[1])
const problem = (f: DOMWrapper<Element>) => f.find('[data-testid="luz-inspector-problem"]')
async function select(from: number, to = from): Promise<void> {
  editor.commands.setTextSelection({ from, to })
  await nextTick()
}
const input = (f: DOMWrapper<Element>) => f.get('input[type=text]')
const shown = (f: DOMWrapper<Element>) => (input(f).element as HTMLInputElement).value
/** Types a text and stays in the field. */
async function type(f: DOMWrapper<Element>, value: string): Promise<void> {
  ;(input(f).element as HTMLInputElement).value = value
  await input(f).trigger('input')
}
/** Types a text and leaves the field. */
async function write(f: DOMWrapper<Element>, value: string): Promise<void> {
  await type(f, value)
  await input(f).trigger('change')
}
const attrs = (i = 0) => editor.state.doc.child(i).attrs

beforeEach(() => {
  calls = 0
  failure = null
  setActivePinia(createPinia())
  setTransport({
    call<T>(method: string): Promise<T> {
      expect(method).toBe('PluginAndWindowBridge.GetInspectorSchema')
      calls += 1
      return failure ? Promise.reject(failure) : Promise.resolve(SCHEMA as T)
    },
    on: () => () => {},
  })
})
afterEach(() => {
  w.unmount()
  editor.destroy()
  setTransport(null)
})

describe('InspectorPanel', () => {
  it('lists the properties of the block, Core first, and hides one whose condition is not met', async () => {
    await open(p('One'))
    expect(keys('block')).toEqual(['role', 'includeInToc', 'tocTitle', 'anchorId', 'textColor', 'mood', 'meter', 'source', 'answers', 'shape'])
    expect(w.findAll('h3').map((h) => h.text())).toEqual(['Structure', 'Links', 'Appearance', `Poem (${P})`])
    expect(section('span').exists()).toBe(false)
    await field('includeInToc').get('input').setValue(true)
    expect(attrs().includeInToc).toBe(true)
    // The choices are strings, the document has a number (D-26).
    expect((field('tocLevel').get('select').element as HTMLSelectElement).value).toBe('1')
    await field('tocLevel').get('select').setValue('3')
    expect(attrs().tocLevel).toBe(3)
  })

  it('writes Core to attrs and a plugin to its namespace, and takes a default out again', async () => {
    await open(p('One', { pluginData: { 'org.other.x': { keep: 1 } } }))
    await field('role').get('select').setValue('verse')
    await field('mood', P).get('select').setValue('sad')
    expect(attrs()).toMatchObject({ role: 'verse', pluginData: { 'org.other.x': { keep: 1 }, [P]: { mood: 'sad' } } })
    await field('role').get('select').setValue('none')
    await field('mood', P).get('select').setValue('')
    expect(attrs().role).toBe('none')
    expect(attrs().pluginData).toEqual({ 'org.other.x': { keep: 1 } })
    editor.commands.undo()
    await nextTick()
    expect(attrs().pluginData).not.toEqual({})
  })

  it('refuses an anchor id that Go would not save, or that the chapter has already', async () => {
    await open(p('One'), p('Two', { anchorId: 'two' }))
    for (const bad of ['capítulo', '-a', 'a b', 'a'.repeat(129)]) {
      await write(field('anchorId'), bad)
      expect(problem(field('anchorId')).text()).toContain('letters')
      expect(shown(field('anchorId'))).toBe(bad)
      expect(attrs().anchorId).toBeNull()
    }
    await write(field('anchorId'), 'two')
    expect(problem(field('anchorId')).text()).toContain('already used')
    expect(attrs(1).anchorId).toBe('two')
    await type(field('anchorId'), 'tw')
    expect(problem(field('anchorId')).exists()).toBe(false)
    await write(field('anchorId'), ' one.1 ')
    expect(problem(field('anchorId')).exists()).toBe(false)
    expect(attrs().anchorId).toBe('one.1')
    editor.commands.undo()
    await nextTick()
    expect(shown(field('anchorId'))).toBe('')
    editor.commands.redo()
    await nextTick()
    expect(shown(field('anchorId'))).toBe('one.1')
    await write(field('anchorId'), '')
    expect(attrs().anchorId).toBeNull()
  })

  it('checks colors, numbers, links and picked anchors', async () => {
    await open(p('One'))
    await write(field('textColor'), 'red')
    expect(problem(field('textColor')).text()).toContain('#RRGGBB')
    await write(field('textColor'), '#8b0000')
    expect(attrs().textColor).toBe('#8B0000')
    await field('textColor').get('button').trigger('click')
    expect(attrs().textColor).toBeNull()

    for (const bad of ['ten', '9007199254740993']) {
      await write(field('meter', P), bad)
      expect(problem(field('meter', P)).exists()).toBe(true)
    }
    await write(field('meter', P), 'ten')
    expect(shown(field('meter', P))).toBe('ten')
    await write(field('source', P), 'javascript:alert(1)')
    expect(problem(field('source', P)).exists()).toBe(true)
    await write(field('answers', P), 'a b')
    expect(problem(field('answers', P)).exists()).toBe(true)
    expect(attrs().pluginData).toEqual({})
    await write(field('meter', P), '2,5')
    await write(field('source', P), 'https://example.com')
    await write(field('answers', P), 'far')
    expect(attrs().pluginData).toEqual({ [P]: { meter: 2.5, source: 'https://example.com', answers: 'far' } })
    await write(field('meter', P), '')
    expect(attrs().pluginData[P]).not.toHaveProperty('meter')
  })

  it('shows a property of an unknown kind without editing it', async () => {
    await open(p('One'))
    expect(field('shape', P).get('output').text()).toBe('{"sides":3}')
    expect(field('shape', P).find('input, select').exists()).toBe(false)
  })

  it('offers chapter, section and subsection only for paragraphs and headings (D-32)', async () => {
    const roles = () => field('role').findAll('option').map((o) => o.text())
    await open({ type: 'blockquote', attrs: { role: 'chapter' }, content: [p('In a quote')] })
    await select(4)
    expect(roles()).toContain('chapter')
    const [quote, paragraph] = w.findAll('[data-testid="luz-inspector-choose"]')
    expect([quote!.text(), paragraph!.text()]).toEqual(['Quote', 'Paragraph'])
    await quote!.trigger('click')
    expect(roles()).toEqual(['chapter (not available here)', 'none', 'epigraph', 'verse', `${P}.stanza`])
    expect(problem(field('role')).text()).toContain('Only a paragraph or a heading')
    expect(attrs().role).toBe('chapter')
    await field('role').get('select').setValue('epigraph')
    expect(attrs().role).toBe('epigraph')
    expect(problem(field('role')).exists()).toBe(false)
    expect(editor.state.doc.child(0).child(0).attrs.role).toBe('none')
    // Moving the cursor goes back to the innermost block; a change does not.
    expect(quote!.attributes('aria-pressed')).toBe('true')
    await select(5)
    expect(w.findAll('[data-testid="luz-inspector-choose"]')[1]!.attributes('aria-pressed')).toBe('true')
  })

  it('edits the selected text, and the whole span from a cursor in it', async () => {
    await open(p('Hello big world'))
    await select(7, 10)
    expect(keys('span')).toEqual(['textColor', 'anchorId'])
    await write(field('textColor', 'core', 'span'), '#112233')
    const texts = () => (editor.getJSON().content![0]!.content ?? []).map((n) => [n.text, n.marks?.find((m) => m.type === 'semanticSpan')?.attrs?.textColor])
    expect(texts()).toEqual([['Hello ', undefined], ['big', '#112233'], [' world', undefined]])
    expect([editor.state.selection.from, editor.state.selection.to]).toEqual([7, 10])
    editor.chain().setTextSelection({ from: 7, to: 8 }).toggleBold().setTextSelection(9).run()
    await nextTick()
    await write(field('textColor', 'core', 'span'), '#445566')
    expect(texts()).toEqual([['Hello ', undefined], ['b', '#445566'], ['ig', '#445566'], [' world', undefined]])
    expect(editor.state.selection.from).toBe(9)
    await field('textColor', 'core', 'span').get('button').trigger('click')
    expect(texts().every(([, color]) => color === undefined)).toBe(true)
    expect(section('span').exists()).toBe(false)
    expect(editor.isActive('semanticSpan')).toBe(false)
  })

  it('shows the same block after a change of the selected text', async () => {
    await open({ type: 'blockquote', content: [p('In a quote')] })
    await select(3, 5)
    await w.get('[data-testid="luz-inspector-choose"]').trigger('click')
    const control = input(field('textColor', 'core', 'span')).element
    await write(field('textColor', 'core', 'span'), '#112233')
    expect(w.get('[data-testid="luz-inspector-choose"]').attributes('aria-pressed')).toBe('true')
    // The same field, so the author keeps the keyboard focus.
    expect(input(field('textColor', 'core', 'span')).element).toBe(control)
  })

  it('edits only the span around the cursor, not another one with the same color', async () => {
    const red = [{ type: 'semanticSpan', attrs: { textColor: '#FF0000' } }]
    await open({ type: 'paragraph', content: [{ type: 'text', text: 'aa', marks: red }, { type: 'text', text: ' - ' }, { type: 'text', text: 'bb', marks: red }] })
    await select(7)
    await write(field('textColor', 'core', 'span'), '#0000FF')
    const colors = editor.getJSON().content![0]!.content!.map((n) => n.marks?.[0]?.attrs?.textColor)
    expect(colors).toEqual(['#FF0000', undefined, '#0000FF'])
  })

  it('marks a footnote in the selected text, but not the text of the note', async () => {
    await open({ type: 'paragraph', content: [{ type: 'text', text: 'ab' }, { type: 'footnote', attrs: { id: 'f1' }, content: [{ type: 'text', text: 'note' }] }] })
    await select(2, 9)
    await write(field('textColor', 'core', 'span'), '#112233')
    const [, b, note] = editor.getJSON().content![0]!.content!
    expect([b!.text, b!.marks?.length, note!.marks?.length]).toEqual(['b', 1, 1])
    expect(note!.content![0]!.marks ?? []).toEqual([])
    // The note selected as a whole is not selected text.
    editor.commands.setNodeSelection(3)
    await nextTick()
    expect(section('span').exists()).toBe(false)
    // Text selected inside the note is its own.
    await select(4, 6)
    await write(field('textColor', 'core', 'span'), '#445566')
    expect(editor.getJSON().content![0]!.content![2]!.content!.map((n) => n.marks?.length ?? 0)).toEqual([1, 0])
  })

  it('drops a refused value when the cursor moves, and keeps the bold the author just turned on', async () => {
    await open(p('One'), p('Two'))
    await write(field('anchorId'), 'a b')
    expect(problem(field('anchorId')).exists()).toBe(true)
    await select(7)
    expect(problem(field('anchorId')).exists()).toBe(false)
    expect(shown(field('anchorId'))).toBe('')
    editor.commands.toggleBold()
    await field('role').get('select').setValue('verse')
    expect(editor.state.storedMarks?.map((m) => m.type.name)).toEqual(['bold'])
    expect([attrs(0).role, attrs(1).role]).toEqual(['none', 'verse'])
  })

  it('stores what is being typed in the block it was typed for, when the cursor moves', async () => {
    await open(p('One'), p('Two'))
    await type(field('anchorId'), 'first')
    expect(attrs(0).anchorId).toBeNull()
    await select(7)
    expect([attrs(0).anchorId, attrs(1).anchorId]).toEqual(['first', null])
    expect(shown(field('anchorId'))).toBe('')
    expect(editor.state.selection.from).toBe(7)
  })

  it('keeps what is being typed when the text changes, also from elsewhere', async () => {
    await open(p('One'), p('Two'))
    await select(3)
    const control = input(field('tocTitle')).element
    await type(field('tocTitle'), 'half a ti')
    editor.commands.toggleBold()
    editor.view.dispatch(editor.state.tr.insertText('x', 8))
    editor.commands.setContent({ type: 'doc', content: [p('Newer'), p('Two')] }, false)
    editor.commands.setTextSelection(3)
    await nextTick()
    expect(input(field('tocTitle')).element).toBe(control)
    expect(shown(field('tocTitle'))).toBe('half a ti')
    await useDocumentsStore().flushAll()
    expect(attrs(0).tocTitle).toBe('half a ti')
  })

  it('starts again on the new block after Enter', async () => {
    await open(p('One'))
    await select(4)
    await write(field('anchorId'), 'a b')
    editor.commands.splitBlock()
    await nextTick()
    expect(problem(field('anchorId')).exists()).toBe(false)
    // Typing is no move: the refused value stays.
    await write(field('anchorId'), 'a b')
    editor.commands.insertContent('x')
    await nextTick()
    expect(problem(field('anchorId')).exists()).toBe(true)
  })

  it('stores what is being typed before another block of the same place is chosen', async () => {
    await open({ type: 'blockquote', content: [p('In a quote')] })
    await select(4)
    await type(field('anchorId'), 'inner')
    await w.get('[data-testid="luz-inspector-choose"]').trigger('click')
    expect(attrs(0).anchorId).toBeNull()
    expect(editor.state.doc.child(0).child(0).attrs.anchorId).toBe('inner')
  })

  it('says what to do when there is no block with properties', async () => {
    await open({ type: 'sceneBreak' }, p('One'))
    editor.view.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, 0)))
    await nextTick()
    expect(w.find('[data-testid="luz-inspector-empty"]').exists()).toBe(true)
  })

  it('loads the schema once, again after a failure, and on refresh', async () => {
    failure = { code: 'ERR_INTERNAL', message: 'broken' }
    await open(p('One'))
    expect(w.get('[data-testid="luz-inspector-error"]').text()).toContain('broken')
    failure = null
    await w.get('[data-testid="luz-inspector-error"] button').trigger('click')
    await flushPromises()
    expect(section('block').exists()).toBe(true)
    const schema = useInspectorSchema()
    await schema.load()
    expect(calls).toBe(2)
    await schema.refresh()
    expect(calls).toBe(3)
  })
})
