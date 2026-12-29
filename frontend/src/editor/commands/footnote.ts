// Footnotes (LW-093): making one, finding it, and the editor of its text, which FootnotePopover shows.
import { baseKeymap, toggleMark } from '@tiptap/pm/commands'
import { keymap } from '@tiptap/pm/keymap'
import { Fragment, Slice, type Node as PMNode } from '@tiptap/pm/model'
import { EditorState, NodeSelection, Plugin, PluginKey, TextSelection, type Command, type Transaction } from '@tiptap/pm/state'
import { StepMap } from '@tiptap/pm/transform'
import { EditorView } from '@tiptap/pm/view'
import { newUlid } from '../../utils/ulid'

const NAME = 'footnote'

/** The id of the footnote that is selected as a whole, or null. */
export function selectedFootnote({ selection }: EditorState): string | null {
  return selection instanceof NodeSelection && selection.node.type.name === NAME ? (selection.node.attrs.id as string | null) : null
}

/** Whether a footnote can go right after the selection. */
export function canInsertFootnote({ schema, selection }: EditorState): boolean {
  const { $to } = selection
  return $to.parent.inlineContent && $to.parent.canReplaceWith($to.index(), $to.index(), schema.nodes[NAME]!)
}

/** Puts an empty footnote right after the selection and selects it; null where there can be none. */
export function insertFootnote(state: EditorState): { tr: Transaction; id: string } | null {
  if (!canInsertFootnote(state)) return null
  const { $to, to } = state.selection
  const id = newUlid()
  // In the middle of a span it belongs to it: a span with an anchor must stay in one piece.
  const span = $to.nodeBefore?.marks.find((m) => m.type.name === 'semanticSpan')
  const marks = span && $to.nodeAfter && span.isInSet($to.nodeAfter.marks) ? [span] : []
  const tr = state.tr.insert(to, state.schema.nodes[NAME]!.create({ id }, null, marks))
  return { tr: tr.setSelection(NodeSelection.create(tr.doc, to)), id }
}

export function findFootnote(doc: PMNode, id: string): { node: PMNode; pos: number } | null {
  let found: { node: PMNode; pos: number } | null = null
  doc.descendants((node, pos) => {
    if (found) return false
    if (node.type.name !== NAME) return true
    if (node.attrs.id === id) found = { node, pos }
    return false
  })
  return found
}

/** Nothing but white space. A note with the place of an annotation is not empty. */
export function isEmptyNote(note: PMNode): boolean {
  let empty = true
  note.forEach((node) => {
    if (node.isText ? node.text!.trim() !== '' : node.type.name !== 'hardBreak') empty = false
  })
  return empty
}

/** Ends the edit of a footnote: an empty one goes away. With `goOn` the cursor goes after it. */
export function leaveFootnote(state: EditorState, id: string, goOn: boolean): Transaction {
  const { tr } = state
  const found = findFootnote(state.doc, id)
  if (!found) return tr
  const { node, pos } = found
  const empty = isEmptyNote(node)
  if (empty) tr.delete(pos, pos + node.nodeSize)
  if (goOn) tr.setSelection(TextSelection.create(tr.doc, empty ? pos : pos + node.nodeSize))
  return tr
}

/** Asks to open a footnote that is clicked, or selected when the author presses Enter. */
export function openFootnotePlugin(open: (id: string) => void): Plugin {
  return new Plugin({
    key: new PluginKey('openFootnote'),
    props: {
      handleDOMEvents: {
        click(_view, event) {
          const id = event.target instanceof Element ? event.target.closest<HTMLElement>('[data-type="footnote"]')?.dataset.id : undefined
          if (id) open(id)
          return false
        },
      },
      handleKeyDown(view, event) {
        const id = selectedFootnote(view.state)
        if (!id || event.key !== 'Enter' || event.shiftKey || event.ctrlKey || event.metaKey || event.altKey) return false
        open(id)
        return true
      },
    },
  })
}

/** What is pasted in a note, as text in a row: paragraphs with a space between them, and no notes. */
export function inlineSlice(slice: Slice): Slice {
  const out: PMNode[] = []
  let gap = false
  const walk = (content: Fragment): void => {
    content.forEach((node) => {
      if (node.isInline && node.type.name !== NAME) {
        if (gap && out.length > 0) out.push(node.type.schema.text(' '))
        gap = false
        out.push(node)
      } else {
        if (node.isBlock) gap = true
        walk(node.content)
        if (node.isBlock) gap = true
      }
    })
  }
  walk(slice.content)
  return new Slice(Fragment.fromArray(out), 0, 0)
}

/** The plugins of the chapter's editor that a note needs too; the rest is for blocks or for the history. */
const SHARED = /^(crossRefNavigate|externalLinkOpen|brokenCrossRefs|luzPastedIds|luzCopiedSlice)\$/

const FROM_CHAPTER = 'fromChapter'

export interface NoteEditor {
  view: EditorView
  /** Takes over what changed in the chapter; false when the note is gone. */
  sync: () => boolean
}

/**
 * An editor for the text of one footnote. Its document is the footnote node itself, so it takes only
 * what a note may hold. Each edit is made in the chapter as well, which saves it and has the only
 * history.
 */
export function createNoteEditor(
  host: HTMLElement,
  chapter: { view: EditorView; undo: () => void; redo: () => void },
  id: string,
  on: { done: () => void; update: () => void },
): NoteEditor | null {
  const outer = chapter.view
  const found = findFootnote(outer.state.doc, id)
  if (!found) return null
  const { marks, nodes } = outer.state.schema

  const run = (action: () => void): Command => (_state, dispatch) => {
    if (dispatch) action()
    return true
  }
  const lineBreak: Command = (state, dispatch) => {
    dispatch?.(state.tr.replaceSelectionWith(nodes.hardBreak!.create()).scrollIntoView())
    return true
  }

  const view = new EditorView(host, {
    state: EditorState.create({
      doc: found.node,
      plugins: [
        keymap({
          Enter: run(on.done),
          Escape: run(on.done),
          'Shift-Enter': lineBreak,
          'Mod-Enter': run(on.done),
          'Mod-z': run(chapter.undo),
          'Mod-y': run(chapter.redo),
          'Shift-Mod-z': run(chapter.redo),
          'Mod-b': toggleMark(marks.bold!),
          'Mod-i': toggleMark(marks.italic!),
          'Mod-u': toggleMark(marks.underline!),
        }),
        keymap(baseKeymap),
        ...outer.state.plugins.filter((p) => SHARED.test((p as unknown as { key: string }).key)),
      ],
    }),
    attributes: { class: 'luz-footnote-text', role: 'textbox', 'aria-multiline': 'true', 'aria-label': 'Text of the footnote' },
    transformPasted: inlineSlice,
    dispatchTransaction(tr) {
      const { state, transactions } = view.state.applyTransaction(tr)
      view.updateState(state)
      const place = tr.getMeta(FROM_CHAPTER) ? null : findFootnote(outer.state.doc, id)
      if (place) {
        const change = outer.state.tr
        const offset = StepMap.offset(place.pos + 1)
        for (const { steps } of transactions) for (const step of steps) change.step(step.map(offset)!)
        if (change.docChanged) outer.dispatch(change)
      }
      on.update()
    },
  })

  function sync(): boolean {
    const now = findFootnote(outer.state.doc, id)
    if (!now) return false
    const { doc, tr } = view.state
    const start = now.node.content.findDiffStart(doc.content)
    if (start !== null) {
      let { a, b } = now.node.content.findDiffEnd(doc.content)!
      const overlap = start - Math.min(a, b)
      if (overlap > 0) {
        a += overlap
        b += overlap
      }
      view.dispatch(tr.replace(start, b, now.node.slice(start, a)).setMeta(FROM_CHAPTER, true))
    }
    return true
  }

  return { view, sync }
}
