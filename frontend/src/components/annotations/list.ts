import type { ast } from '../../bridge'
import { newUlid } from '../../utils/ulid'

/** A suggestion that waits for the author. */
export function isPending(a: ast.Annotation): boolean {
  return a.kind === 'suggestion' && (!a.status || a.status === 'pending')
}

/** A comment the author may change. */
export function isOwnComment(a: ast.Annotation): boolean {
  return a.kind === 'comment' && a.authorType === 'user'
}

/** A comment of the author (02-ast §2), which no export profile takes by default. */
export function newComment(anchorId: string, body: string): ast.Annotation {
  return {
    id: newUlid(),
    layer: 'work-notes',
    anchorId,
    authorType: 'user',
    authorId: 'local-user',
    kind: 'comment',
    body,
    resolved: false,
    pluginData: {},
  } as unknown as ast.Annotation
}

/** What the panel lists: every comment, and the suggestions without a decision. */
export function isListed(a: ast.Annotation): boolean {
  return a.kind !== 'suggestion' || isPending(a)
}
