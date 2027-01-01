import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { Editor, getSchema, type JSONContent } from '@tiptap/core'
import { afterEach, describe, expect, it } from 'vitest'
import {
  BLOCK_ATTR_DEFAULTS,
  CLOSED_SCHEMA_MARKS,
  CLOSED_SCHEMA_NODES,
  fromEditorContent,
  schemaExtensions,
  toEditorContent,
} from '../schema'
import { missingFrom, spec02Doc } from './spec02Fixture'

/*
 * The shared Go fixture (spec02Fixture.ts) is the reference document; this inline fixture adds
 * what spec02 does not hold (ordered lists, explicit defaults, more pluginData shapes). It mirrors
 * internal/compiler/ast/testdata/spec02_example.ast.json,
 * with every attr written out (getJSON always emits every declared attr) and only the marks this
 * card's schema registers (semanticSpan, crossRef and externalLink arrive with LW-091).
 */
const PLUGIN_DATA = {
  'com.example.unknown': { decimal: 0.1, list: [{ k: 'v' }], nested: { deep: [1, 'x', null, true] } },
  'org.example.other': { n: 1 },
}

const blockAttrs = (over: Record<string, unknown> = {}): Record<string, unknown> => ({
  role: 'none',
  includeInToc: false,
  tocLevel: 1,
  tocTitle: null,
  anchorId: null,
  textColor: null,
  textAlign: 'inherit',
  pluginData: {},
  ...over,
})

const para = (text: string, over: Record<string, unknown> = {}): JSONContent => ({
  type: 'paragraph',
  attrs: blockAttrs(over),
  content: [{ type: 'text', text }],
})

const FIXTURE: JSONContent = {
  type: 'doc',
  content: [
    {
      type: 'heading',
      attrs: blockAttrs({
        level: 1,
        role: 'chapter',
        includeInToc: true,
        tocTitle: 'The Beginning',
        anchorId: 'cap-01',
        textAlign: 'center',
      }),
      content: [{ type: 'text', text: 'Chapter I — The Beginning' }],
    },
    {
      type: 'semanticContainer',
      attrs: blockAttrs({ role: 'epigraph', textAlign: 'right', pluginData: PLUGIN_DATA }),
      content: [
        para('All beginnings are hard.', { role: 'verse' }),
        {
          type: 'blockquote',
          attrs: blockAttrs({ role: 'none', textColor: '#336699', anchorId: 'quote-1' }),
          content: [para('— A quoted source')],
        },
      ],
    },
    {
      type: 'paragraph',
      attrs: blockAttrs({
        role: 'section',
        includeInToc: true,
        tocLevel: 2,
        textColor: '#AA3300',
        textAlign: 'justify',
        pluginData: { 'com.example.unknown': { flag: true, list: [1, 2.5, 'x', null] } },
      }),
      content: [
        { type: 'annotationAnchor', attrs: { id: '01JXXXXXXXXXXXXXXXXXXXM01' } },
        { type: 'text', text: 'Once upon a time' },
        {
          type: 'footnote',
          attrs: { id: '01JXXXXXXXXXXXXXXXXXXXFN01', pluginData: { 'org.example.notes': { source: 'p. 12' } } },
          content: [
            { type: 'text', text: 'A footnote with ' },
            { type: 'text', marks: [{ type: 'italic' }], text: 'italic' },
            { type: 'hardBreak' },
            { type: 'annotationAnchor', attrs: { id: 'fn-anchor', pluginData: { 'org.example.x': { k: 1 } } } },
            { type: 'text', text: 'and a second line.' },
          ],
        },
        { type: 'hardBreak' },
        { type: 'text', marks: [{ type: 'bold' }, { type: 'italic' }], text: 'bold italic' },
        { type: 'text', marks: [{ type: 'code' }], text: ' code' },
        { type: 'text', marks: [{ type: 'strike' }], text: ' struck' },
      ],
    },
    { type: 'sceneBreak', attrs: { ornament: 'asterism', pluginData: {} } },
    { type: 'sceneBreak', attrs: { ornament: 'line', pluginData: { 'org.example.x': { glyph: '❧' } } } },
    {
      type: 'bookImage',
      attrs: { assetPath: 'assets/fig.png', caption: 'Figure', widthPercent: 80, anchorId: 'fig-1', pluginData: { 'org.example.img': { dpi: 300 } } },
    },
    {
      type: 'bookImage',
      attrs: { assetPath: 'assets/map.jpg', caption: null, widthPercent: null, anchorId: null, pluginData: {} },
    },
    {
      type: 'bulletList',
      attrs: { pluginData: {} },
      content: [{ type: 'listItem', attrs: { pluginData: {} }, content: [para('item')] }],
    },
    {
      type: 'orderedList',
      attrs: { start: 3, type: null, pluginData: { 'org.example.list': { style: 'roman' } } },
      content: [
        {
          type: 'listItem',
          attrs: { pluginData: { 'org.example.list': { marker: 'iii' } } },
          content: [
            para('third'),
            {
              type: 'bulletList',
              attrs: { pluginData: {} },
              content: [{ type: 'listItem', attrs: { pluginData: {} }, content: [para('nested')] }],
            },
          ],
        },
      ],
    },
    {
      type: 'table',
      attrs: { pluginData: { 'org.example.table': { caption: 'T1' } } },
      content: [
        {
          type: 'tableRow',
          attrs: { pluginData: {} },
          content: [
            { type: 'tableHeader', attrs: { pluginData: {} }, content: [para('H')] },
            { type: 'tableCell', attrs: { pluginData: { 'org.example.table': { span: 2 } } }, content: [para('C')] },
          ],
        },
      ],
    },
  ],
}

const editors: Editor[] = []

function makeEditor(content?: JSONContent | string): Editor {
  const editor = new Editor({ extensions: schemaExtensions, ...(content === undefined ? {} : { content }) })
  editors.push(editor)
  return editor
}

afterEach(() => {
  while (editors.length > 0) editors.pop()?.destroy()
})

describe('closed TipTap schema', () => {
  it('registers exactly the CLOSED_SCHEMA node types', () => {
    const schema = getSchema(schemaExtensions)
    expect(Object.keys(schema.nodes).sort()).toEqual([...CLOSED_SCHEMA_NODES].sort())
    expect(schema.nodes.codeBlock).toBeUndefined()
    expect(schema.nodes.horizontalRule).toBeUndefined()
  })

  it('registers only marks of the closed schema', () => {
    const marks = Object.keys(getSchema(schemaExtensions).marks)
    expect(marks.length).toBeGreaterThan(0)
    for (const m of marks) expect(CLOSED_SCHEMA_MARKS).toContain(m)
  })

  it('round-trips the fixture: setContent then getJSON deep-equals it, unknown pluginData included', () => {
    const input = structuredClone(FIXTURE)
    const editor = makeEditor()
    editor.commands.setContent(input)
    expect(fromEditorContent(editor.getJSON())).toEqual(FIXTURE)
    // The editor never mutates what it was given.
    expect(input).toEqual(FIXTURE)
  })

  it('keeps the pluginData objects themselves untouched', () => {
    const editor = makeEditor(structuredClone(FIXTURE))
    const container = editor.getJSON().content?.[1]
    expect(container?.attrs?.pluginData).toEqual(PLUGIN_DATA)
    expect(Object.keys(container?.attrs?.pluginData as object)).toEqual(Object.keys(PLUGIN_DATA))
  })

  it('round-trips the shared spec02 example (Go AST fixture) through JSON and HTML', () => {
    const doc = spec02Doc()
    expect(JSON.stringify(doc)).toContain('futureCoreKey')
    const editor = makeEditor(toEditorContent(doc))
    const json = editor.getJSON()
    expect(missingFrom(fromEditorContent(json), doc)).toEqual([])
    expect(JSON.stringify(fromEditorContent(json))).not.toContain('luzUnknownAttrs')
    expect(makeEditor(editor.getHTML()).getJSON()).toEqual(json)
  })

  it('does not copy unknown attrs to the new block on Enter at the end', () => {
    const editor = makeEditor(toEditorContent({ type: 'doc', content: [para('Title', { futureId: 'x' })] }))
    editor.chain().setTextSelection(6).splitBlock().run()
    const [first, second] = fromEditorContent(editor.getJSON()).content!
    expect(first!.attrs).toHaveProperty('futureId', 'x')
    expect(second!.attrs).not.toHaveProperty('futureId')
  })

  it('keeps unknown attrs on every node and mark type, and lets none override a known one', () => {
    const known = { type: 'paragraph', attrs: { role: 'none' } }
    expect(toEditorContent(known)).toBe(known)
    const input = structuredClone(FIXTURE)
    const mark = (n: JSONContent): JSONContent => ({
      ...n,
      ...(n.type === 'text' ? {} : { attrs: { ...n.attrs, future: n.type } }),
      ...(n.marks ? { marks: n.marks.map((m) => ({ ...m, attrs: { future: m.type } })) } : {}),
      ...(n.content ? { content: n.content.map(mark) } : {}),
    })
    const doc = { ...input, content: input.content!.map(mark) }
    const copy = structuredClone(doc)
    expect(fromEditorContent(makeEditor(toEditorContent(doc)).getJSON())).toEqual(copy)
    expect(doc).toEqual(copy)

    const html = `<p data-role="verse" data-unknown-attrs='{"role":"chapter","future":1}'>x</p><p data-unknown-attrs="[1]">y</p>`
    const pasted = fromEditorContent(makeEditor(html).getJSON()).content!
    expect(pasted[0]!.attrs).toMatchObject({ role: 'verse', future: 1 })
    expect(pasted[1]!.attrs).toEqual(blockAttrs())
  })

  it('fills contract defaults for attrs a document omits', () => {
    const editor = makeEditor({
      type: 'doc',
      content: [
        { type: 'paragraph', content: [{ type: 'text', text: 'bare' }] },
        { type: 'sceneBreak' },
        { type: 'bookImage', attrs: { assetPath: 'assets/a.png' } },
        { type: 'bulletList', content: [{ type: 'listItem', content: [{ type: 'paragraph' }] }] },
        {
          type: 'paragraph',
          content: [
            { type: 'annotationAnchor', attrs: { id: 'a1' } },
            { type: 'footnote', attrs: { id: '01JXXXXXXXXXXXXXXXXXXXFN02' } },
          ],
        },
      ],
    })
    const json = editor.getJSON()
    const [p, scene, image, list, inline] = json.content ?? []
    expect(json.attrs).toBeUndefined()
    expect(p?.attrs).toEqual({ ...BLOCK_ATTR_DEFAULTS, pluginData: {} })
    expect(scene?.attrs).toEqual({ ornament: 'asterism', pluginData: {} })
    expect(image?.attrs).toEqual({
      assetPath: 'assets/a.png',
      caption: null,
      widthPercent: null,
      anchorId: null,
      pluginData: {},
    })
    expect(list?.attrs).toEqual({ pluginData: {} })
    expect(list?.content?.[0]?.attrs).toEqual({ pluginData: {} })
    const [anchor, footnote] = inline?.content ?? []
    // annotationAnchor keeps pluginData only when it has one.
    expect(anchor?.attrs).toEqual({ id: 'a1' })
    expect(JSON.stringify(anchor)).not.toContain('pluginData')
    expect(footnote?.attrs).toEqual({ id: '01JXXXXXXXXXXXXXXXXXXXFN02', pluginData: {} })
  })

  it('freezes the shared pluginData default so it cannot leak between nodes', () => {
    const editor = makeEditor({ type: 'doc', content: [{ type: 'paragraph' }, { type: 'paragraph' }] })
    const [a, b] = editor.getJSON().content ?? []
    expect(Object.isFrozen(a?.attrs?.pluginData)).toBe(true)
    expect(a?.attrs?.pluginData).toBe(b?.attrs?.pluginData)
  })

  it('survives an HTML round trip (clipboard path) with every attr', () => {
    const html = makeEditor(structuredClone(FIXTURE)).getHTML()
    expect(fromEditorContent(makeEditor(html).getJSON())).toEqual(FIXTURE)
  })

  it('does not copy anchorId, role, TOC attrs or pluginData to the new block on Enter', () => {
    const editor = makeEditor({
      type: 'doc',
      content: [
        para('Title', {
          role: 'chapter',
          includeInToc: true,
          tocLevel: 2,
          tocTitle: 'T',
          anchorId: 'cap-01',
          textColor: '#112233',
          textAlign: 'center',
          pluginData: { 'org.example.x': { id: 'A' } },
        }),
      ],
    })
    editor.commands.setTextSelection(6)
    editor.commands.splitBlock()
    const [first, second] = editor.getJSON().content ?? []
    expect(first?.attrs?.anchorId).toBe('cap-01')
    expect(second?.attrs).toEqual({
      ...BLOCK_ATTR_DEFAULTS,
      textColor: '#112233',
      textAlign: 'center',
      pluginData: {},
    })
  })

  it('rejects nodes outside the closed schema', () => {
    const errors: Error[] = []
    const editor = new Editor({
      extensions: schemaExtensions,
      enableContentCheck: true,
      onContentError: ({ error }) => errors.push(error),
      content: { type: 'doc', content: [{ type: 'codeBlock', content: [{ type: 'text', text: 'x' }] }] },
    })
    editors.push(editor)
    expect(errors).toHaveLength(1)
  })

  it('never lets a footnote hold another footnote', () => {
    const footnote = getSchema(schemaExtensions).nodes.footnote
    expect(footnote?.contentMatch.matchType(footnote)).toBeNull()
  })
})

// LW-194 item 5: images are inserted with a path (the Go validator rejects an empty one).
describe('bookImage needs an asset path', () => {
  it('insertBookImage refuses an empty or blank path and inserts a real one', () => {
    const editor = makeEditor('<p>x</p>')
    expect(editor.commands.insertBookImage({ assetPath: '' })).toBe(false)
    expect(editor.commands.insertBookImage({ assetPath: '   ' })).toBe(false)
    expect((editor.getJSON().content ?? []).some((n) => n.type === 'bookImage')).toBe(false)

    expect(editor.commands.insertBookImage({ assetPath: ' assets/a.png ', caption: 'A' })).toBe(true)
    const images = (editor.getJSON().content ?? []).filter((n) => n.type === 'bookImage')
    expect(images.map((n) => [n.attrs?.assetPath, n.attrs?.caption])).toEqual([['assets/a.png', 'A']])
  })

  it('skips pasted figures without a data-asset-path and keeps those with one', () => {
    const editor = makeEditor(
      '<figure data-type="book-image"></figure>' +
        '<figure data-type="book-image" data-asset-path=""></figure>' +
        '<figure data-type="book-image" data-asset-path="assets/b.png"></figure>',
    )
    const images = (editor.getJSON().content ?? []).filter((n) => n.type === 'bookImage')
    expect(images.map((n) => n.attrs?.assetPath)).toEqual(['assets/b.png'])
  })

  // Go tests its validator with the same file.
  const paths = JSON.parse(
    readFileSync(resolve(import.meta.dirname, '../../../../internal/compiler/ast/testdata/asset_path_rule.json'), 'utf8'),
  ) as { path: string, valid: boolean }[]

  const cases = [...paths, { path: 'assets/\ud800.png', valid: false }, { path: '  ', valid: false }]
  it.each(cases.map((c) => [JSON.stringify(c.path), c.path, c.valid] as const))(
    'inserts and pastes %s only if Go accepts it',
    (_, path, valid) => {
      const images = (editor: ReturnType<typeof makeEditor>) =>
        (editor.getJSON().content ?? []).filter((n) => n.type === 'bookImage').map((n) => n.attrs?.assetPath)
      const inserted = makeEditor('<p>x</p>')
      expect(inserted.commands.insertBookImage({ assetPath: ` ${path} ` })).toBe(valid)
      expect(images(inserted)).toEqual(valid ? [path] : [])
      if (path.includes('\0')) return // HTML has no such character
      const figure = document.createElement('figure')
      figure.dataset.type = 'book-image'
      figure.dataset.assetPath = ` ${path} `
      expect(images(makeEditor(figure.outerHTML))).toEqual(valid ? [path] : [])
    },
  )
})
