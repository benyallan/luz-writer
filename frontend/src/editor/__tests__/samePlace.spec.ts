import { describe, expect, it } from 'vitest'
import { getSchema, type JSONContent } from '@tiptap/core'
import type { Node as PMNode } from '@tiptap/pm/model'
import { createSchemaExtensions } from '../schema'
import { placeIn } from '../samePlace'

const schema = getSchema(createSchemaExtensions())
type Block = string | JSONContent
const block = (b: Block): JSONContent => (typeof b === 'string' ? { type: 'paragraph', ...(b ? { content: [{ type: 'text', text: b }] } : {}) } : b)
const quote = (...content: Block[]): JSONContent => ({ type: 'blockquote', content: content.map(block) })
const doc = (blocks: Block[]): PMNode => schema.nodeFromJSON({ type: 'doc', content: blocks.map(block) })

/** The text of `blocks` with `|` at the cursor; it is taken out of the document. */
function at(blocks: Block[]): { doc: PMNode; pos: number } {
  const marked = doc(blocks)
  let pos = -1
  marked.descendants((n, p) => {
    if (n.isText && n.text!.includes('|')) pos = p + n.text!.indexOf('|')
  })
  return { doc: doc(JSON.parse(JSON.stringify(blocks).replace('|', '')) as Block[]), pos }
}

function expectMove(old: Block[], now: Block[], kept: number): void {
  const [a, b] = [at(old), at(now)]
  expect(placeIn(a.doc, b.doc, a.pos)).toEqual({ pos: b.pos, kept })
}

describe('placeIn', () => {
  it.each<[string, Block[], Block[]]>([
    ['nothing changed', ['one', 'tw|o'], ['one', 'tw|o']],
    ['a block added above', ['one', 'tw|o'], ['new', 'one', 'tw|o']],
    ['a block removed above', ['one', 'two', 'thr|ee'], ['one', 'thr|ee']],
    ['changes above and below', ['one', 'tw|o', 'three'], ['zero', 'one!', 'tw|o', 'three!', 'four']],
    ['changes above, below and in the block', ['one', 'the sec|ond', 'three'], ['zero', 'one', 'now the sec|ond', 'three!']],
    ['text added after the cursor', ['one', 'tw|o'], ['zero', 'one', 'tw|o and more']],
    ['text around the cursor removed', ['one', 'keep this te|xt here'], ['zero', 'one', 'keep |here']],
    ['the block moved down', ['mo|ved', 'one', 'two'], ['one', 'two', 'mo|ved']],
    ['the second of equal blocks', ['same', 'one', 'sa|me', 'two'], ['x', 'same', 'one!', 'sa|me', 'y']],
    ['one of equal blocks removed', ['same', 'one', 'sa|me', 'two'], ['x', 'one!', 'sa|me', 'y']],
    ['the block was split: the first part is the old block', ['one', 'left ri|ght'], ['zero', 'one', 'left |', 'right']],
  ])('%s', (_, old, now) => expectMove(old, now, 1))

  it('finds a block in a block', () => {
    expectMove(['a', quote('one', 'tw|o', 'three'), 'b'], ['z', 'a', quote('zero', 'one', 'tw|o', 'three!'), 'b!'], 2)
  })

  it('finds a block in a block that was changed there', () => {
    expectMove([quote('only te|xt'), 'b'], ['z', quote('only te|xt!'), 'b!'], 2)
  })

  it('counts a block that starts at the position', () => {
    const [old, now] = [doc(['one', 'two']), doc(['zero', 'one!', 'two'])]
    expect(placeIn(old, now, 5)).toEqual({ pos: 12, kept: 1 })
    expect(placeIn(old, doc(['one']), 5)).toEqual({ pos: 5, kept: 0 })
  })

  it('stays in the outer block when the inner one is gone', () => {
    const old = at(['a', quote('first text', 'go|ne', 'last text')])
    const now = doc(['z', 'a', quote('first text', 'last text')])
    const place = placeIn(old.doc, now, old.pos)
    expect(place.kept).toBe(1)
    expect(now.resolve(place.pos).node(1).type.name).toBe('blockquote')
  })

  it.each<[string, Block[], Block[]]>([
    ['removed', ['one', 'tw|o', 'three'], ['one', 'three']],
    ['removed, with a change above and below', ['one', 'tw|o', 'three'], ['zero', 'one', 'three', 'four']],
    ['the last one removed', ['one', 'tw|o'], ['one']],
    ['removed, with one like it before a block that stayed', ['chapter a', 'stays', 'chapter |b'], ['chapter b!', 'stays']],
    ['removed, with one like it after a block that stayed', ['chapter |a', 'stays', 'chapter b'], ['stays', 'chapter a!']],
    ['replaced with another text', ['one', 'gone alto|gether', 'three'], ['one', 'Nothing like it', 'three']],
    ['replaced with another type', ['one', 'tw|o', 'three'], ['one', { type: 'heading', attrs: { level: 1 }, content: [{ type: 'text', text: 'two' }] }, 'three']],
  ])('%s: it is not kept', (_, blocks, now) => {
    const old = at(blocks)
    expect(placeIn(old.doc, doc(now), old.pos).kept).toBe(0)
  })

  it('is always a position of the new text', () => {
    let seed = 7
    const random = (n: number): number => (seed = (seed * 48271) % 2147483647) % n
    const some = (deep: boolean): Block[] => Array.from({ length: 1 + random(4) }, () =>
      deep && random(4) === 0 ? quote(...some(false)) : 'abcab'.slice(random(5), random(6)))
    for (let n = 0; n < 1500; n++) {
      const [old, now] = [doc(some(true)), doc(some(true))]
      const pos = random(old.content.size + 1)
      const place = placeIn(old, now, pos)
      const $pos = now.resolve(place.pos) // throws outside the text
      expect($pos.depth).toBeGreaterThanOrEqual(place.kept - 1)
      expect(placeIn(old, old, pos).pos).toBe(pos)
    }
  })
})
