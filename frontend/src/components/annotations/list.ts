import type { ast } from '../../bridge'

/** A suggestion that waits for the author. */
export function isPending(a: ast.Annotation): boolean {
  return a.kind === 'suggestion' && (!a.status || a.status === 'pending')
}

/** What the panel lists: every comment, and the suggestions without a decision. */
export function isListed(a: ast.Annotation): boolean {
  return a.kind !== 'suggestion' || isPending(a)
}
