import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { Editor, JSONContent } from '@tiptap/core'
import { NodeSelection } from '@tiptap/pm/state'
import { setTransport, type ast } from '../../../bridge'
import NodeEditorTab from '../../editor/NodeEditorTab.vue'
import { useAnchorsStore } from '../../../stores/anchors'
import { useDocumentsStore } from '../../../stores/documents'

const text = (value: string, ...marks: NonNullable<JSONContent['marks']>): JSONContent => (marks.length ? { type: 'text', text: value, marks } : { type: 'text', text: value })
const at = (id: string): JSONContent => ({ type: 'annotationAnchor', attrs: { id, pluginData: {} } })
const p = (...content: JSONContent[]): JSONContent => ({ type: 'paragraph', content })
const note = (id: string, more: Partial<ast.Annotation> = {}): ast.Annotation =>
  ({ id, layer: 'work-notes', anchorId: `at-${id}`, authorType: 'user', authorId: 'local-user', kind: 'comment', body: `body ${id}`, resolved: false, pluginData: {}, ...more }) as ast.Annotation

let file: { content: JSONContent[]; annotations: ast.Annotation[]; revision: number }
let saves = 0
let listeners: Map<string, ((p: unknown) => void)[]>
let tabs = 0
let w: VueWrapper
let editor: Editor

beforeEach(() => {
  Object.assign(Range.prototype, { getClientRects: () => [], getBoundingClientRect: () => new DOMRect() })
  saves = 0
  listeners = new Map()
  setActivePinia(createPinia())
  setTransport({
    call: async <T>(method: string, args: unknown[]) => {
      if (method.endsWith('LoadNodeDocument')) {
        const { content, annotations, revision } = file
        return { document: structuredClone({ schemaVersion: '1.0.0', nodeId: 'n1', doc: { type: 'doc', content }, annotations, pluginData: {} }), revision } as T
      }
      if (method.endsWith('SaveNodeDocument')) {
        const saved = JSON.parse(JSON.stringify(args[0])) as { doc: { content: JSONContent[] }; annotations: ast.Annotation[] }
        const json = JSON.stringify(saved.doc)
        // As Go does (ast.Validate).
        if (saved.annotations.some((a) => !json.includes(`"id":"${a.anchorId}"`))) throw { code: 'ERR_VALIDATION_FAILED', message: 'no annotationAnchor' }
        saves += 1
        file = { content: saved.doc.content, annotations: saved.annotations, revision: file.revision + 1 }
        return file.revision as T
      }
      return [] as T
    },
    on: (topic, cb) => {
      listeners.set(topic, [...(listeners.get(topic) ?? []), cb])
      return () => undefined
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

async function open(content: JSONContent[], annotations: ast.Annotation[] = []): Promise<void> {
  file = { content, annotations, revision: 1 }
  const tab = { id: `c${(tabs += 1)}`, kind: 'node-editor' as const, targetId: 'n1', title: 'One', pinned: false }
  w = mount(NodeEditorTab, { props: { tab, groupId: 'g' }, attachTo: document.body })
  await flushPromises()
  editor = (w.get('.luz-node-editor__content').element as HTMLElement & { editor: Editor }).editor
}
const get = (id: string, within = '') => w.get(`${within}[data-testid="${id}"]`)
const click = async (id: string, within = '') => {
  await get(id, within).trigger('click')
  await flushPromises()
}
const item = (id: string) => `[data-annotation-id="${id}"] `
const bodies = () => w.findAll('[data-testid="luz-annotation"] .luz-annotations__body').map((b) => b.text())
const marks = () => w.findAll('.luz-comment-mark').length
const field = () => get('luz-comment-text')
const save = async () => {
  await useDocumentsStore().flush('n1')
  await flushPromises()
}
async function comment(body: string, pos: number): Promise<void> {
  editor.commands.setTextSelection(pos)
  await click('luz-toolbar-comment')
  await field().setValue(body)
  await get('luz-comment-form').trigger('submit')
  await flushPromises()
}

describe('comments of the author', () => {
  it('writes one at the cursor, as the spec stores it', async () => {
    await open([p(text('one two'))])
    editor.commands.setTextSelection({ from: 5, to: 8 })
    await click('luz-toolbar-comment')
    expect(document.activeElement).toBe(field().element)
    expect(get('luz-comment-save').attributes('disabled')).toBeDefined()
    expect(w.find('[data-testid="luz-annotations-empty"]').exists()).toBe(false)
    await field().setValue('check\nthis')
    await field().trigger('keydown', { key: 'Enter', ctrlKey: true })
    await flushPromises()
    expect(bodies()).toEqual(['check\nthis'])
    expect(marks()).toBe(1)
    expect(w.find('[data-testid="luz-comment-form"]').exists()).toBe(false)
    expect(document.activeElement).toBe(editor.view.dom)
    expect(editor.state.doc.textBetween(editor.state.selection.from, editor.state.selection.to)).toBe('two')
    await save()
    const [a] = file.annotations
    expect(a).toEqual({ ...note('x'), id: a!.id, anchorId: a!.anchorId, body: 'check\nthis' })
    expect(a!.id).toMatch(/^[0-9A-Z]{26}$/)
    expect(file.content[0]!.content!.map((n) => n.type)).toEqual(['text', 'annotationAnchor', 'text'])
    expect(file.content[0]!.content![0]!.text).toBe('one ')
  })

  it('stores no empty comment', async () => {
    await open([p(text('one'))])
    await click('luz-toolbar-comment')
    await field().setValue('  ')
    await get('luz-comment-form').trigger('submit')
    await click('luz-toggle-annotations')
    await click('luz-toolbar-comment')
    await field().setValue('no')
    await field().trigger('keydown', { key: 'Escape' })
    expect(w.find('[data-testid="luz-comment-form"]').exists()).toBe(true) // it has text
    await click('luz-comment-cancel')
    await click('luz-toolbar-comment')
    await field().trigger('keydown', { key: 'Escape' })
    expect(w.find('[data-testid="luz-comment-form"]').exists()).toBe(false)
    expect(useDocumentsStore().get('n1')!.dirty).toBe(false)
  })

  it('goes where the cursor was, also when the text before it changes', async () => {
    await open([p(text('one two')), p(text('three'))])
    editor.commands.setTextSelection(5)
    await click('luz-toolbar-comment')
    editor.commands.insertContentAt(1, 'zero ')
    editor.commands.setTextSelection(editor.state.doc.content.size - 1)
    await field().setValue('c')
    await get('luz-comment-form').trigger('submit')
    await save()
    expect(file.content[0]!.content![0]!.text).toBe('zero one ')
  })

  it('goes to the cursor when its place was deleted', async () => {
    await open([p(text('one two')), p(text('three'))])
    editor.commands.setTextSelection(5)
    await click('luz-toolbar-comment')
    editor.commands.deleteRange({ from: 0, to: 9 })
    editor.commands.setTextSelection(3)
    await field().setValue('c')
    await get('luz-comment-form').trigger('submit')
    await save()
    expect(file.content.map((b) => b.content!.map((n) => n.text ?? '|').join(''))).toEqual(['th|ree'])
  })

  it.each([['after', 1], ['before', 0]])('goes to the nearest text, %s the cursor, when that is not in text', async (_, first) => {
    const other = p(text('other'))
    await open([p(text('one')), ...(first ? [] : [other]), { type: 'sceneBreak' }, ...(first ? [other] : [])])
    editor.commands.setTextSelection(2)
    await click('luz-toolbar-comment')
    editor.commands.deleteRange({ from: 0, to: 5 })
    editor.view.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, first ? 0 : 7)))
    await field().setValue('c')
    await get('luz-comment-form').trigger('submit')
    await save()
    expect(file.annotations.map((a) => a.body)).toEqual(['c'])
    expect(w.find('[data-testid="luz-comment-form"]').exists()).toBe(false)
  })

  it('says so when the chapter has no text left', async () => {
    await open([p(text('one')), { type: 'sceneBreak' }])
    await click('luz-toolbar-comment')
    editor.commands.deleteRange({ from: 0, to: 5 })
    await field().setValue('c')
    await get('luz-comment-form').trigger('submit')
    expect(w.get('[data-testid="luz-annotations"] [role="alert"]').text()).toContain('no text')
    expect((field().element as HTMLTextAreaElement).value).toBe('c')
  })

  it('cannot be about what is not text', async () => {
    await open([p(text('one')), { type: 'sceneBreak' }])
    editor.view.dispatch(editor.state.tr.setSelection(NodeSelection.create(editor.state.doc, 5)))
    await flushPromises()
    expect(get('luz-toolbar-comment').attributes('disabled')).toBeDefined()
  })

  it('keeps one span or link around it', async () => {
    const span = { type: 'semanticSpan', attrs: { role: 'none', anchorId: 'a1' } }
    await open([p(text('one two', span), text(' three'))])
    await comment('in', 4)
    await comment('edge', editor.state.doc.textContent.indexOf(' three') + 2)
    await save()
    const nodes = file.content[0]!.content!
    expect(nodes.map((n) => n.type)).toEqual(['text', 'annotationAnchor', 'text', 'annotationAnchor', 'text'])
    expect(nodes.map((n) => n.marks?.length ?? 0)).toEqual([1, 1, 1, 0, 0])
  })

  it('Undo and Redo of a new comment, apart from the typing before it', async () => {
    await open([p(text('one'))])
    editor.commands.setTextSelection(4)
    editor.commands.insertContent('!')
    await comment('c', 5)
    editor.commands.undo()
    await flushPromises()
    expect([bodies(), marks(), editor.getText()]).toEqual([[], 0, 'one!'])
    await save()
    expect(file.annotations).toEqual([])
    editor.commands.redo()
    await flushPromises()
    expect([bodies(), marks()]).toEqual([['c'], 1])
    await save()
    expect(file.annotations.map((a) => a.body)).toEqual(['c'])
  })

  it('changes the text of one, and resolves and reopens it', async () => {
    await open([p(at('at-a'), text('one'), at('at-b'))], [note('a'), note('b')])
    await click('luz-toggle-annotations')
    await click('luz-comment-edit', item('a'))
    expect((field().element as HTMLTextAreaElement).value).toBe('body a')
    await field().setValue('new a')
    // Starting on another one stores it.
    await click('luz-comment-edit', item('b'))
    expect(w.findAll('[data-testid="luz-comment-form"]')).toHaveLength(1)
    await click('luz-comment-cancel')
    expect(bodies()).toEqual(['new a', 'body b'])

    await click('luz-comment-resolve', item('a'))
    expect(get('luz-comment-resolve', item('a')).text()).toBe('Reopen')
    expect(marks()).toBe(1)
    await save()
    expect(file.annotations).toEqual([note('a', { body: 'new a', resolved: true }), note('b')])
    await click('luz-comment-resolve', item('a'))
    expect(marks()).toBe(2)
  })

  it('deletes one, once per double click, and Undo brings it back', async () => {
    await open([p(at('at-a'), text('one'), at('at-b'))], [note('a'), note('b')])
    await click('luz-toggle-annotations')
    for (const detail of [1, 2]) {
      get('luz-comment-delete').element.dispatchEvent(new MouseEvent('click', { bubbles: true, detail }))
      await flushPromises()
    }
    expect(bodies()).toEqual(['body b'])
    await save()
    expect(file.annotations).toEqual([note('b')])
    expect(JSON.stringify(file.content)).not.toContain('at-a')
    editor.commands.undo()
    await save()
    expect(file.annotations).toEqual([note('a'), note('b')])

    editor.commands.insertContentAt(2, '!')
    await click('luz-comment-delete', item('a'))
    editor.commands.undo()
    expect(editor.getText()).toBe('!one')
  })

  it('the mark stays at its anchor while the author types', async () => {
    await open([p(text('one'), at('at-a'), text('two'))], [note('a')])
    editor.commands.insertContentAt(1, 'typed ')
    expect(w.get('.luz-comment-mark').attributes('data-type')).toBe('annotation-anchor')
    expect(marks()).toBe(1)
  })

  it('deletes one of two at the same anchor', async () => {
    await open([p(at('at-a'), text('one'))], [note('a'), note('b', { anchorId: 'at-a' })])
    await click('luz-toggle-annotations')
    await click('luz-comment-delete', item('a'))
    await save()
    expect(file.annotations).toEqual([note('b', { anchorId: 'at-a' })])
    expect(marks()).toBe(1)
  })

  it('saves the chapter when the text of a comment is deleted (Go refuses an annotation without its anchor)', async () => {
    await open([p(at('at-a'), text('one')), p(text('two'))], [note('a')])
    editor.commands.deleteRange({ from: 0, to: 6 })
    await save()
    expect(saves).toBe(1)
    expect(useDocumentsStore().get('n1')).toMatchObject({ dirty: false, error: null })
    expect(file.annotations).toEqual([])
    editor.commands.undo()
    await save()
    expect(file.annotations).toEqual([note('a')])
  })

  it.each(['panel', 'inspector', 'tab', 'project'])('keeps what is being written when the %s goes away', async (what) => {
    await open([p(at('at-a'), text('one'))], [note('a')])
    await click('luz-toolbar-comment')
    await field().setValue('half')
    await click('luz-comment-edit', item('a'))
    await get('luz-comment-text', item('a')).setValue('changed')
    if (what === 'panel') await click('luz-toggle-annotations')
    if (what === 'inspector') await click('luz-toggle-inspector')
    if (what === 'tab') w.unmount()
    if (what === 'project') await useDocumentsStore().flushAll()
    await save()
    expect(file.annotations.map((a) => a.body).sort()).toEqual(['changed', 'half'])
  })

  it.each([
    ['its text is deleted', async () => {
      editor.commands.deleteRange({ from: 0, to: 5 })
      await flushPromises()
      expect(bodies()).toEqual(['body b'])
      editor.commands.undo()
    }],
    ['another layer is shown', () => get('luz-annotations-layer').setValue('other')],
  ])('keeps a changed comment when %s', async (_, leave) => {
    await open([p(at('at-a'), text('one')), p(at('at-b'), text('two'))], [note('a'), note('b', { layer: 'other' })])
    await click('luz-toggle-annotations')
    await click('luz-comment-edit', item('a'))
    await field().setValue('changed')
    await leave()
    await save()
    expect(file.annotations.map((a) => a.body)).toEqual(['changed', 'body b'])
  })

  it('a save of everything stores what is being written, and leaves the form open', async () => {
    await open([p(at('at-a'), text('one'))], [note('a')])
    const all = async () => {
      await useDocumentsStore().flushAll()
      await flushPromises()
      return file.annotations.map((a) => a.body)
    }
    await click('luz-toolbar-comment')
    await field().setValue('half')
    const form = field().element
    expect(await all()).toEqual(['body a', 'half'])
    expect(document.activeElement).toBe(form)
    expect(bodies()).toEqual(['body a'])
    await field().setValue('half more')
    expect(await all()).toEqual(['body a', 'half more'])
    const saved = saves
    await all()
    expect(saves).toBe(saved)
    await get('luz-comment-form').trigger('submit')
    await flushPromises()
    expect(bodies().sort()).toEqual(['body a', 'half more'])

    await click('luz-comment-edit', item('a'))
    await field().setValue('changed')
    expect(await all()).toContain('changed')
    expect((field().element as HTMLTextAreaElement).value).toBe('changed')
    await click('luz-comment-cancel')
    expect(await all()).toContain('body a')
  })

  it('Cancel takes back a new comment that was stored meanwhile', async () => {
    await open([p(text('one'))])
    await click('luz-toolbar-comment')
    await field().setValue('half')
    await useDocumentsStore().flushAll()
    await click('luz-comment-cancel')
    await save()
    expect(file.annotations).toEqual([])
    expect(JSON.stringify(file.content)).not.toContain('annotationAnchor')
  })

  it('a new comment whose place is deleted after it was stored is stored again at the cursor', async () => {
    await open([p(text('one')), p(text('two'))])
    await click('luz-toolbar-comment')
    await field().setValue('half')
    await useDocumentsStore().flushAll()
    editor.commands.deleteRange({ from: 0, to: 6 })
    await field().setValue('whole')
    await get('luz-comment-form').trigger('submit')
    await save()
    expect(file.annotations.map((a) => a.body)).toEqual(['whole'])
  })

  it('a comment begun while another is written stores that one', async () => {
    await open([p(text('one'))])
    await click('luz-toolbar-comment')
    editor.view.focus()
    await click('luz-toolbar-comment')
    expect(document.activeElement).toBe(field().element)
    await field().setValue('first')
    await click('luz-toolbar-comment')
    expect((field().element as HTMLTextAreaElement).value).toBe('')
    expect(document.activeElement).toBe(field().element)
    expect(bodies()).toEqual(['first'])
  })

  it('a comment begun while another is written does not store that one twice', async () => {
    await open([p(text('one')), p(text('two'))])
    editor.commands.setTextSelection(2)
    await click('luz-toolbar-comment')
    await field().setValue('first')
    editor.commands.setTextSelection(7)
    await click('luz-toolbar-comment')
    await click('luz-toggle-annotations')
    await save()
    expect(file.annotations.map((a) => a.body)).toEqual(['first'])
    expect(JSON.stringify(file.content).match(/annotationAnchor/g)).toHaveLength(1)
  })

  it('a new comment that found no text is stored once there is some', async () => {
    await open([p(text('one')), { type: 'sceneBreak' }])
    await click('luz-toolbar-comment')
    editor.commands.deleteRange({ from: 0, to: 5 })
    await field().setValue('kept')
    await useDocumentsStore().flushAll()
    expect(file.annotations).toEqual([])
    editor.commands.undo()
    await useDocumentsStore().flushAll()
    expect(file.annotations.map((a) => a.body)).toEqual(['kept'])
  })

  describe('a comment changed in another pane while its form is open here', () => {
    const elsewhere = async (body: string) => {
      useDocumentsStore().annotate('n1', (now) => now.map((a) => ({ ...a, body }) as ast.Annotation), 'other')
      await flushPromises()
    }
    const value = () => (field().element as HTMLTextAreaElement).value
    const all = async () => {
      await useDocumentsStore().flushAll()
      await flushPromises()
      return file.annotations.map((a) => a.body)
    }
    beforeEach(async () => {
      await open([p(at('at-a'), text('one'))], [note('a')])
      await click('luz-toggle-annotations')
      await click('luz-comment-edit')
    })

    it('stays, when nothing was typed here', async () => {
      await elsewhere('theirs')
      expect(value()).toBe('theirs')
      expect(await all()).toEqual(['theirs'])
      await click('luz-comment-cancel')
      expect(await all()).toEqual(['theirs'])
    })

    it('stays, when what was typed here had been stored before', async () => {
      await field().setValue('mine')
      expect(await all()).toEqual(['mine'])
      await elsewhere('theirs')
      expect(await all()).toEqual(['theirs'])
      await click('luz-comment-cancel')
      expect(await all()).toEqual(['theirs'])
    })

    it('gives way to what is being typed here, and Cancel goes back to it', async () => {
      await field().setValue('mine')
      await elsewhere('theirs')
      expect(value()).toBe('mine')
      await click('luz-comment-cancel')
      expect(await all()).toEqual(['theirs'])
    })
  })

  it('a click on a mark shows its comment', async () => {
    await open([p(at('at-a'), text('one'), at('at-b'))], [note('a', { resolved: true, anchorId: 'at-b' }), note('b')])
    expect(marks()).toBe(1)
    await w.get('.luz-comment-mark').trigger('click')
    await flushPromises()
    expect(document.activeElement).toBe(w.get(item('b').trim()).element)
  })

  it('leaves the comments of others alone', async () => {
    await open([p(at('at-a'), text('one'))], [note('a', { authorType: 'plugin', authorId: 'org.x' })])
    await click('luz-toggle-annotations')
    expect(bodies()).toEqual(['body a'])
    expect(w.find('[data-testid="luz-comment-edit"]').exists()).toBe(false)
  })
})
