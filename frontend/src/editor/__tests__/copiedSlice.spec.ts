import { Editor, type JSONContent } from '@tiptap/core'
import { Slice } from '@tiptap/pm/model'
import { TextSelection } from '@tiptap/pm/state'
import { afterEach, describe, expect, it } from 'vitest'
import { createSchemaExtensions } from '../schema'
import { copiableSlice } from '../schema/copiedSlice'

// LW-262: part of a nested list can be copied and pasted.

const para = (text: string): JSONContent => ({ type: 'paragraph', content: [{ type: 'text', text }] })
const item = (...content: JSONContent[]): JSONContent => ({ type: 'listItem', content })
const list = (...content: JSONContent[]): JSONContent => ({ type: 'bulletList', content })

const editors: Editor[] = []
afterEach(() => {
  while (editors.length > 0) editors.pop()?.destroy()
})

function makeEditor(documentId: string, ...content: JSONContent[]): Editor {
  const editor = new Editor({ extensions: createSchemaExtensions({ documentId }), content: { type: 'doc', content } })
  editors.push(editor)
  return editor
}

/** Copies from..to of one editor and pastes it at the end of another. */
function copyInto(from: Editor, start: number, end: number, to: Editor): void {
  const html = from.view.serializeForClipboard(from.state.doc.slice(start, end)).dom.innerHTML
  to.view.dispatch(to.state.tr.setSelection(TextSelection.atEnd(to.state.doc)))
  to.view.pasteHTML(html, new Event('paste') as ClipboardEvent) // jsdom has no ClipboardEvent
}

/** The position before the first letter of text. */
function at(editor: Editor, text: string): number {
  let found = -1
  editor.state.doc.descendants((node, pos) => {
    if (node.isText && node.text === text) found = pos
  })
  return found
}

const NESTED = list(item(para('one'), list(item(para('deep')), item(para('last')))), item(para('two')))

describe('copying part of a nested list (LW-262)', () => {
  it.each(['A', 'B'])('pastes from the middle of a nested item to the end of the outer one, into chapter %s', (chapter) => {
    const from = makeEditor('A', NESTED)
    const to = makeEditor(chapter, { type: 'paragraph' })
    copyInto(from, at(from, 'deep') + 2, at(from, 'two') - 2, to)
    expect(to.state.doc.toString()).toBe('doc(bulletList(listItem(paragraph("ep")), listItem(paragraph("last"))))')
  })

  it('drops every wrapper that cannot be closed, and keeps what follows the nested list', () => {
    const from = makeEditor('A', list(item(para('one'), list(item(para('mid'), list(item(para('deep')))), item(para('last'))), para('after'))))
    const size = from.state.doc.content.size
    const slice = copiableSlice(from.state.doc.slice(at(from, 'deep'), size))
    expect(slice.content.toString()).toBe(
      '<bulletList(listItem(bulletList(listItem(paragraph("deep")))), listItem(paragraph("last"))), paragraph("after")>',
    )
    expect([slice.openStart, slice.openEnd]).toEqual([5, 0])

    const only = makeEditor('A', list(item(para('one'), list(item(para('mid'), list(item(para('deep'))))))))
    const inner = copiableSlice(only.state.doc.slice(at(only, 'deep'), only.state.doc.content.size))
    expect(inner.content.toString()).toBe('<bulletList(listItem(paragraph("deep")))>')
    expect([inner.openStart, inner.openEnd]).toEqual([3, 0])
  })

  it('leaves every other slice as it is', () => {
    const { doc } = makeEditor('A', para('before'), NESTED, para('after')).state
    const one = at(editors[0]!, 'one')
    for (const [start, end] of [[0, doc.content.size], [one, doc.content.size], [one + 1, at(editors[0]!, 'two') + 1], [2, 4]] as const) {
      const slice = doc.slice(start, end)
      expect(copiableSlice(slice)).toBe(slice)
    }
    // Open at both ends, nothing is closed on paste.
    const deep = at(editors[0]!, 'deep')
    const open = new Slice(doc.slice(deep, at(editors[0]!, 'two') - 2).content, 4, 4)
    expect(open.content.firstChild!.type.name).toBe('listItem')
    expect(copiableSlice(open)).toBe(open)
  })

  it('no part of a nested list makes the paste fail', () => {
    const quote: JSONContent = { type: 'blockquote', content: [para('q'), list(item(para('x'), list(item(para('y')))))] }
    const from = makeEditor('A', NESTED, quote)
    const texts: number[] = []
    from.state.doc.descendants((node, pos) => {
      if (node.isTextblock) for (let i = 0; i <= node.content.size; i++) texts.push(pos + 1 + i)
    })
    const to = makeEditor('A', para('x'))
    for (const start of texts) {
      for (let end = start + 1; end <= from.state.doc.content.size; end++) {
        const pasted = from.state.doc.textBetween(start, end)
        to.commands.setContent({ type: 'doc', content: [para('x')] })
        copyInto(from, start, end, to)
        expect(to.state.doc.textContent, `${start}-${end}`).toBe(`x${pasted}`)
        to.state.doc.check()
      }
    }
  }, 20_000) // thousands of pastes: slow on a busy machine
})
