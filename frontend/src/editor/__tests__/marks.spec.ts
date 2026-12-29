import { Editor, getSchema, type JSONContent } from '@tiptap/core'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { missingFrom, spec02Doc } from './spec02Fixture'
import {
  CLOSED_SCHEMA_MARKS,
  createSchemaExtensions,
  fromEditorContent,
  isAllowedLinkUrl,
  isOpenableUrl,
  schemaExtensions,
  toEditorContent,
  type SchemaOptions,
} from '../schema'

const NODE_ID = '01J8ZQ6E2H5XKQ3M4N5P6R7S8T'

const blockAttrs = {
  role: 'none',
  includeInToc: false,
  tocLevel: 1,
  tocTitle: null,
  anchorId: null,
  textColor: null,
  textAlign: 'inherit',
  pluginData: {},
}

/** A doc with one paragraph made of the given inline nodes. */
const docOf = (...content: JSONContent[]): JSONContent => ({
  type: 'doc',
  content: [{ type: 'paragraph', attrs: blockAttrs, content }],
})

const text = (t: string, ...marks: JSONContent['marks'] & object): JSONContent => ({
  type: 'text',
  text: t,
  marks,
})

/* Every mark with every attr written out, as getJSON returns them. */
const ALL_MARKS = docOf(
  { type: 'text', text: 'plain ' },
  text('b', { type: 'bold' }),
  text('i', { type: 'italic' }),
  text('u', { type: 'underline' }),
  text('s', { type: 'strike' }),
  text('c', { type: 'code' }),
  text('sup', { type: 'superscript' }),
  text('sub', { type: 'subscript' }),
  text('span', {
    type: 'semanticSpan',
    attrs: {
      textColor: '#336699',
      role: 'org.example.person',
      anchorId: 'span-1',
      pluginData: { 'org.example.unknown': { nested: [1, { k: 'v' }] } },
    },
  }),
  text('link', { type: 'externalLink', attrs: { url: 'https://example.com/a?b=1', title: 'Example' } }),
  text('ref', {
    type: 'crossRef',
    attrs: { targetNodeId: NODE_ID, targetAnchorId: 'cap-01', displayMode: 'page-number' },
  }),
)

const editors: Editor[] = []

function makeEditor(content: JSONContent | string, options?: SchemaOptions): Editor {
  const editor = new Editor({ extensions: createSchemaExtensions(options), content })
  editors.push(editor)
  return editor
}

afterEach(() => {
  while (editors.length > 0) editors.pop()?.destroy()
})

/** Clicks the text at pos in the page, as a mouse does; ProseMirror itself calls no handler for it. */
function click(editor: Editor, pos: number, init: MouseEventInit = {}): { handled: boolean; event: MouseEvent } {
  const event = new MouseEvent('click', { bubbles: true, cancelable: true, ...init })
  editor.view.domAtPos(pos).node.parentElement!.dispatchEvent(event)
  return { handled: event.defaultPrevented, event }
}

/** A doc "see REF here" where REF carries mark; returns the position inside REF. */
function refDoc(mark: JSONContent['marks'] & object): { doc: JSONContent; inside: number } {
  // Paragraph content starts at position 1: "see " is 1..5, the marked text starts at 5.
  return { doc: docOf({ type: 'text', text: 'see ' }, text('REF', ...mark), { type: 'text', text: ' here' }), inside: 6 }
}

describe('closed schema marks', () => {
  it('registers exactly the 10 CLOSED_SCHEMA marks', () => {
    const marks = Object.keys(getSchema(schemaExtensions).marks)
    expect(marks.sort()).toEqual([...CLOSED_SCHEMA_MARKS].sort())
  })

  it('round-trips every mark with its exact attrs through JSON, unknown pluginData included', () => {
    const input = structuredClone(ALL_MARKS)
    expect(fromEditorContent(makeEditor(input).getJSON())).toEqual(ALL_MARKS)
    expect(input).toEqual(ALL_MARKS)
  })

  it('survives an HTML round trip (clipboard path) with every attr', () => {
    const html = makeEditor(structuredClone(ALL_MARKS)).getHTML()
    expect(fromEditorContent(makeEditor(html).getJSON())).toEqual(ALL_MARKS)
  })

  it('fills contract defaults for mark attrs a document omits', () => {
    const json = makeEditor(
      docOf(
        text('a', { type: 'semanticSpan' }),
        text('b', { type: 'externalLink', attrs: { url: 'https://e.com' } }),
        text('c', { type: 'crossRef', attrs: { targetNodeId: NODE_ID, targetAnchorId: 'x' } }),
      ),
    ).getJSON()
    const marks = json.content?.[0]?.content?.map((n) => n.marks?.[0]?.attrs)
    // An absent pluginData stays absent (undefined is dropped by deep equality).
    expect(marks?.[0]).toEqual({ textColor: null, role: null, anchorId: null })
    expect(marks?.[0]).not.toHaveProperty('pluginData', expect.anything())
    expect(marks?.[1]).toEqual({ url: 'https://e.com', title: null })
    expect(marks?.[2]).toEqual({ targetNodeId: NODE_ID, targetAnchorId: 'x', displayMode: 'selection' })
  })

  it('reads an unknown displayMode from HTML as "selection"', () => {
    const html = `<p><span data-type="cross-ref" data-target-node-id="${NODE_ID}" data-target-anchor-id="a" data-display-mode="bogus">x</span></p>`
    const mark = makeEditor(html).getJSON().content?.[0]?.content?.[0]?.marks?.[0]
    expect(mark?.attrs?.displayMode).toBe('selection')
  })

  it('shows a semanticSpan textColor in the editor', () => {
    const html = makeEditor(docOf(text('x', { type: 'semanticSpan', attrs: { textColor: '#AA0000' } }))).getHTML()
    expect(html).toContain('data-text-color="#AA0000"')
    expect(html).toMatch(/style="color: rgb\(170, 0, 0\);?"/)
  })

  it('never puts a textColor that is not #RRGGBB into a style attribute', () => {
    const evil = 'red; background: url(https://evil.example/x)'
    const editor = makeEditor(docOf(text('x', { type: 'semanticSpan', attrs: { textColor: evil } })))
    expect(editor.getHTML()).not.toContain('style=')
    // The value itself is kept for the Go validator to refuse.
    expect(editor.getJSON().content?.[0]?.content?.[0]?.marks?.[0]?.attrs?.textColor).toBe(evil)
  })

  it('keeps superscript and subscript exclusive', () => {
    const editor = makeEditor(docOf(text('x2', { type: 'superscript' })))
    editor.chain().setTextSelection({ from: 1, to: 3 }).toggleMark('subscript').run()
    const marks = editor.getJSON().content?.[0]?.content?.[0]?.marks?.map((m) => m.type)
    expect(marks).toEqual(['subscript'])
  })

  it('toggles underline with Mod-u', () => {
    const editor = makeEditor(docOf({ type: 'text', text: 'word' }))
    editor.commands.setTextSelection({ from: 1, to: 5 })
    editor.commands.keyboardShortcut('Mod-u')
    expect(fromEditorContent(editor.getJSON()).content?.[0]?.content?.[0]?.marks).toEqual([{ type: 'underline' }])
  })

  it('does not extend crossRef or externalLink when typing right after them', () => {
    for (const mark of [
      { type: 'crossRef', attrs: { targetNodeId: NODE_ID, targetAnchorId: 'a', displayMode: 'selection' } },
      { type: 'externalLink', attrs: { url: 'https://e.com', title: null } },
    ]) {
      const editor = makeEditor(docOf(text('REF', mark)))
      editor.chain().setTextSelection(4).insertContent('X').run()
      const nodes = editor.getJSON().content?.[0]?.content
      expect(nodes?.[1]).toEqual({ type: 'text', text: 'X' })
    }
  })
})

describe('shared spec02 example (LW-197)', () => {
  it('keeps every mark of the Go fixture, combined marks included', () => {
    const doc = spec02Doc()
    expect(missingFrom(fromEditorContent(makeEditor(toEditorContent(doc)).getJSON()), doc)).toEqual([])
  })
})

describe('code combines with other marks (LW-197)', () => {
  it('applies bold and code together from commands, in either order', () => {
    for (const order of [['toggleBold', 'toggleCode'], ['toggleCode', 'toggleBold']] as const) {
      const editor = makeEditor(docOf({ type: 'text', text: 'mixed' }))
      editor.commands.setTextSelection({ from: 1, to: 6 })
      for (const cmd of order) expect(editor.commands[cmd]()).toBe(true)
      const marks = (editor.getJSON().content?.[0]?.content?.[0]?.marks ?? []).map((m) => m.type).sort()
      expect(marks).toEqual(['bold', 'code'])
    }
  })
})

describe('crossRef Ctrl/Cmd+Click navigation', () => {
  const ref = { type: 'crossRef', attrs: { targetNodeId: NODE_ID, targetAnchorId: 'cap-01', displayMode: 'selection' } }

  it.each([
    ['Ctrl', { ctrlKey: true }],
    ['Cmd', { metaKey: true }],
  ])('calls onNavigate({nodeId, anchorId}) on %s+Click', (_name, mods) => {
    const onNavigate = vi.fn()
    const { doc, inside } = refDoc([ref])
    const editor = makeEditor(doc, { onNavigate })
    const { handled, event } = click(editor, inside, mods)
    expect(handled).toBe(true)
    expect(event.defaultPrevented).toBe(true)
    expect(onNavigate).toHaveBeenCalledExactlyOnceWith({ nodeId: NODE_ID, anchorId: 'cap-01' })
  })

  it('navigates inside a selection, but not at the end of a drag', () => {
    const onNavigate = vi.fn()
    const { doc, inside } = refDoc([ref])
    const editor = makeEditor(doc, { onNavigate })
    editor.commands.setTextSelection({ from: 5, to: 7 })
    const press = (clientX: number) => editor.view.dom.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, clientX, clientY: 10 }))
    press(10)
    expect(click(editor, inside, { ctrlKey: true, clientX: 40, clientY: 10 }).handled).toBe(false)
    expect(onNavigate).not.toHaveBeenCalled()
    press(38)
    expect(click(editor, inside, { ctrlKey: true, clientX: 40, clientY: 10 }).handled).toBe(true)
    expect(onNavigate).toHaveBeenCalledOnce()
  })

  it('does nothing on a plain click, outside a reference, or with no callback', () => {
    const onNavigate = vi.fn()
    const { doc, inside } = refDoc([ref])
    const editor = makeEditor(doc, { onNavigate })
    expect(click(editor, inside).handled).toBe(false)
    expect(click(editor, 2, { ctrlKey: true }).handled).toBe(false)
    expect(onNavigate).not.toHaveBeenCalled()

    const bare = makeEditor(doc)
    expect(click(bare, inside, { ctrlKey: true }).handled).toBe(false)
  })

  it('ignores a crossRef with missing target ids', () => {
    const onNavigate = vi.fn()
    const { doc, inside } = refDoc([{ type: 'crossRef', attrs: { targetNodeId: NODE_ID } }])
    expect(click(makeEditor(doc, { onNavigate }), inside, { ctrlKey: true }).handled).toBe(false)
    expect(onNavigate).not.toHaveBeenCalled()
  })
})

describe('externalLink opening', () => {
  const link = (url: string) => ({ type: 'externalLink', attrs: { url, title: null } })

  it('hands an http(s) URL to onOpenExternal on Ctrl+Click', () => {
    const onOpenExternal = vi.fn()
    const { doc, inside } = refDoc([link('https://example.com/x')])
    const { handled, event } = click(makeEditor(doc, { onOpenExternal }), inside, { ctrlKey: true })
    expect(handled).toBe(true)
    expect(event.defaultPrevented).toBe(true)
    expect(onOpenExternal).toHaveBeenCalledExactlyOnceWith('https://example.com/x')
  })

  it.each(['mailto:a@b.c', 'javascript:alert(1)', 'file:///etc/passwd', 'java\tscript:x', 'http:/x'])(
    'never opens %j, but still swallows the click',
    (url) => {
      const onOpenExternal = vi.fn()
      const { doc, inside } = refDoc([link(url)])
      const { handled, event } = click(makeEditor(doc, { onOpenExternal }), inside, { ctrlKey: true })
      expect(handled).toBe(true)
      expect(event.defaultPrevented).toBe(true)
      expect(onOpenExternal).not.toHaveBeenCalled()
    },
  )

  it('does nothing on a plain click', () => {
    const onOpenExternal = vi.fn()
    const { doc, inside } = refDoc([link('https://example.com')])
    click(makeEditor(doc, { onOpenExternal }), inside)
    expect(onOpenExternal).not.toHaveBeenCalled()
  })

  it('stops a middle-click (auxclick) from opening a link of the document (LW-197)', () => {
    const { doc } = refDoc([link('https://example.com')])
    const anchor = makeEditor(doc).view.dom.querySelector('a')
    const event = new MouseEvent('auxclick', { bubbles: true, cancelable: true, button: 1 })
    anchor?.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(true)
  })

  it.each(['javascript:alert(1)', 'file:///etc/passwd', 'JaVaScRiPt:x', 'data:text/html,x', 'java\tscript:x', 'mailto:', 'relative/path'])(
    'pasted HTML with href %j keeps the text without a link (D-17)',
    (href) => {
      const a = document.createElement('a')
      a.setAttribute('href', href)
      a.textContent = 'click me'
      const json = makeEditor(`<p>${a.outerHTML}</p>`).getJSON()
      expect(JSON.stringify(json)).not.toContain('externalLink')
      expect(JSON.stringify(json)).toContain('click me')
    },
  )

  it.each(['https://example.com/x', ' HTTP://EXAMPLE.COM ', 'mailto:a@b.c'])('pasted HTML with href %j becomes a link', (href) => {
    const json = makeEditor(`<p><a href="${href}">ok</a></p>`).getJSON()
    expect(JSON.stringify(json)).toContain('"externalLink"')
  })

  it.each(['\u200b', '\u202e', '\u00ad', '\ufeff'])('pasted HTML with %j inside the href keeps the text without a link (LW-220)', (c) => {
    const json = JSON.stringify(makeEditor(`<p><a href="https://exa${c}mple.com">ok</a></p>`).getJSON())
    expect(json).not.toContain('externalLink')
    expect(json).toContain('ok')
  })

  it('stops the webview from following a link of the document', () => {
    const { doc } = refDoc([link('https://example.com')])
    const editor = makeEditor(doc)
    const anchor = editor.view.dom.querySelector('a')
    expect(anchor).not.toBeNull()
    const event = new MouseEvent('click', { bubbles: true, cancelable: true })
    anchor?.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(true)
  })
})

describe('isOpenableUrl', () => {
  it.each([
    ['https://example.com', true],
    ['HTTP://EXAMPLE.COM/a', true],
    ['  https://example.com  ', true],
    ['http://', false],
    ['https:// x', false],
    ['mailto:a@b.c', false],
    ['javascript:alert(1)', false],
    ['ftp://example.com', false],
    ['https://exa\u0000mple.com', false],
    ['https://exa\u200bmple.com', false],
    ['https://exa\u202emple.com', false],
    ['//example.com', false],
    ['', false],
  ])('%j => %s', (url, want) => {
    expect(isOpenableUrl(url)).toBe(want)
  })
})

// The same answers as Go's LinkURLProblem (internal/compiler/ast/validate.go).
describe('isAllowedLinkUrl', () => {
  it.each([
    ['https://example.com', true],
    ['\ufeff https://example.com\u0085', true],
    ['mailto:a@b.c', true],
    ['https://exa\u0085mple.com', false],
    ['https://exa\u200bmple.com', false],
    ['https://example.com/\u00adx', false],
    ['https://example.com\u200b', false],
    ['ftp://example.com', false],
  ])('%j => %s', (url, want) => {
    expect(isAllowedLinkUrl(url)).toBe(want)
  })
})
