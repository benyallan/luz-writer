import { Node, mergeAttributes } from '@tiptap/core'
import { pluginDataAttribute, stringAttribute } from './attrs'

export type SceneBreakOrnament = 'asterism' | 'blank' | 'line'

export const SCENE_BREAK_ORNAMENTS: readonly SceneBreakOrnament[] = ['asterism', 'blank', 'line']

/** sceneBreak{ornament}: a leaf block between scenes. */
export const SceneBreak = Node.create({
  name: 'sceneBreak',
  group: 'block',
  atom: true,
  selectable: true,
  draggable: true,

  addAttributes() {
    return {
      ornament: stringAttribute('data-ornament', 'asterism'),
      pluginData: pluginDataAttribute(true),
    }
  },

  parseHTML() {
    return [{ tag: 'div[data-type="scene-break"]' }]
  },

  renderHTML({ HTMLAttributes }) {
    return ['div', mergeAttributes({ 'data-type': 'scene-break' }, HTMLAttributes)]
  },
})
