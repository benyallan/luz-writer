import type { Extensions } from '@tiptap/core'
import Code from '@tiptap/extension-code'
import StarterKit from '@tiptap/starter-kit'
import { Subscript, Superscript, Underline } from './marks/coreMarks'
import { CrossRef, type CrossRefNavigation } from './marks/crossRef'
import { ExternalLink } from './marks/externalLink'
import { SemanticSpan } from './marks/semanticSpan'
import { AnnotationAnchor } from './nodes/annotationAnchor'
import { BlockAttrsExtension } from './nodes/blockAttrs'
import { BookImage } from './nodes/bookImage'
import { Footnote } from './nodes/footnote'
import { PluginDataExtension } from './nodes/pluginData'
import { SceneBreak } from './nodes/sceneBreak'
import { SemanticContainer } from './nodes/semanticContainer'
import { Table, TableCell, TableHeader, TableRow } from './nodes/table'

/** Node types of the closed schema (02-ast.min.md §OTHER NODES, CLOSED_SCHEMA). */
export const CLOSED_SCHEMA_NODES = [
  'doc',
  'paragraph',
  'heading',
  'blockquote',
  'semanticContainer',
  'sceneBreak',
  'bookImage',
  'bulletList',
  'orderedList',
  'listItem',
  'table',
  'tableRow',
  'tableCell',
  'tableHeader',
  'text',
  'hardBreak',
  'footnote',
  'annotationAnchor',
] as const

/** Mark types of the closed schema (02-ast.min.md §INLINE MARKS). */
export const CLOSED_SCHEMA_MARKS = [
  'bold',
  'italic',
  'underline',
  'strike',
  'code',
  'superscript',
  'subscript',
  'semanticSpan',
  'externalLink',
  'crossRef',
] as const

export type ClosedSchemaNode = (typeof CLOSED_SCHEMA_NODES)[number]
export type ClosedSchemaMark = (typeof CLOSED_SCHEMA_MARKS)[number]

/** Host callbacks of the editor. The schema never imports a store or the Wails runtime. */
export interface SchemaOptions {
  /** Ctrl/Cmd+Click on a crossRef: open node `nodeId` at anchor `anchorId`. */
  onNavigate?: (target: CrossRefNavigation) => void
  /** Ctrl/Cmd+Click on an externalLink: open this http(s) URL (Wails BrowserOpenURL). */
  onOpenExternal?: (url: string) => void
}

/**
 * The editor's extension list. StarterKit supplies doc, paragraph, heading,
 * blockquote, lists, text, hardBreak, the bold/italic/strike/code marks and
 * the history, dropcursor and gapcursor behaviours; its codeBlock and
 * horizontalRule nodes are outside the closed schema and disabled. The other
 * six marks of the closed schema are Luz extensions.
 *
 * StarterKit's `code` excludes every other mark (`excludes: '_'`); the closed
 * schema lets code combine with any mark (a document may hold bold+code), so it
 * is replaced by a `code` that excludes nothing (LW-197).
 */
export function createSchemaExtensions(options: SchemaOptions = {}): Extensions {
  return [
    StarterKit.configure({ codeBlock: false, horizontalRule: false, code: false }),
    Code.extend({ excludes: '' }),
    BlockAttrsExtension,
    PluginDataExtension,
    SemanticContainer,
    SceneBreak,
    BookImage,
    Footnote,
    AnnotationAnchor,
    Table,
    TableRow,
    TableCell,
    TableHeader,
    Underline,
    Superscript,
    Subscript,
    SemanticSpan,
    ExternalLink.configure({ onOpenExternal: options.onOpenExternal ?? null }),
    CrossRef.configure({ onNavigate: options.onNavigate ?? null }),
  ]
}

/** The extension list with no host callbacks (schema checks, tests, read-only use). */
export const schemaExtensions: Extensions = createSchemaExtensions()

export { BLOCK_ATTR_DEFAULTS, BLOCK_ATTR_NODE_TYPES } from './nodes/blockAttrs'
export type { BlockAttrs, TextAlign, TocLevel } from './nodes/blockAttrs'
export type { PluginDataMap } from './nodes/attrs'
export type { SceneBreakOrnament } from './nodes/sceneBreak'
export { SCENE_BREAK_ORNAMENTS } from './nodes/sceneBreak'
export { CROSS_REF_DISPLAY_MODES } from './marks/crossRef'
export type { CrossRefDisplayMode, CrossRefNavigation } from './marks/crossRef'
export { isAllowedLinkUrl, isOpenableUrl } from './marks/externalLink'
