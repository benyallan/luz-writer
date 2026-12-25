import { Extension } from '@tiptap/core'
import { Plugin, PluginKey } from '@tiptap/pm/state'
import { DOMSerializer, Fragment, Slice, type Node as PMNode, type Schema } from '@tiptap/pm/model'
import { withoutSpanAnchor } from './uniqueIds'

/*
 * Content pasted from another chapter brings no anchorId and no annotationAnchor (LW-258). The
 * anchor stays with the original: a copy would define it twice in the book (PF-REF-005), and a
 * crossRef names the chapter as well as the anchor. The annotation stays in its own document, so
 * its annotationAnchor would mark nothing.
 *
 * What is copied is marked with the id of its chapter, on the first element of the clipboard HTML.
 * Content pasted back in its own chapter keeps its ids, so cut and paste moves a block with its
 * anchor; UniqueIdsExtension then handles the repeats of a copy. HTML with no mark comes from
 * somewhere else.
 */

const SOURCE_ATTR = 'data-luz-source'
const SOURCE = new RegExp(`\\b${SOURCE_ATTR}="([^"]*)"`)

class MarkingSerializer extends DOMSerializer {
  constructor(
    schema: Schema,
    private readonly source: string,
  ) {
    super(DOMSerializer.nodesFromSchema(schema), DOMSerializer.marksFromSchema(schema))
  }

  override serializeFragment(
    fragment: Fragment,
    options?: { document?: Document },
    target?: HTMLElement | DocumentFragment,
  ): HTMLElement | DocumentFragment {
    const out = super.serializeFragment(fragment, options, target)
    // Nested content is serialized into a target; only the outermost call has none.
    if (!target) out.firstElementChild?.setAttribute(SOURCE_ATTR, this.source)
    return out
  }
}

function strip(content: Fragment): Fragment {
  const nodes: PMNode[] = []
  content.forEach((node) => {
    if (node.type.name === 'annotationAnchor') return
    const attrs = node.attrs.anchorId ? { ...node.attrs, anchorId: null } : node.attrs
    const marks = withoutSpanAnchor(node.marks)
    nodes.push(node.isText ? node.mark(marks) : node.type.create(attrs, strip(node.content), marks))
  })
  // fromArray joins the texts that are now equal.
  return Fragment.fromArray(nodes)
}

export interface PastedIdsOptions {
  /** The id of the document being edited; without it nothing is marked or removed. */
  documentId: string | null
}

export const PastedIdsExtension = Extension.create<PastedIdsOptions>({
  name: 'luzPastedIds',

  addOptions() {
    return { documentId: null }
  },

  addProseMirrorPlugins() {
    const own = this.options.documentId
    if (own === null) return []
    // Set while HTML is being pasted. A drag inside the editor pastes its slice with no HTML.
    let foreign = false
    return [
      new Plugin({
        key: new PluginKey('luzPastedIds'),
        props: {
          handleDOMEvents: {
            // A paste that failed half way leaves the flag set; it says nothing about a drag.
            dragstart: () => {
              foreign = false
              return false
            },
          },
          clipboardSerializer: new MarkingSerializer(this.editor.schema, own),
          transformPastedHTML: (html) => {
            foreign = SOURCE.exec(html)?.[1] !== own
            return html
          },
          transformPasted: (slice) => {
            if (!foreign) return slice
            foreign = false
            return new Slice(strip(slice.content), slice.openStart, slice.openEnd)
          },
        },
      }),
    ]
  },
})
