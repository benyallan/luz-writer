import { CommandManager, Extension, extensions, InputRule, isNodeActive, getNodeType, getSplittedAttributes, type CommandProps, type Editor, type RawCommands } from '@tiptap/core'
import { Fragment, type Attrs, type Mark, type Node as PMNode, type NodeType } from '@tiptap/pm/model'
import { EditorState, NodeSelection, TextSelection, type Selection, type Transaction } from '@tiptap/pm/state'
import { ReplaceAroundStep, ReplaceStep } from '@tiptap/pm/transform'

/*
 * Enter never duplicates an attr that declares keepOnSplit: false, such as anchorId (LW-257).
 *
 * TipTap applies that flag only when the cursor is at the end of the block. Anywhere else it
 * copies every attr, which leaves two blocks with one anchorId, and Go refuses to save that. The
 * commands below run TipTap's own split and then clean one of the two halves:
 * - cursor at the start: the text moves to the second block and keeps its attrs; the empty block
 *   left above it is the new one.
 * - anywhere else: the first block keeps its attrs and the second is the new one.
 * Enter in an empty block inside a blockquote, semanticContainer or list splits that wrapper
 * (liftEmptyBlock): its first half keeps the attrs.
 * A semanticSpan cut in two keeps its anchor in the first half only, for the same reason.
 *
 * Two more commands of TipTap are corrected here: Enter over a selection of several blocks, which
 * threw inside a wrapper, and a change of block type, which reset the attrs of every block that does not
 * hold the start of the selection. With a whole cell selected, no block does. The Ctrl+Alt+1 to 6
 * shortcuts (toggleNode) and "# " typed at the start of a block change its type too (LW-273).
 */

const original = (extensions.Commands.config.addCommands as unknown as () => RawCommands)()

function childrenOf(node: PMNode): PMNode[] {
  const out: PMNode[] = []
  node.forEach((child) => out.push(child))
  return out
}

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

/**
 * Cleans the marks that run across the cut on the inline nodes right after it. The nodes are
 * replaced, not re-marked: removeMark and addMark would also change the text inside a footnote.
 */
function cleanMarks(tr: Transaction, editor: Editor, pos: number, start: number): void {
  const before = tr.doc.resolve(pos).nodeBefore
  const block = tr.doc.resolve(start).parent
  const nodes = childrenOf(block)
  let changed = 0
  for (const mark of before?.marks ?? []) {
    const next = splitMark(editor, mark)
    if (next === mark) continue
    for (let i = 0; i < nodes.length && mark.isInSet(nodes[i]!.marks); i++) {
      const rest = mark.removeFromSet(nodes[i]!.marks)
      nodes[i] = nodes[i]!.mark(next ? next.addToSet(rest) : rest)
      changed = Math.max(changed, i + 1)
    }
  }
  if (changed === 0) return
  const clean = Fragment.from(nodes.slice(0, changed))
  tr.replaceWith(start, start + clean.size, clean)
}

/** Cleans the second half of every wrapper that a lift made since `firstStep` cut in two. */
function cleanLift({ tr, editor }: CommandProps, firstStep: number): void {
  const step = tr.steps.slice(firstStep).find((s) => s instanceof ReplaceAroundStep)
  if (!step) return
  // The lifted content sits between `openStart` closing tokens and `openEnd` opening ones,
  // outermost wrapper first. A wrapper closed before it and opened after it was cut in two.
  const { openStart, openEnd } = step.slice
  const after = step.from + openStart + (step.gapTo - step.gapFrom)
  for (let i = 0; i < Math.min(openStart, openEnd); i++) {
    const node = tr.doc.nodeAt(after + i)
    if (node) cleanNode(tr, editor, node, after + i)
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

/**
 * Enter in an empty block that ends the last item of a nested list moves that block to a new item
 * one level up, after the item holding the list. Blocks that followed the nested list go with it.
 * Returns false when the cursor is anywhere else.
 *
 * This replaces TipTap's own handling, which loses the attrs of the moved item, repeats those of
 * the outer one and, with some blocks after the nested list, deletes text.
 */
function outdentEmptyBlock({ tr, state, dispatch, editor }: CommandProps, type: NodeType, overrideAttrs: Attrs): boolean {
  const { selection } = state
  const { $from } = selection
  if (!(selection instanceof TextSelection) || !selection.empty || $from.depth < 4 || $from.parent.content.size > 0) return false
  const [outer, list, item, block] = [$from.node(-3), $from.node(-2), $from.node(-1), $from.parent]
  if (item.type !== type || outer.type !== type) return false
  if ($from.indexAfter(-1) !== item.childCount || $from.indexAfter(-2) !== list.childCount) return false
  const paragraph = type.contentMatch.defaultType
  if (!paragraph) return false
  if (!dispatch) return true

  // An item with no other block moves whole, so it keeps its attrs; otherwise the item is new.
  const whole = item.childCount === 1
  const attrs = whole ? item.attrs : getSplittedAttributes(editor.extensionManager.attributes, type.name, item.attrs)
  const rest = childrenOf(list).slice(0, -1)
  if (!whole) rest.push(item.copy(Fragment.from(childrenOf(item).slice(0, -1))))
  const at = $from.index(-3)
  const stays = childrenOf(outer).slice(0, at)
  if (rest.length > 0) stays.push(list.copy(Fragment.from(rest)))
  // An item starts with a paragraph, so another empty block becomes one, with the attrs it can hold.
  const moved = [paragraph.create(block.attrs), ...childrenOf(outer).slice(at + 1)]

  const first = outer.copy(Fragment.from(stays))
  const pos = $from.before(-3)
  tr.replaceWith(pos, pos + outer.nodeSize, [first, type.create({ ...attrs, ...overrideAttrs }, moved)])
  tr.setSelection(TextSelection.create(tr.doc, pos + first.nodeSize + 2)).scrollIntoView()
  return true
}

/**
 * Deletes a selection that starts in one block and ends in another, for Enter. True when the two
 * blocks are left apart, so there is nothing more to split.
 */
function deleteAcrossBlocks(tr: Transaction): boolean {
  const { $from, $to } = tr.selection
  const { pos: from } = $from
  const { pos: to } = $to
  const shared = $from.sharedDepth(to)
  // When nothing but the selected text comes before the second block in its wrappers, what is left
  // of the two blocks is already the result of the split, and each keeps its own attrs.
  let apart = true
  for (let d = shared + 1; d < $to.depth; d++) apart = apart && $to.index(d) === 0
  if (!apart) {
    tr.delete(from, to)
    return false
  }
  // From the end backwards, so that no deletion moves the next one.
  tr.delete($to.start(), to)
  tr.delete($from.after(shared + 1), $to.before(shared + 1))
  for (let d = shared + 1; d < $from.depth; d++) tr.delete($from.after(d + 1), $from.end(d))
  tr.delete(from, $from.end())
  tr.setSelection(TextSelection.create(tr.doc, tr.selection.to)).scrollIntoView()
  return true
}

/** The text blocks of `selection`, in order: of every selected cell, when cells are selected. */
function textblocksIn(doc: PMNode, selection: Selection): { node: PMNode; pos: number }[] {
  const out: { node: PMNode; pos: number }[] = []
  for (const { $from, $to } of selection.ranges) {
    doc.nodesBetween($from.pos, $to.pos, (node, pos) => {
      if (node.isTextblock) out.push({ node, pos })
      return !node.isTextblock
    })
  }
  return out
}

export const SplitAttrsExtension = Extension.create({
  name: 'luzSplitAttrs',

  addCommands() {
    return {
      splitBlock: (options) => (props) => {
        const { tr, dispatch } = props
        const { selection } = tr
        if (selection instanceof TextSelection && !selection.$from.sameParent(selection.$to)) {
          if (!dispatch) return true
          // A selection that ends inside the text of a footnote: deleting it would cut the note.
          if (!selection.$from.parent.isTextblock || !selection.$to.parent.isTextblock) return true
          if (deleteAcrossBlocks(tr)) return true
        }
        const steps = tr.steps.length
        if (!original.splitBlock(options)(props)) return false
        cleanSplit(props, steps, undefined)
        return true
      },
      setNode: (typeOrName, attributes = {}) => (props) => {
        const { tr, dispatch } = props
        const type = getNodeType(typeOrName, props.state.schema)
        // TipTap resets a block before it finds that the block cannot change, as with the first
        // paragraph of a list item that holds more: try on a copy, and leave such a block alone.
        if (!dispatch) return original.setNode(typeOrName, attributes)(props)
        const blocks = textblocksIn(tr.doc, tr.selection)
        const [first, last] = [blocks[0], blocks.at(-1)]
        // A selected list goes away when its items leave it, and the selection with it, so only the
        // first item would change: select the text of all of them instead (LW-274).
        // Not so for a node inside the text, such as a footnote: the next key would replace that text.
        const chosen = tr.selection instanceof NodeSelection ? tr.selection : null
        const wrapper = chosen?.node.isBlock && !chosen.node.isTextblock ? chosen : null
        const selection = wrapper && first && last
          ? TextSelection.create(tr.doc, first.pos + 1, last.pos + 1 + last.node.content.size)
          : tr.selection
        const copy = EditorState.create({ doc: tr.doc, selection })
        const trial = new CommandManager({ editor: props.editor, state: copy })
        if (!original.setNode(typeOrName, attributes)(trial.buildProps(copy.tr))) return false
        tr.setSelection(selection)
        const steps = tr.steps.length
        if (!original.setNode(typeOrName, attributes)(props)) return false
        // The blocks may have left a list, but the start of the text of each is still in it.
        const mapping = tr.mapping.slice(steps)
        for (const block of blocks) {
          const $start = tr.doc.resolve(mapping.map(block.pos + 1))
          const node = $start.parent
          const own = node.type === type ? attributes : {}
          tr.setNodeMarkup($start.before(), undefined, { ...node.attrs, ...block.node.attrs, ...own }, node.marks)
        }
        // A wrapper that is still there, such as a quote, stays selected.
        if (wrapper && tr.doc.nodeAt(wrapper.from)?.type === wrapper.node.type) {
          tr.setSelection(NodeSelection.create(tr.doc, wrapper.from))
        }
        return true
      },
      // TipTap's own passes on the attrs of the selection's parent. With a block selected as a whole
      // that is its wrapper, whose anchorId and role then replace those of the block. setNode
      // keeps the attrs of each block by itself.
      toggleNode: (typeOrName, toggleTypeOrName, attributes = {}) => ({ state, commands }) =>
        isNodeActive(state, getNodeType(typeOrName, state.schema), attributes)
          ? commands.setNode(toggleTypeOrName)
          : commands.setNode(typeOrName, attributes),
      liftEmptyBlock: () => (props) => {
        const steps = props.tr.steps.length
        if (!original.liftEmptyBlock()(props)) return false
        cleanSplit(props, steps, undefined)
        cleanLift(props, steps)
        return true
      },
      splitListItem: (typeOrName, overrideAttrs = {}) => (props) => {
        if (outdentEmptyBlock(props, getNodeType(typeOrName, props.state.schema), overrideAttrs)) return true
        const steps = props.tr.steps.length
        const { $from } = props.state.selection
        const item = $from.depth > 1 ? $from.node(-1) : undefined
        if (!original.splitListItem(typeOrName, overrideAttrs)(props)) return false
        cleanSplit(props, steps, item)
        return true
      },
    }
  },
})

/**
 * "# " to "###### " at the start of a block makes it a heading, as in TipTap's own rule, which
 * resets the other attrs of the block. The priority puts this rule before that one.
 */
export const HeadingInputExtension = Extension.create({
  name: 'luzHeadingInput',
  priority: 110,

  addInputRules() {
    return [
      new InputRule({
        find: /^(#{1,6})\s$/,
        handler: ({ state, range, match }) => {
          const type = getNodeType('heading', state.schema)
          const $start = state.doc.resolve(range.from)
          if (!$start.node(-1).canReplaceWith($start.index(-1), $start.indexAfter(-1), type)) return null
          const attrs = { ...$start.parent.attrs, level: match[1]!.length }
          state.tr.delete(range.from, range.to).setBlockType(range.from, range.from, type, attrs)
        },
      }),
    ]
  },
})
