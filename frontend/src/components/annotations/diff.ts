/** What changes between two texts, in whole words: the text around it is in both. */
export interface Diff {
  before: string
  removed: string
  added: string
  after: string
}

export function diffOf(original: string, proposed: string): Diff {
  const a = original.split(/(\s+)/)
  const b = proposed.split(/(\s+)/)
  const most = Math.min(a.length, b.length)
  let start = 0
  while (start < most && a[start] === b[start]) start++
  let end = 0
  while (end < most - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end++
  return {
    before: a.slice(0, start).join(''),
    removed: a.slice(start, a.length - end).join(''),
    added: b.slice(start, b.length - end).join(''),
    after: a.slice(a.length - end).join(''),
  }
}
