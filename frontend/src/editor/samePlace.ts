// Where a place of a text is after the whole text was replaced with a version from elsewhere. That
// version says nothing about what changed, so its blocks are compared with the old ones (LW-335).
import type { Node as PMNode } from '@tiptap/pm/model'

export interface Place {
  pos: number
  /** How many of the nodes around the old position, from the outside in, are still there. At the edge
   *  of a node, the one that starts there counts too. */
  kept: number
}

/** How many characters `a` and `b` have in common at their start and at their end. */
function common(a: string, b: string): number {
  const max = Math.min(a.length, b.length)
  let start = 0
  while (start < max && a[start] === b[start]) start += 1
  let end = 0
  while (end < max - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end += 1
  return start + end
}

/** How much text of `a` is in `b`: of a block with blocks in it, that of each block in the one of `b`
 *  that it fits best. */
function shared(a: PMNode, b: PMNode): number {
  let blocks = 0
  if (!a.inlineContent) {
    a.forEach((child) => {
      if (b.children.some((other) => other.eq(child))) blocks += child.textContent.length
      else blocks += Math.max(0, ...b.children.map((other) => fit(child, other)))
    })
  }
  return Math.max(blocks, common(a.textContent, b.textContent))
}

/** How much text of `a` is in `b`, or -1 when `b` cannot be `a` after an edit: then at least half of
 *  the shorter text is the same. */
function fit(a: PMNode, b: PMNode): number {
  if (a.type !== b.type) return -1
  const same = shared(a, b)
  return same * 2 >= Math.min(a.textContent.length, b.textContent.length) ? same : -1
}

/** The index in `now` of the child `index` of `old`, or the index where it was and `kept` false. */
function findChild(old: PMNode, now: PMNode, index: number): { index: number; kept: boolean } {
  const min = Math.min(old.childCount, now.childCount)
  let start = 0
  while (start < min && old.child(start).eq(now.child(start))) start += 1
  if (index < start) return { index, kept: true }
  let end = 0
  while (end < min - start && old.child(old.childCount - 1 - end).eq(now.child(now.childCount - 1 - end))) end += 1
  const moved = now.childCount - old.childCount
  if (index >= old.childCount - end) return { index: index + moved, kept: true }

  // The same block: of several equal ones, the one with as many of them before it.
  const own = old.child(index)
  const stop = now.childCount - end
  let before = 0
  for (let i = start; i < index; i++) if (old.child(i).eq(own)) before += 1
  let last = -1
  for (let i = start; i < stop && before >= 0; i++) {
    if (!now.child(i).eq(own)) continue
    last = i
    before -= 1
  }
  if (last >= 0) return { index: last, kept: true }

  // It was changed or removed: look between the nearest blocks around it that are the same.
  let [from, to] = [start, stop] // in `now`
  let [first, past] = [start, old.childCount - end] // in `old`
  const find = (node: PMNode, lo: number, hi: number): number => {
    for (let i = lo; i < hi; i++) if (now.child(i).eq(node)) return i
    return -1
  }
  for (let i = index - 1; i >= first; i--) {
    const at = find(old.child(i), start, stop)
    if (at >= 0) [from, first] = [at + 1, i + 1]
  }
  for (let i = index + 1; i < past; i++) {
    const at = find(old.child(i), from, stop)
    if (at >= 0) [to, past] = [at, i]
  }
  /** The index of the block that `node` of `old` is after an edit, or -1. */
  const [lo, hi] = [from, to]
  const edited = (node: PMNode): number => {
    let [at, most] = [-1, 0]
    for (let i = lo; i < hi; i++) {
      const same = fit(node, now.child(i))
      if (same > most) [at, most] = [i, same]
    }
    return at
  }
  // No text tells where an empty block is, so it stays between those around it.
  if (own.textContent === '') {
    for (let i = index - 1, at = -1; i >= first && at < 0; i--) if ((at = edited(old.child(i))) >= 0) from = at + 1
    for (let i = index + 1, at = -1; i < past && at < 0; i++) if ((at = edited(old.child(i))) >= 0) to = at
  }
  /** Whether the block `at` is another one, with more of its text than of this one. */
  const isOther = (at: number, same: number): boolean => {
    for (let i = first; i < past; i++) {
      if (i !== index && fit(old.child(i), now.child(at)) > same && edited(old.child(i)) === at) return true
    }
    return false
  }
  let best = -1
  let score = -1
  for (let i = from; i < to; i++) {
    const same = fit(own, now.child(i))
    if (same > score && !isOther(i, same)) [best, score] = [i, same]
  }
  return best >= 0 ? { index: best, kept: true } : { index: from, kept: false }
}

/** Where the offset `pos` of the text of `old` is in `now`: what is after the change moves with it. */
function inText(old: PMNode, now: PMNode, pos: number): number {
  const start = old.content.findDiffStart(now.content)
  if (start === null || pos <= start) return pos
  const { a, b } = old.content.findDiffEnd(now.content)!
  const overlap = Math.max(0, start - Math.min(a, b))
  return pos >= a + overlap ? pos + b - a : Math.min(pos, Math.max(start, b + overlap))
}

/** Where the position `pos` of `old` is in `now`. */
export function placeIn(old: PMNode, now: PMNode, pos: number): Place {
  if (old.inlineContent) return { pos: inText(old, now, pos), kept: 0 }
  let index = 0
  let offset = 0
  while (index < old.childCount && offset + old.child(index).nodeSize <= pos) offset += old.child(index++).nodeSize
  const child = old.maybeChild(index)
  if (!child) return { pos: now.content.size, kept: 0 }
  const found = findChild(old, now, index)
  let at = 0
  for (let i = 0; i < found.index; i++) at += now.child(i).nodeSize
  const next = now.maybeChild(found.index)
  // Also in a block that only took the place of the old one: the cursor has to be somewhere.
  if (next?.type !== child.type || pos === offset) return { pos: at, kept: Number(found.kept) }
  const inside = placeIn(child, next, pos - offset - 1)
  return { pos: at + 1 + inside.pos, kept: found.kept ? 1 + inside.kept : 0 }
}
