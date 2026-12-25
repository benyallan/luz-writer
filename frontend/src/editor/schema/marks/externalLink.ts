import { Mark, mergeAttributes } from '@tiptap/core'
import { Plugin, PluginKey } from '@tiptap/pm/state'
import { isModClick, markAtClick } from './markAtClick'

export interface ExternalLinkOptions {
  /**
   * Opens an http(s) URL outside the app. The host wires it to the Wails
   * runtime's BrowserOpenURL. It is only ever called with a URL that
   * isOpenableUrl accepts. No callback means links are never opened.
   */
  onOpenExternal: ((url: string) => void) | null
}

/** Mirror of Go's isControl: control characters and the invisible format ones (bidi, zero-width). */
const CONTROL = /[\p{Cc}\p{Cf}]/u

/**
 * Reports whether url may be opened in the system browser: an http or https
 * URL (any letter case, surrounding whitespace ignored) with no control
 * or invisible format character and a target after the scheme. mailto links are valid in the
 * document (D-17) but are not opened from the editor.
 */
export function isOpenableUrl(url: string): boolean {
  const t = url.trim()
  if (CONTROL.test(t)) return false
  return /^https?:\/\/\S/i.test(t)
}

/**
 * Mirror of Go's LinkURLProblem (internal/compiler/ast/validate.go, D-17): whether url may be
 * stored in an externalLink. The scheme, read after trimming whitespace (and U+FEFF), must be
 * http, https or mailto in any letter case, with a target after it; control and
 * invisible format characters are refused anywhere.
 */
export function isAllowedLinkUrl(url: string): boolean {
  // Go also trims U+0085, which \s does not match.
  const t = url.replace(/^[\s\uFEFF\u0085]+|[\s\uFEFF\u0085]+$/g, '')
  if (CONTROL.test(t)) return false
  const m = /^([A-Za-z][A-Za-z0-9+.-]*):(.*)$/s.exec(t)
  if (!m || m[2] === '') return false
  return ['http', 'https', 'mailto'].includes((m[1] ?? '').toLowerCase())
}

/**
 * externalLink{url, title} (02-ast.min.md §INLINE MARKS). The link never opens
 * inside the webview: a plain click only places the cursor, and Ctrl/Cmd+Click
 * hands an http(s) URL to onOpenExternal. Not inclusive, like crossRef.
 */
export const ExternalLink = Mark.create<ExternalLinkOptions>({
  name: 'externalLink',
  inclusive: false,

  addOptions() {
    return { onOpenExternal: null }
  },

  addAttributes() {
    return {
      url: {
        default: null,
        parseHTML: (el) => el.getAttribute('href'),
        renderHTML: (a) => (typeof a.url === 'string' ? { href: a.url } : {}),
      },
      title: {
        default: null,
        parseHTML: (el) => el.getAttribute('title'),
        renderHTML: (a) => (typeof a.title === 'string' ? { title: a.title } : {}),
      },
    }
  },

  parseHTML() {
    // Pasted HTML may carry any href: only D-17 schemes become a link, the rest stays plain text.
    return [{ tag: 'a[href]', getAttrs: (el) => (isAllowedLinkUrl(el.getAttribute('href') ?? '') ? null : false) }]
  },

  renderHTML({ HTMLAttributes }) {
    return [
      'a',
      mergeAttributes({ 'data-type': 'external-link', rel: 'noopener noreferrer nofollow' }, HTMLAttributes),
      0,
    ]
  },

  addProseMirrorPlugins() {
    const options = this.options
    return [
      new Plugin({
        key: new PluginKey('externalLinkOpen'),
        props: {
          handleClick(view, pos, event) {
            if (!isModClick(event)) return false
            const mark = markAtClick(view, pos, 'externalLink')
            if (!mark) return false
            event.preventDefault()
            const url = (mark.attrs as Record<string, unknown>).url
            if (typeof url === 'string' && isOpenableUrl(url)) options.onOpenExternal?.(url)
            return true
          },
          handleDOMEvents: {
            // The webview must never follow a link of the document itself.
            click(_view, event) {
              const target = event.target
              if (target instanceof Element && target.closest('a')) event.preventDefault()
              return false
            },
            // Middle-click (open in a new window) neither (LW-197).
            auxclick(_view, event) {
              const target = event.target
              if (target instanceof Element && target.closest('a')) event.preventDefault()
              return false
            },
          },
        },
      }),
    ]
  },
})
