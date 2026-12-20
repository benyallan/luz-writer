import { Extension, extensions, getSplittedAttributes, type CommandProps, type Editor, type RawCommands } from '@tiptap/core'
import type { Mark, Node as PMNode } from '@tiptap/pm/model'
import type { Transaction } from '@tiptap/pm/state'
import { ReplaceStep } from '@tiptap/pm/transform'

/*
 * Enter never duplicates an attr that declares keepOnSplit: false, such as anchorId (LW-257).
 *
 * TipTap applies that flag only when the cursor is at the end of the block. Anywhere else it
 * copies every attr, which leaves two blocks with one anchorId, and Go refuses to save that. The
 * commands below run TipTap's own split and then clean one of the two halves:
 * - cursor at the start: the text moves to the second block and keeps its attrs; the empty block
 *   left above it is the new one.
 * - anywhere else: the first block keeps its attrs and the second is the new one.
 * A semanticSpan cut in two keeps its anchor in the first half only, for the same reason.
 */

const original = (extensions.Commands.config.addCommands as unknown as () => RawCommands)()

/** The split made by a step added to `tr` since `firstStep`, if any. */
function findSplit(tr: Transaction, firstStep: number): { pos: number; depth: number } | undefined {
  for (const step of tr.steps.slice(firstStep).reverse()) {
    if (!(step instanceof ReplaceStep) || step.from !== step.to) continue
    const { openStart, openEnd, size } = step.slice
    // Only closing and opening tokens: `depth` nodes end and as many begin.
    if (openStart > 0 && openStart === openEnd && size === 2 * openStart) return { pos: step.from, depth: openStart }
  }
  return undefined
}

function cleanNode(tr: Transaction, editor: Editor, node: PMNode, pos: number): void {
  const attrs = getSplittedAttributes(editor.extensionManager.attributes, node.type.name, node.attrs)
  tr.setNodeMarkup(pos, undefined, attrs, node.marks)
}

/** `mark` as the new half carries it; null when nothing of it is left. */
function splitMark(editor: Editor, mark: Mark): Mark | null {
  const next = mark.type.create(getSplittedAttributes(editor.extensionManager.attributes, mark.type.name, mark.attrs))
  if (next.eq(mark)) return mark
  const empty = mark.type.name === 'semanticSpan' && next.eq(mark.type.create())
  return empty ? null : next
}

/** Cleans the marks that run across the cut on the inline nodes right after it. */
function cleanMarks(tr: Transaction, editor: Editor, pos: number, start: number): void {
  const before = tr.doc.resolve(pos).nodeBefore
  const block = tr.doc.resolve(start).parent
  for (const mark of before?.marks ?? []) {
    let end = start
    for (let i = 0; i < block.childCount && mark.isInSet(block.child(i).marks); i++) end += block.child(i).nodeSize
    if (end === start) continue
    const next = splitMark(editor, mark)
    if (next === mark) continue
    tr.removeMark(start, end, mark)
    if (next) tr.addMark(start, end, next)
  }
}

function cleanSplit({ tr, editor }: CommandProps, firstStep: number, item: PMNode | undefined): void {
  // None when the command only checked whether it can run.
  const split = findSplit(tr, firstStep)
  if (!split) return
  const storedMarks = tr.storedMarks
  const { pos, depth } = split
  const start = pos + 2 * depth
  const $first = tr.doc.resolve(pos)
  const $second = tr.doc.resolve(start)
  let textMoved = $first.parentOffset === 0 && $second.parent.content.size > 0
  for (let d = 0; d < depth; d++) {
    const first = $first.node($first.depth - d)
    const second = $second.node($second.depth - d)
    // A list item moves whole only if the cursor was at the start of its first block.
    if (d > 0) textMoved = textMoved && first.childCount === 1
    if (textMoved) {
      cleanNode(tr, editor, first, $first.before($first.depth - d))
      // TipTap has already dropped the attrs of the moved item.
      if (d > 0 && item) tr.setNodeMarkup($second.before($second.depth - d), undefined, item.attrs, second.marks)
    } else {
      cleanNode(tr, editor, second, $second.before($second.depth - d))
    }
  }
  if ($second.parent.isTextblock) cleanMarks(tr, editor, pos, start)
  // Marks the next typed character gets. Every step above cleared them.
  if (storedMarks) tr.setStoredMarks(storedMarks.map((m) => splitMark(editor, m)).filter((m) => m !== null))
}

export const SplitAttrsExtension = Extension.create({
  name: 'luzSplitAttrs',

  addCommands() {
    return {
      splitBlock: (options) => (props) => {
        const steps = props.tr.steps.length
        if (!original.splitBlock(options)(props)) return false
        cleanSplit(props, steps, undefined)
        return true
      },
      splitListItem: (type, overrideAttrs) => (props) => {
        const steps = props.tr.steps.length
        const { $from } = props.state.selection
        const item = $from.depth > 1 ? $from.node(-1) : undefined
        if (!original.splitListItem(type, overrideAttrs)(props)) return false
        cleanSplit(props, steps, item)
        return true
      },
    }
  },
})
