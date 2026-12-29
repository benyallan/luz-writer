import type { CrossRefDisplayMode } from '../../editor/schema'

/** What a crossRef becomes in the book. */
export const DISPLAY_MODES: Record<CrossRefDisplayMode, string> = {
  selection: 'The text itself',
  'target-title': 'The title of the place',
  'page-number': 'The page number',
  'section-number': 'The section number',
}
